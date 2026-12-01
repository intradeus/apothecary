package main

// `apothecary-shim cache restore|save`: a workshop's cached folders, moved
// between the sandbox and the project's gateway as tar+gzip (the standard
// library's; the run volume's disk, not the codec, bounds the speed).
//
//	cache restore --url <gw>/caches/<name> --into <dir> [--keep-free <percent>]
//	cache save    --url <gw>/caches/<name> --from <dir> --base <version|none> --commit <sha> --key <setup key> --max <bytes>
//
// The provisioner runs both in the sandbox: restore before the workspace's
// setup, into a folder that does not exist yet; save after a clean run's
// setup, inside its write window. Restore is where an archive is trusted
// least: every entry is written through an os.Root of the folder, so no
// name, link or hard link reaches outside it, and an archive with an
// absolute or .. name, a link pointing out, a device, a FIFO, a socket or a
// setuid or setgid bit is refused whole (the folder is removed, and the
// exit says the version is broken, so a save can replace it). Save never
// follows a link: one is archived as a link, unless it points out of the
// folder, which a restore would refuse: it is left out.
//
// Exit codes, so the provisioner can say what happened:
//
//	0 done (a JSON summary on stdout)   3 a miss: no such cache
//	4 too big to save (over --max)       5 would not fit on the volume
//	6 the folder is already there        7 nothing to save
//	8 the cache moved on since its base  9 the gateway refused the write
//	10 the archive was refused (a JSON summary naming its version on stdout)
//	1 anything else

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	cacheExitMiss     = 3
	cacheExitTooBig   = 4
	cacheExitNoRoom   = 5
	cacheExitThere    = 6
	cacheExitNothing  = 7
	cacheExitConflict = 8
	cacheExitRefused  = 9
	cacheExitBroken   = 10
)

// cacheError carries an exit code to the command line.
type cacheError struct {
	code int
	msg  string
}

func (e *cacheError) Error() string { return e.msg }

func cacheErr(code int, format string, a ...any) error {
	return &cacheError{code: code, msg: fmt.Sprintf(format, a...)}
}

// cacheSummary is what a restore or a save prints when done.
type cacheSummary struct {
	Version  string  `json:"version,omitempty"`
	Commit   string  `json:"commit,omitempty"`
	Key      string  `json:"key,omitempty"`
	Bytes    int64   `json:"bytes"`
	Unpacked int64   `json:"unpacked"`
	Files    int64   `json:"files"`
	Seconds  float64 `json:"seconds"`
}

func runCache(args []string) {
	if len(args) == 0 {
		usage()
	}
	var sum cacheSummary
	var err error
	switch args[0] {
	case "restore":
		fl := flag.NewFlagSet("cache restore", flag.ExitOnError)
		url := fl.String("url", "", "the cache's URL on the gateway")
		into := fl.String("into", "", "the folder to restore into (must not hold anything)")
		keep := fl.Int("keep-free", 25, "the share of the volume a restore must leave free, in percent")
		_ = fl.Parse(args[1:])
		sum, err = cacheRestore(cacheClient(), *url, *into, *keep)
	case "save":
		fl := flag.NewFlagSet("cache save", flag.ExitOnError)
		url := fl.String("url", "", "the cache's URL on the gateway")
		from := fl.String("from", "", "the folder to save")
		base := fl.String("base", "none", "the version the save starts from, or none")
		commit := fl.String("commit", "", "the commit the workspace was set up from")
		key := fl.String("key", "", "what else the workspace was set up from (its definition, the cache's row)")
		max := fl.Int64("max", 4<<30, "the most the folder may hold, in bytes")
		_ = fl.Parse(args[1:])
		sum, err = cacheSave(cacheClient(), *url, *from, *base, *commit, *key, *max)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "cache:", err)
		var ce *cacheError
		if errors.As(err, &ce) {
			if ce.code == cacheExitBroken {
				_ = json.NewEncoder(os.Stdout).Encode(sum)
			}
			os.Exit(ce.code)
		}
		os.Exit(1)
	}
	_ = json.NewEncoder(os.Stdout).Encode(sum)
}

// cacheClient talks to the gateway over the run's tunnel: connecting and
// the first answer are bounded, the transfer is not (archives run to GBs).
func cacheClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		ResponseHeaderTimeout: time.Minute,
	}}
}

// archURL is the cache's URL for this machine's architecture.
func archURL(url string, query ...string) string {
	return url + "?" + strings.Join(append([]string{"arch=" + runtime.GOARCH}, query...), "&")
}

// --- restore -----------------------------------------------------------------

// volumeStat is the volume holding path's size and free bytes (0, 0:
// unknown). A variable so a test can fill a volume.
var volumeStat = statVolume

func cacheRestore(c *http.Client, url, into string, keepFree int) (cacheSummary, error) {
	start := time.Now()
	if url == "" || into == "" {
		return cacheSummary{}, errors.New("restore needs --url and --into")
	}
	if entries, err := os.ReadDir(into); err == nil && len(entries) > 0 {
		return cacheSummary{}, cacheErr(cacheExitThere, "%s already holds files: kept as it is", into)
	}
	resp, err := c.Get(archURL(url))
	if err != nil {
		return cacheSummary{}, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return cacheSummary{}, cacheErr(cacheExitMiss, "no such cache yet")
	default:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return cacheSummary{}, fmt.Errorf("the gateway answered %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	sum := cacheSummary{Version: resp.Header.Get("X-Cache-Version"), Commit: resp.Header.Get("X-Cache-Commit"),
		Key: resp.Header.Get("X-Cache-Key"), Bytes: resp.ContentLength}
	sum.Unpacked, _ = strconv.ParseInt(resp.Header.Get("X-Cache-Unpacked"), 10, 64)
	if err := os.MkdirAll(into, 0o755); err != nil {
		return cacheSummary{}, err
	}
	if total, free := volumeStat(into); total > 0 && free-sum.Unpacked < total/100*int64(keepFree) {
		_ = os.Remove(into)
		return cacheSummary{}, cacheErr(cacheExitNoRoom, "%d bytes unpacked would leave less than %d%% of the volume free", sum.Unpacked, keepFree)
	}
	files, err := extract(resp.Body, into)
	if err != nil {
		_ = os.RemoveAll(into)
		return cacheSummary{Version: sum.Version}, cacheErr(cacheExitBroken, "the archive was refused, %s is left empty: %v", into, err)
	}
	sum.Files, sum.Seconds = files, time.Since(start).Seconds()
	return sum, nil
}

// extract unpacks a tar+gzip stream into dir through an os.Root of it, and
// counts its regular files. Folders are made writable while they fill and
// get their own mode and time last, deepest first (a Go module cache's
// folders are read-only).
func extract(r io.Reader, dir string) (int64, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return 0, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	type folder struct {
		name  string
		mode  fs.FileMode
		mtime time.Time
	}
	var folders []folder
	var files int64
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		name, err := entryName(h.Name)
		if err != nil {
			return 0, err
		}
		if h.Mode&(0o4000|0o2000) != 0 {
			return 0, fmt.Errorf("%s: a setuid or setgid bit", h.Name)
		}
		perm := fs.FileMode(h.Mode).Perm()
		if name == "." {
			if h.Typeflag == tar.TypeDir {
				folders = append(folders, folder{".", perm, h.ModTime})
			}
			continue
		}
		if parent := path.Dir(name); parent != "." {
			if err := root.MkdirAll(parent, 0o755); err != nil {
				return 0, err
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o755); err != nil {
				return 0, err
			}
			folders = append(folders, folder{name, perm, h.ModTime})
		case tar.TypeReg:
			f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return 0, err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err == nil {
				err = root.Chmod(name, perm)
			}
			if err == nil {
				err = root.Chtimes(name, h.ModTime, h.ModTime)
			}
			if err != nil {
				return 0, err
			}
			files++
		case tar.TypeSymlink:
			if err := linkInside(name, h.Linkname); err != nil {
				return 0, err
			}
			if err := root.Symlink(h.Linkname, name); err != nil {
				return 0, err
			}
		case tar.TypeLink:
			target, err := entryName(h.Linkname)
			if err == nil {
				err = root.Link(target, name)
			}
			if err != nil {
				return 0, fmt.Errorf("%s: a hard link: %w", h.Name, err)
			}
			files++
		default:
			return 0, fmt.Errorf("%s: not a file, a folder or a link (type %q)", h.Name, h.Typeflag)
		}
	}
	for _, f := range slices.Backward(folders) {
		if err := root.Chmod(f.name, f.mode|0o700); err != nil {
			return 0, err
		}
		_ = root.Chtimes(f.name, f.mtime, f.mtime)
		if f.mode&0o700 != 0o700 {
			if err := root.Chmod(f.name, f.mode); err != nil {
				return 0, err
			}
		}
	}
	return files, nil
}

// entryName cleans an archive name, refusing an absolute one or one that
// climbs out with ..
func entryName(n string) (string, error) {
	if path.IsAbs(n) {
		return "", fmt.Errorf("%s: an absolute name", n)
	}
	for _, part := range strings.Split(n, "/") {
		if part == ".." {
			return "", fmt.Errorf("%s: a name with ..", n)
		}
	}
	return path.Clean(n), nil
}

// linkInside refuses a link at name whose target is absolute or leads out
// of the folder.
func linkInside(name, target string) error {
	if target == "" || path.IsAbs(target) {
		return fmt.Errorf("%s: a link to %q, outside the folder", name, target)
	}
	if t := path.Join(path.Dir(name), target); t == ".." || strings.HasPrefix(t, "../") {
		return fmt.Errorf("%s: a link to %q, outside the folder", name, target)
	}
	return nil
}

// --- save --------------------------------------------------------------------

func cacheSave(c *http.Client, url, from, base, commit, key string, max int64) (cacheSummary, error) {
	start := time.Now()
	if url == "" || from == "" {
		return cacheSummary{}, errors.New("save needs --url and --from")
	}
	var sum cacheSummary
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			sum.Unpacked += info.Size()
			sum.Files++
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) || (err == nil && sum.Files == 0) {
		return cacheSummary{}, cacheErr(cacheExitNothing, "%s holds no file", from)
	}
	if err != nil {
		return cacheSummary{}, err
	}
	if sum.Unpacked > max {
		return cacheSummary{}, cacheErr(cacheExitTooBig, "%s holds %d bytes, more than its %d", from, sum.Unpacked, max)
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(archive(pw, from)) }()
	req, err := http.NewRequest(http.MethodPut, archURL(url, "base="+base), pr)
	if err != nil {
		pr.Close()
		return cacheSummary{}, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Cache-Unpacked", strconv.FormatInt(sum.Unpacked, 10))
	req.Header.Set("X-Cache-Files", strconv.FormatInt(sum.Files, 10))
	req.Header.Set("X-Cache-Commit", commit)
	req.Header.Set("X-Cache-Key", key)
	resp, err := c.Do(req)
	if err != nil {
		return cacheSummary{}, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	switch resp.StatusCode {
	case http.StatusCreated:
	case http.StatusConflict:
		return cacheSummary{}, cacheErr(cacheExitConflict, "the cache moved on since %s: another run saved it", base)
	case http.StatusForbidden:
		return cacheSummary{}, cacheErr(cacheExitRefused, "the gateway refused the write: %s", strings.TrimSpace(string(b)))
	default:
		return cacheSummary{}, fmt.Errorf("the gateway answered %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var head struct {
		Version string `json:"version"`
		Bytes   int64  `json:"bytes"`
	}
	_ = json.Unmarshal(b, &head)
	sum.Version, sum.Bytes, sum.Seconds = head.Version, head.Bytes, time.Since(start).Seconds()
	return sum, nil
}

// archive writes dir as tar+gzip to w: folders, regular files and links,
// names relative to dir, no owner, times kept. A link is archived as a link,
// never followed; a file is opened without following one either, so a file
// swapped for a link during the walk is refused, not read through. A link
// out of the folder (absolute, or climbing out) is left out: a restore
// refuses an archive holding one, so saving it would break the cache.
func archive(w io.Writer, dir string) error {
	zw, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(zw)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		link := ""
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			if link, err = os.Readlink(p); err != nil {
				return err
			}
			if linkInside(filepath.ToSlash(rel), link) != nil {
				return nil
			}
		case d.IsDir(), d.Type().IsRegular():
		default:
			return nil // a socket, a FIFO, a device: not a cache's
		}
		h, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		h.Name = filepath.ToSlash(rel)
		if d.IsDir() {
			h.Name += "/"
		}
		h.Uid, h.Gid, h.Uname, h.Gname = 0, 0, "", ""
		h.Mode &= 0o777
		h.Format = tar.FormatPAX
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		f, err := openNoFollow(p)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := io.CopyN(tw, f, h.Size); err != nil {
			return fmt.Errorf("%s changed while it was saved: %w", rel, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return zw.Close()
}
