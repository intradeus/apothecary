package httpapi

// File routes (DESIGN-FILES §8): uploads, the two byte routes, and the
// per-owner lists. Consistency rules: every list response is an object
// envelope; nil store ⇒ 503 for writes, 404 for bytes, empty-200 for lists;
// all bytes stream through ONE helper with the trust-class headers.

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"apothecary/internal/account/auth"
	"apothecary/internal/account/authz"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/flow/reviewfile"
	"apothecary/internal/platform/filestore"
	"apothecary/internal/run"
)

func mimeByExt(name string) string {
	if ct := mime.TypeByExtension(filepath.Ext(name)); ct != "" {
		return strings.TrimSpace(strings.Split(ct, ";")[0])
	}
	return "application/octet-stream"
}

// postAttachments stores one or more uploaded files (multipart) as unclaimed
// attachments and returns their ids; the ticket/run/answer request then
// claims them by id. The repo's only multipart handler — bodies are streamed
// part by part (no temp-file spill), each capped by the upload policy.
func (s *Server) postAttachments(w http.ResponseWriter, r *http.Request) {
	if s.Attachments == nil {
		writeErr(w, http.StatusServiceUnavailable, "file uploads are not configured")
		return
	}
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "expected multipart/form-data")
		return
	}
	out := []filestore.Attachment{}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, "malformed upload: "+err.Error())
			return
		}
		name := part.FileName()
		if name == "" { // non-file field
			part.Close()
			continue
		}
		if len(out) >= filestore.MaxUploadFiles {
			part.Close()
			writeErr(w, http.StatusBadRequest,
				fmt.Sprintf("at most %d files per upload", filestore.MaxUploadFiles))
			return
		}
		a, err := s.Attachments.Save(r.Context(), auth.UserID(r.Context()), name, part.Header.Get("Content-Type"), part)
		part.Close()
		switch {
		case errors.Is(err, filestore.ErrTooLarge):
			writeErr(w, http.StatusRequestEntityTooLarge, "file too large: "+name)
			return
		case errors.Is(err, filestore.ErrMimeType):
			writeErr(w, http.StatusUnsupportedMediaType, "file type not allowed: "+name)
			return
		case err != nil:
			writeErr(w, http.StatusInternalServerError, "upload failed: "+err.Error())
			return
		}
		out = append(out, a)
	}
	if len(out) == 0 {
		writeErr(w, http.StatusBadRequest, "no files in upload")
		return
	}
	writeJSON(w, http.StatusCreated, Uploaded{Attachments: out})
}

// getAttachmentLimits mirrors the upload policy to the browser, so a bad pick
// is rejected inline with the reason instead of after a failed round trip.
func (s *Server) getAttachmentLimits(w http.ResponseWriter, r *http.Request) {
	if s.Attachments == nil {
		writeErr(w, http.StatusServiceUnavailable, "file uploads are not configured")
		return
	}
	writeJSON(w, http.StatusOK, s.Attachments.Limits())
}

// activeContent reports MIME types a browser would execute in the page's
// origin. Both byte routes force these to download: snapshot bytes are
// workspace-authored (untrusted), and the upload allowlist's text/* admits
// text/html — either way, agent- or human-authored HTML must not run on the
// control-plane origin (DESIGN-FILES §8).
func activeContent(mime string) bool {
	m := strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	switch m {
	case "text/html", "application/xhtml+xml", "image/svg+xml", "application/xml", "text/xml":
		return true
	}
	return false
}

// The two ways a file's bytes can be unservable while its record stands.
const (
	contentGone    = "this file's content is no longer stored (expired or lost); its record remains"
	contentCorrupt = "this file's stored content failed its integrity check and will not be served"
)

// serveFile is the ONE byte-serving helper: verified blob content, streamed
// with ranges, nosniff + a no-script CSP, active types forced to download. A
// reference whose bytes are gone answers 410 with the reason — the metadata
// outlives the content by design (§3.1).
func serveFile(w http.ResponseWriter, r *http.Request, f interface {
	io.ReadSeeker
	io.Closer
}, filename, mimeType string, err error) {
	switch {
	case errors.Is(err, filestore.ErrNotFound):
		writeErr(w, http.StatusNotFound, "file not found")
		return
	case errors.Is(err, filestore.ErrContentGone):
		writeErr(w, http.StatusGone, contentGone)
		return
	case errors.Is(err, filestore.ErrContentCorrupt):
		writeErr(w, http.StatusGone, contentCorrupt)
		return
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	disp := "inline"
	if r.URL.Query().Get("download") != "" || activeContent(mimeType) {
		disp = "attachment"
	}
	w.Header().Set("Content-Disposition", disp+`; filename="`+filename+`"`)
	http.ServeContent(w, r, filename, time.Time{}, f)
}

// getAttachment streams one human-given file.
func (s *Server) getAttachment(w http.ResponseWriter, r *http.Request) {
	if s.Attachments == nil {
		writeErr(w, http.StatusNotFound, "file not found")
		return
	}
	f, a, err := s.Attachments.Open(r.Context(), r.PathValue("id"))
	serveFile(w, r, f, a.Filename, a.Mime, err)
}

// getSnapshot streams one engine-captured record (workspace-authored bytes —
// the trust-class headers in serveFile are the point).
func (s *Server) getSnapshot(w http.ResponseWriter, r *http.Request) {
	if s.Snapshots == nil {
		writeErr(w, http.StatusNotFound, "file not found")
		return
	}
	f, sn, err := s.Snapshots.Open(r.Context(), r.PathValue("id"))
	serveFile(w, r, f, sn.Filename, sn.Mime, err)
}

// getSnapshots is the artifacts library: the snapshots of every run the
// caller's run list holds (narrowed by project, ticket, run and flow there),
// then filtered, sorted and paged by the store. Each row carries its run's
// ticket, workshop and flow, and whether its bytes are still stored.
func (s *Server) getSnapshots(w http.ResponseWriter, r *http.Request) {
	out := SnapshotPage{Snapshots: []SnapshotRow{}}
	q, err := snapshotQuery(r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.Snapshots == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	seen, err := s.runsSeen(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	params := r.URL.Query()
	views, err := (&run.Reader{Store: s.Store}).List(r.Context(),
		run.ListFilter{Seen: seen, ProjectID: params.Get("project"), TicketID: params.Get("ticket")})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	runs := map[string]run.View{}
	for _, v := range views {
		if (params.Get("run") == "" || v.RunID == params.Get("run")) && (params.Get("flow") == "" || v.FlowName == params.Get("flow")) {
			runs[v.RunID] = v
			q.RunIDs = append(q.RunIDs, v.RunID)
		}
	}
	if len(q.RunIDs) == 0 {
		writeJSON(w, http.StatusOK, out)
		return
	}
	page, err := s.Snapshots.List(r.Context(), q, params.Get("cursor"))
	switch {
	case errors.Is(err, filestore.ErrBadCursor):
		writeErr(w, http.StatusBadRequest, "cursor: not one this list handed out for this sort")
		return
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, sn := range page.Snapshots {
		v := runs[sn.RunID]
		out.Snapshots = append(out.Snapshots, SnapshotRow{
			ID: sn.ID, RunID: sn.RunID, Kind: sn.Kind, StageID: sn.StageID, Attempt: sn.Attempt,
			PingID: sn.PingID, Name: sn.Name, Type: sn.Type, Path: sn.Path, Filename: sn.Filename,
			Ext: filestore.Ext(sn.Filename), Mime: sn.Mime, Size: sn.Size, Truncated: sn.Truncated,
			CreatedAt: sn.CreatedAt, Stored: sn.Stored, ProjectID: v.ProjectID, TicketID: v.TicketID,
			TicketKey: v.TicketKey, TicketTitle: v.TicketTitle, FlowName: v.FlowName,
		})
	}
	out.Next = page.Next
	writeJSON(w, http.StatusOK, out)
}

// snapshotQuery reads the list's filters, sort and page size; anything it
// does not know is an error, never a silently wider list. Lists are
// comma-separated. A date-only to runs through the end of that day (UTC).
func snapshotQuery(p url.Values) (filestore.SnapshotQuery, error) {
	q := filestore.SnapshotQuery{
		StageID:    p.Get("stage"),
		Types:      commaList(p.Get("type")),
		MimePrefix: strings.ToLower(strings.TrimSpace(p.Get("mime"))),
		Text:       strings.TrimSpace(p.Get("q")),
		Sort:       filestore.SnapshotSort(p.Get("sort")),
	}
	if !filestore.ValidSort(q.SortOrDefault()) {
		return q, fmt.Errorf("sort: one of created_at, filename, size, run")
	}
	switch p.Get("order") {
	case "":
		q.Desc = q.SortOrDefault() == filestore.SortCreated
	case "asc":
	case "desc":
		q.Desc = true
	default:
		return q, fmt.Errorf("order: asc or desc")
	}
	for _, k := range commaList(p.Get("kind")) {
		kind := filestore.SnapshotKind(k)
		if kind != filestore.KindOutput && kind != filestore.KindLog && kind != filestore.KindPingFile && kind != filestore.KindSession {
			return q, fmt.Errorf("kind: one of output, log, ping_file, session")
		}
		q.Kinds = append(q.Kinds, kind)
	}
	for _, e := range commaList(p.Get("ext")) {
		e = strings.ToLower(strings.TrimPrefix(e, "."))
		if e == "" || strings.Contains(e, ".") {
			return q, fmt.Errorf("ext: an extension without dots, as md or json")
		}
		q.Exts = append(q.Exts, e)
	}
	var err error
	if q.From, err = listDate(p.Get("from"), false); err != nil {
		return q, fmt.Errorf("from: %w", err)
	}
	if q.To, err = listDate(p.Get("to"), true); err != nil {
		return q, fmt.Errorf("to: %w", err)
	}
	if l := p.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > filestore.MaxListLimit {
			return q, fmt.Errorf("limit: 1 to %d", filestore.MaxListLimit)
		}
		q.Limit = n
	}
	return q, nil
}

// commaList is a comma-separated parameter's items, trimmed, empties dropped.
func commaList(s string) []string {
	var out []string
	for item := range strings.SplitSeq(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// listDate reads a date (2026-11-29) or a time (RFC 3339); "" is no bound.
// A date as an upper bound means the end of that day: the next midnight.
func listDate(s string, upper bool) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if d, err := time.Parse(time.DateOnly, s); err == nil {
		if upper {
			d = d.AddDate(0, 0, 1)
		}
		return d, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, errors.New("a date (2006-01-02) or an RFC 3339 time")
	}
	return t, nil
}

// postAttachmentsFromSnapshots makes unclaimed attachments of snapshots, to
// claim by id like uploads: the attachment points at the snapshot's blob,
// nothing is copied. Every id is checked before any row is made: one the
// caller may not read is 404, like one that does not exist, so an id
// confirms nothing; one whose bytes are gone is 410.
func (s *Server) postAttachmentsFromSnapshots(w http.ResponseWriter, r *http.Request) {
	if s.Attachments == nil || s.Snapshots == nil {
		writeErr(w, http.StatusServiceUnavailable, "file uploads are not configured")
		return
	}
	var body FromSnapshotsRequest
	if !readJSON(w, r, &body) {
		return
	}
	badCount := fmt.Sprintf("name 1 to %d snapshots", filestore.MaxUploadFiles)
	ids := make([]string, 0, filestore.MaxUploadFiles)
	seen := make(map[string]bool, filestore.MaxUploadFiles)
	for _, id := range body.SnapshotIDs {
		if seen[id] {
			continue
		}
		if len(ids) == filestore.MaxUploadFiles {
			writeErr(w, http.StatusBadRequest, badCount)
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		writeErr(w, http.StatusBadRequest, badCount)
		return
	}
	ctx := r.Context()
	p, _ := auth.PrincipalFrom(ctx)
	snaps := make([]filestore.Snapshot, 0, len(ids))
	for _, id := range ids {
		res, err := s.resourceOf(ctx, ScopeSnapshot, id)
		var sn filestore.Snapshot
		if err == nil {
			sn, err = s.Snapshots.Get(ctx, id)
		}
		if err != nil {
			writeErr(w, http.StatusNotFound, "snapshot not found")
			return
		}
		d, err := s.Authz.Decide(ctx, p, authz.RunRead, res)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !d.Allowed() {
			writeErr(w, http.StatusNotFound, "snapshot not found")
			return
		}
		snaps = append(snaps, sn)
	}
	out := make([]filestore.Attachment, 0, len(snaps))
	for _, sn := range snaps {
		a, err := s.Attachments.FromSnapshot(ctx, auth.UserID(ctx), sn)
		switch {
		case errors.Is(err, filestore.ErrContentGone):
			writeErr(w, http.StatusGone, sn.Filename+": "+contentGone)
			return
		case errors.Is(err, filestore.ErrContentCorrupt):
			writeErr(w, http.StatusGone, sn.Filename+": "+contentCorrupt)
			return
		case err != nil:
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		out = append(out, a)
	}
	writeJSON(w, http.StatusCreated, Uploaded{Attachments: out})
}

// getRunFiles is the run page's ONE fetch: the run's attachments (goal +
// answers, PingID says which) and its snapshots (outputs + logs; ping files
// render on their ping).
func (s *Server) getRunFiles(w http.ResponseWriter, r *http.Request) {
	files, err := s.runFiles(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, files)
}

// runFiles is what a run's Record lists.
func (s *Server) runFiles(ctx context.Context, runID string) (RunFiles, error) {
	out := RunFiles{Attachments: []filestore.Attachment{}, Snapshots: []filestore.Snapshot{}}
	if s.Attachments != nil {
		atts, err := s.Attachments.ForRun(ctx, runID)
		if err != nil {
			return RunFiles{}, err
		}
		out.Attachments = append(out.Attachments, atts...)
	}
	if s.Snapshots != nil {
		snaps, err := s.Snapshots.ForRun(ctx, runID)
		if err != nil {
			return RunFiles{}, err
		}
		for _, sn := range snaps {
			if sn.Kind == filestore.KindPingFile {
				continue
			}
			out.Snapshots = append(out.Snapshots, sn)
		}
	}
	return out, nil
}

// getRunFilesZip is the Record's "Download all": every file the run's Record
// lists, in one zip — outputs/<stage>-<attempt>/, logs/<stage>-<attempt>/,
// sessions/<stage>-<attempt>/ (agent session histories)
// and attachments/. A file whose content is gone (expired, lost, failed its
// integrity check) is left out and named in MISSING.txt, so the archive
// still comes whole. The bytes go out as stored: a zip is never rendered.
func (s *Server) getRunFilesZip(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	files, err := s.runFiles(r.Context(), runID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `attachment; filename="`+zipEntryName("record-"+runID)+`.zip"`)

	zw := zip.NewWriter(w)
	names := map[string]bool{}
	var missing []string
	add := func(dir, filename string, at time.Time, open func() (io.ReadCloser, error)) error {
		name := uniqueZipPath(names, dir, zipEntryName(filename))
		f, err := open()
		if err != nil {
			if errors.Is(err, filestore.ErrContentGone) || errors.Is(err, filestore.ErrContentCorrupt) || errors.Is(err, filestore.ErrNotFound) {
				missing = append(missing, name+": "+err.Error())
				return nil
			}
			return err
		}
		defer f.Close()
		dst, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: at})
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, f)
		return err
	}
	for _, sn := range files.Snapshots {
		dir := "outputs/"
		switch sn.Kind {
		case filestore.KindLog:
			dir = "logs/"
		case filestore.KindSession:
			dir = "sessions/"
		}
		dir += zipEntryName(sn.StageID)
		if sn.Attempt > 0 {
			dir += fmt.Sprintf("-%d", sn.Attempt)
		}
		if err := add(dir+"/", sn.Filename, sn.CreatedAt, func() (io.ReadCloser, error) {
			f, _, err := s.Snapshots.Open(r.Context(), sn.ID)
			return f, err
		}); err != nil {
			slog.Warn("record zip: stopped", "run_id", runID, "err", err)
			return // the headers are out: a cut-off archive is the signal
		}
	}
	for _, a := range files.Attachments {
		if err := add("attachments/", a.Filename, a.CreatedAt, func() (io.ReadCloser, error) {
			f, _, err := s.Attachments.Open(r.Context(), a.ID)
			return f, err
		}); err != nil {
			slog.Warn("record zip: stopped", "run_id", runID, "err", err)
			return
		}
	}
	if len(missing) > 0 {
		if dst, err := zw.Create("MISSING.txt"); err == nil {
			_, _ = io.WriteString(dst, "Listed on the run's Record, but their content is no longer stored:\n\n"+strings.Join(missing, "\n")+"\n")
		}
	}
	if err := zw.Close(); err != nil {
		slog.Warn("record zip: close", "run_id", runID, "err", err)
	}
}

// zipEntryName makes one path segment safe inside an archive: no directory
// parts, no "..", nothing a header or an unzip tool would trip on.
func zipEntryName(s string) string {
	s = strings.NewReplacer("/", "_", "\\", "_", "\"", "_").Replace(strings.TrimSpace(s))
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if s == "" || s == "." || s == ".." {
		return "file"
	}
	return s
}

// uniqueZipPath is dir+name, or "name (2).ext" and on when that is taken.
func uniqueZipPath(taken map[string]bool, dir, name string) string {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	p := dir + name
	for i := 2; taken[p]; i++ {
		p = fmt.Sprintf("%s%s (%d)%s", dir, base, i, ext)
	}
	taken[p] = true
	return p
}

// pingView resolves one ping from the durable projection (finished runs
// answer too) with an engine-registry fallback for bare test servers.
func (s *Server) pingView(r *http.Request, pid string) (run.PingView, error) {
	if s.Pings != nil {
		return s.Pings.GetPing(r.Context(), pid)
	}
	if p := s.Runs.GetPing(pid); p != nil {
		return run.PingView{
			PingID: p.ID, RunID: p.RunID, Type: p.Type, StageID: p.StageID,
			Question: p.Question, Context: p.Context,
			Files: p.Files, FileTypes: p.FileTypes, Link: p.Link, PayloadRef: p.Primary(),
			Form: p.Form, AnswerKind: p.AnswerKind, Status: "pending", RaisedAt: p.RaisedAt,
		}, nil
	}
	return run.PingView{}, fmt.Errorf("ping %s not found", pid)
}

// getPingFiles lists a ping's attached files: the declared refs (from the
// projection — no in-memory registry, so finished runs answer) joined
// server-side with the snapshots captured at raise time. Primary first
// (files[0] matches the ping's payload_ref). An uncaptured ref lists with
// captured:false — visible, not silently substituted.
func (s *Server) getPingFiles(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	view, err := s.pingView(r, pid)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	snaps := map[string]filestore.Snapshot{}
	if s.Snapshots != nil {
		list, err := s.Snapshots.ForPing(r.Context(), pid)
		if err != nil {
			s.Log.Warn("ping snapshots", "ping", pid, "err", err)
		}
		for _, sn := range list {
			if _, dup := snaps[sn.Path]; !dup {
				snaps[sn.Path] = sn
			}
		}
	}
	files := []PingFile{}
	for _, ref := range view.Files {
		item := PingFile{Path: ref, Mime: mimeByExt(ref), Type: view.FileTypes[ref]}
		if sn, ok := snaps[ref]; ok {
			item.Captured = true
			item.SnapshotID = sn.ID
			item.Mime = sn.Mime
			item.Size = sn.Size
		}
		files = append(files, item)
	}
	writeJSON(w, http.StatusOK, PingFiles{Files: files, Link: view.Link})
}

// getPingCuration decodes a question's review documents as the gate showed
// them — each shown file of a review type from its raise-time snapshot —
// for the curation page: the page never parses a review itself, the one
// parser the engine posts with does. A file not captured, or not holding
// what its type promises, lists with the reason: it can only be approved
// as written.
func (s *Server) getPingCuration(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	view, err := s.pingView(r, pid)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	snaps := map[string]filestore.Snapshot{}
	if s.Snapshots != nil {
		list, err := s.Snapshots.ForPing(r.Context(), pid)
		if err != nil {
			s.Log.Warn("ping snapshots", "ping", pid, "err", err)
		}
		for _, sn := range list {
			if _, dup := snaps[sn.Path]; !dup && sn.Kind == filestore.KindPingFile {
				snaps[sn.Path] = sn
			}
		}
	}
	out := CurationView{Documents: []CurationDocument{}}
	for _, ref := range view.Files {
		typ := view.FileTypes[ref]
		switch typ {
		case agentspec.TypeReviewThreads, agentspec.TypeReviewReplies, agentspec.TypeMRThreads:
		default:
			continue
		}
		doc := CurationDocument{Path: ref, Type: typ}
		sn, ok := snaps[ref]
		if !ok {
			doc.Error = "not captured when the question was raised"
			out.Documents = append(out.Documents, doc)
			continue
		}
		data, _, err := s.Snapshots.Bytes(r.Context(), sn.ID)
		if err != nil {
			doc.Error = err.Error()
			out.Documents = append(out.Documents, doc)
			continue
		}
		doc.Captured = true
		switch typ {
		case agentspec.TypeReviewThreads:
			if rev, err := reviewfile.ParseReview(ref, data); err != nil {
				doc.Error = err.Error()
			} else {
				doc.Review = rev
			}
		case agentspec.TypeReviewReplies:
			if list, err := reviewfile.ParseReplies(ref, data); err != nil {
				doc.Error = err.Error()
			} else if list == nil {
				doc.Replies = []reviewfile.Reply{}
			} else {
				doc.Replies = list
			}
		case agentspec.TypeMRThreads:
			if th, err := reviewfile.ParseThreads(ref, data); err != nil {
				doc.Error = err.Error()
			} else if out.Threads == nil {
				out.Threads = th
			}
		}
		out.Documents = append(out.Documents, doc)
	}
	writeJSON(w, http.StatusOK, out)
}

// fileRoutes is uploads and the captured record.
func (s *Server) fileRoutes() []Route {
	return []Route{
		{Method: "POST", Path: "/api/attachments", ID: "uploadAttachments", Tag: tagFiles,
			Summary: "Upload files to attach to a ticket, a goal or an answer",
			Handler: s.postAttachments, Returns: Uploaded{}, Status: http.StatusCreated,
			Accepts: "multipart/form-data", Action: authz.RunOperate},
		{Method: "GET", Path: "/api/attachments/limits", ID: "getAttachmentLimits", Tag: tagFiles,
			Summary: "Upload policy: size cap and accepted types",
			Handler: s.getAttachmentLimits, Returns: filestore.UploadLimits{}, Action: authz.RunRead},
		{Method: "POST", Path: "/api/attachments/from-snapshots", ID: "attachSnapshots", Tag: tagFiles,
			Summary: "Make attachments of engine-captured records, to claim by id like uploads",
			Doc: "Each attachment shares its snapshot's stored bytes (nothing is copied) and is the caller's, unclaimed, until a ticket, " +
				"run or answer claims it. 1 to 8 distinct ids; every id is checked first: one that does not exist or that the caller " +
				"may not read is 404, one whose content is no longer stored is 410. Answers in request order.",
			Handler: s.postAttachmentsFromSnapshots, Body: FromSnapshotsRequest{}, Returns: Uploaded{}, Status: http.StatusCreated,
			Action: authz.RunOperate},
		{Method: "GET", Path: "/api/snapshots", ID: "listSnapshots", Tag: tagFiles,
			Summary: "The artifacts library: engine-captured records of every run one sees, newest first",
			Doc: "Lists are comma-separated; filters combine. Each row carries its run's ticket, workshop and flow, and whether its " +
				"bytes are still stored. An unknown sort, order, kind, date, limit or a cursor from another sort is 400.",
			Query: []Param{
				{Name: "project", Doc: "only this workshop's runs"},
				{Name: "run", Doc: "only this run"},
				{Name: "ticket", Doc: "only runs of this ticket"},
				{Name: "flow", Doc: "only runs of this flow (by name)"},
				{Name: "stage", Doc: "only this stage"},
				{Name: "kind", Doc: "output (default), log, ping_file, session (agent session histories); comma-separated"},
				{Name: "type", Doc: "output port types (file, verdict...), unknown for none recorded; comma-separated"},
				{Name: "ext", Doc: "filename extensions (md, json); comma-separated"},
				{Name: "mime", Doc: "a MIME type prefix (image/, text/markdown)"},
				{Name: "q", Doc: "text in the filename, the workspace path or the output name"},
				{Name: "from", Doc: "captured at or after: a date (2026-11-29) or an RFC 3339 time"},
				{Name: "to", Doc: "captured before: an RFC 3339 time, or a date (through the end of that day, UTC)"},
				{Name: "sort", Doc: "created_at (default), filename, size or run", Enum: []string{"created_at", "filename", "size", "run"}},
				{Name: "order", Doc: "asc or desc (default: desc for created_at, asc otherwise)", Enum: []string{"asc", "desc"}},
				{Name: "cursor", Doc: "the previous page's next"},
				{Name: "limit", Doc: "page size (default 50, at most 200)", Type: "integer"},
			},
			Handler: s.getSnapshots, Returns: SnapshotPage{}, Action: authz.RunRead},
		{Method: "GET", Path: "/api/attachments/{id}", ID: "downloadAttachment", Tag: tagFiles,
			Summary: "Download one uploaded file",
			Handler: s.getAttachment, Produces: "application/octet-stream", Scope: ScopeAttachment, Action: authz.RunRead},
		{Method: "GET", Path: "/api/snapshots/{id}", ID: "downloadSnapshot", Tag: tagFiles,
			Summary: "Download one engine-captured record",
			Handler: s.getSnapshot, Produces: "application/octet-stream", Scope: ScopeSnapshot, Action: authz.RunRead},
		{Method: "GET", Path: "/api/runs/{id}/files", ID: "getRunFiles", Tag: tagFiles,
			Summary: "Everything filed under a run: human uploads and engine captures",
			Handler: s.getRunFiles, Returns: RunFiles{}, Scope: ScopeRun, Action: authz.RunRead},
		{Method: "GET", Path: "/api/runs/{id}/files.zip", ID: "downloadRunFiles", Tag: tagFiles,
			Summary: "Everything on a run's Record, in one zip",
			Doc: "outputs/<stage>-<attempt>/, logs/<stage>-<attempt>/, sessions/<stage>-<attempt>/ (agent session histories) and " +
				"attachments/. A file whose content is no longer stored is " +
				"left out and named in MISSING.txt.",
			Handler: s.getRunFilesZip, Produces: "application/zip", Scope: ScopeRun, Action: authz.RunRead},
	}
}
