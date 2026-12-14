package engine

// Ports, checked (FLOWLANG §4): every file a stage reads must be there before
// it runs (unless the port is optional) and hold its port's shape — a type
// the engine checks with a schema, a flow schema — and every file it writes
// must hold its shape once it ends. A writer's check catches its own
// mistakes; a reader's catches what something outside the flow wrote.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"apothecary/internal/flow"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/platform/shell"
	"apothecary/internal/ports/envport"
	"apothecary/internal/run/event"
)

// structuredFile is one file a stage reads or writes, its port's type, and
// the schemas it must satisfy (none: it only has to be there). A dir is a
// files port: a directory that has to hold at least one file, and no schema.
type structuredFile struct {
	path     string
	optional bool
	dir      bool
	typ      string
	schemas  []*flow.DataSchema
}

// checkFiles reads and validates each file against every one of its
// schemas: the paths that are not there (an optional one is let go), and
// every violation of those that are — all at once, for the next attempt to
// fix them together. err is a file the workspace could not be asked about
// (unreadable): nothing is known about it, so neither list may name it.
// A reading stage checks a file without the keys its type retired
// (flow.DropRetired): a writer is held to the type as it is now.
func (x *exec) checkFiles(files []structuredFile, reading bool) (missing, invalid []string, err error) {
	for _, f := range files {
		if f.dir {
			held, lerr := x.dirFiles(f.path)
			if lerr != nil && !absent(lerr) {
				return nil, nil, unreadable(f.path, lerr)
			}
			if len(held) == 0 && !f.optional {
				missing = append(missing, emptyDir(f.path))
			}
			continue
		}
		data, rerr := x.readFile(f.path)
		if rerr != nil {
			if !absent(rerr) {
				return nil, nil, unreadable(f.path, rerr)
			}
			if !f.optional {
				missing = append(missing, expectedAt(f.path))
			}
			continue
		}
		if len(f.schemas) == 0 {
			continue
		}
		v, derr := flow.DecodeStructured(f.path, data)
		if derr != nil {
			invalid = append(invalid, derr.Error())
			continue
		}
		if reading {
			flow.DropRetired(f.typ, v)
		}
		for _, s := range f.schemas {
			if err := s.CheckValue(f.path, v); err != nil {
				invalid = append(invalid, err.Error())
			}
		}
	}
	return missing, invalid, nil
}

// absent reports whether a read's error is an answer about the file: it is
// not there, or it escapes the checkout. Any other error is the workspace
// failing to answer (the adapter has already tried again), which says
// nothing about the file — calling it missing would blame the stage that
// wrote it, route on_fail, and send an agent to redo work that is there.
func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, envport.ErrOutsideCheckout)
}

// unreadable is a port's file the workspace could not be asked about.
func unreadable(path string, err error) error {
	return fmt.Errorf("the workspace could not be read (%s): %w", path, err)
}

// portFiles are the file ports of a list — engine sources dropped — with the
// schemas each must hold.
func (x *exec) portFiles(ports []flow.Port) []structuredFile {
	var out []structuredFile
	for _, p := range ports {
		if flow.IsEngineSource(p.Value) {
			continue
		}
		out = append(out, structuredFile{flow.FilePath(p.Value), p.Optional, p.Type == agentspec.TypeFiles, p.Type, x.rs.Flow.PortSchemas(p)})
	}
	return out
}

// emptyDir names a files port that holds nothing, the way a missing file is
// named by its path.
func emptyDir(dir string) string { return dir + " (no file in it)" }

// checkStructuredOutputs validates every output of a stage that declares a
// structure, after the existence check: what is wrong, or "".
func (x *exec) checkStructuredOutputs(st *flow.Stage) (string, error) {
	missing, invalid, err := x.checkFiles(x.portFiles(st.Outputs), false)
	for _, m := range missing { // unreachable after the existence check
		invalid = append(invalid, m+": not readable")
	}
	return strings.Join(invalid, "\n"), err
}

// checkStructuredInputs checks the files a stage reads before it starts:
// the reason (input_missing, input_invalid, or infra when the workspace
// could not be read) and what is wrong, or "" when they hold.
func (x *exec) checkStructuredInputs(st *flow.Stage) (reason, msg string) {
	missing, invalid, err := x.checkFiles(x.portFiles(st.Inputs), true)
	switch {
	case err != nil:
		return event.ReasonInfra, err.Error()
	case len(missing) > 0:
		return event.ReasonInputMissing, fmt.Sprintf("declared input(s) not readable: %s", strings.Join(missing, ", "))
	case len(invalid) > 0:
		return event.ReasonInputInvalid, strings.Join(invalid, "\n")
	}
	return "", ""
}

// inputsFailed ends a stage whose inputs do not hold, before it ran:
// upstream wiring takes on_fail; a workspace that could not be read fails
// the run, which a retry picks up where it stopped.
func (x *exec) inputsFailed(st *flow.Stage, reason, msg, feed string) error {
	if err := x.append(&event.StageFailed{StageID: st.ID, Reason: reason, Error: msg}); err != nil {
		return err
	}
	if reason == event.ReasonInfra {
		return x.fail("infrastructure error: " + msg)
	}
	return x.takeEdge(st, flow.EdgeFail, feed)
}

// commitMessage is a commit_message file, checked against its built-in
// schema: a one-line subject, an optional body.
type commitMessage struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// text is the message git records: the subject, then the body after a
// blank line.
func (m commitMessage) text() string {
	if body := strings.TrimSpace(m.Body); body != "" {
		return strings.TrimSpace(m.Subject) + "\n\n" + body + "\n"
	}
	return strings.TrimSpace(m.Subject) + "\n"
}

func parseCommitMessage(path string, data []byte) (commitMessage, error) {
	var m commitMessage
	if err := flow.TypeSchema(agentspec.TypeCommitMessage).Check(path, data); err != nil {
		return m, err
	}
	v, _ := flow.DecodeStructured(path, data) // decoded once already by Check
	b, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	return m, err
}

// commitScript stages everything and commits it with the message read from
// stdin — a checkout with nothing to commit is left alone, so a re-entry
// after the commit landed is a no-op.
const commitScript = `git add -A && if git diff --cached --quiet; then echo "nothing to commit"; else printf '%%s' %s | git commit -F -; fi`

// actionCommit commits the uncommitted work: the subject's checkout when the
// chain acts on one merge request, every checkout otherwise — what
// push_branch publishes next. The message is a run file, in the run
// directory, read once for every checkout.
func (x *exec) actionCommit(st *flow.Stage) (bool, error) {
	path := inputPath(st, "message")
	data, err := x.readFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return x.actionFail(st, event.ReasonInputMissing, "declared input(s) not readable: "+path)
		}
		return x.infraFail(st, "commit: "+err.Error())
	}
	msg, err := parseCommitMessage(path, data)
	if err != nil {
		return x.actionFail(st, event.ReasonInputInvalid, err.Error())
	}
	cos := x.rs.Checkouts
	if co := x.rs.SubjectCheckout(); co != nil {
		cos = []event.Checkout{*co}
	}
	script := fmt.Sprintf(commitScript, shell.Quote(msg.text()))
	for _, co := range cos {
		x.noteStrayRunFolders(st, co.Dir)
		res, err := x.gitIn(co.Dir, script)
		if err != nil {
			return x.infraFail(st, "commit: "+err.Error())
		}
		if res.ExitCode != 0 {
			return x.actionFail(st, event.ReasonExitNonzero, fmt.Sprintf("committing in %s was refused: %s", co.Name, shell.Tail(res.Output, 2<<10)))
		}
	}
	return false, nil
}
