package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"apothecary/internal/platform/logs"
)

// The uncut store keeps, whole, each transcript text the log keeps cut
// (maxPromptText, maxMessageText, maxThoughtText): a run's session history
// (sessionhistory.go) puts it back where the log's copy was cut. One file per
// text under <RunsDir>/sessions/<run>/, named by a random ref the event
// carries (agent_prompted's and agent_message's Uncut). The text is redacted
// before it is written, and it is written before the event that names it is
// appended: a crash leaves at most a file no event names, never a ref with
// nothing behind it. The run's directory goes when the run ends.

// uncutDir is the run's directory in the uncut store; "" when the engine has
// no runs directory (the store is off, and the history says so).
func (e *Engine) uncutDir(runID string) string {
	if e.cfg.RunsDir == "" || runID == "" {
		return ""
	}
	return filepath.Join(e.cfg.RunsDir, "sessions", runID)
}

// keepUncut writes text, redacted, to the run's uncut store and returns its
// ref; "" when the store is off or the write failed (logged): the history
// then reports the cut as one whose whole text was not kept.
func (x *exec) keepUncut(text string) string {
	dir := x.e.uncutDir(x.rs.RunID)
	if dir == "" {
		return ""
	}
	ref := strings.ToLower(x.e.newID())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		x.e.log.WarnContext(x.bg, "keeping an uncut transcript text", logs.RunID, x.rs.RunID, "err", err)
		return ""
	}
	if err := os.WriteFile(filepath.Join(dir, ref), []byte(x.redact.Scrub(text)), 0o600); err != nil {
		x.e.log.WarnContext(x.bg, "keeping an uncut transcript text", logs.RunID, x.rs.RunID, "err", err)
		return ""
	}
	return ref
}

// uncut reads a text keepUncut kept.
func (e *Engine) uncut(runID, ref string) (string, error) {
	dir := e.uncutDir(runID)
	if dir == "" {
		return "", errors.New("the engine keeps no uncut texts (no runs directory)")
	}
	if ref == "" || ref != filepath.Base(ref) || strings.HasPrefix(ref, ".") {
		return "", fmt.Errorf("bad uncut ref %q", ref)
	}
	b, err := os.ReadFile(filepath.Join(dir, ref))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// dropUncut removes a run's uncut store: the run has ended, and its session
// histories hold what they needed of it.
func (e *Engine) dropUncut(runID string) {
	dir := e.uncutDir(runID)
	if dir == "" {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		e.log.Warn("removing a run's uncut transcript texts", logs.RunID, runID, "err", err)
	}
}
