package engine

// A read_only stage's working tree
// (docs/notes/2026-12-20-a-finished-attempts-session-is-muted-not-closed.md):
// its agent may change nothing of any checkout, and nothing in the
// filesystem holds it — or anyone else — to that. So the engine looks: each
// checkout's working copy as the attempt starts (stage_started's trees), and
// again as its agent raises a question and as the attempt ends. A tree that
// moved is recorded (working_tree_changed), with the paths, before the
// question is put or the attempt's outputs are read: the engine's record,
// whoever changed it, never the agent's choice to say so. Best effort, as
// hand edits are, and it never fails the stage.

import (
	"maps"

	"apothecary/internal/flow"
	"apothecary/internal/run/event"
)

// readOnlyAgent reports whether st runs a read_only agent.
func (x *exec) readOnlyAgent(st *flow.Stage) bool {
	if st.Type != flow.StageAgent {
		return false
	}
	sp := x.rs.Flow.Agent(st.Agent)
	return sp != nil && sp.ReadOnly
}

// readOnlyBaseline is each checkout's working tree for a read_only agent's
// new attempt to start on — nil for any other stage, which takes none.
func (x *exec) readOnlyBaseline(st *flow.Stage) map[string]string {
	if !x.readOnlyAgent(st) {
		return nil
	}
	return x.workTrees()
}

// readOnlyTreeWhy is what the check says of a checkout it cannot read.
var readOnlyTreeWhy = treeReasons{
	noAfter: "its working copy could not be read",
	gone:    "the working copy the attempt started on is gone — the workspace was recreated",
}

// checkReadOnlyTree compares a read_only stage's working trees now with the
// last ones the engine saw in its attempt, and records what moved. A stage
// with no trees seen (not read_only, or an attempt started before the check
// existed) is not looked at.
func (x *exec) checkReadOnlyTree(st *flow.Stage, when string) error {
	seen := x.rs.SeenTrees[st.ID]
	if len(seen) == 0 || x.ctx.Err() != nil {
		return nil // a cancelled run's git reads nothing
	}
	now := x.workTrees()
	rec := &event.WorkingTreeChanged{StageID: st.ID, Attempt: x.rs.Attempts[st.ID], When: when}
	for _, co := range x.runCheckouts() {
		before, after := seen[co.Name], now[co.Name]
		if before == "" || before == after {
			continue
		}
		ed := x.compareTrees(co, before, after, readOnlyTreeWhy)
		if len(ed.Paths) == 0 && ed.Unknown == "" {
			continue // a tree of other bytes, the same files
		}
		rec.Checkouts = append(rec.Checkouts, ed)
	}
	if len(rec.Checkouts) == 0 {
		return nil
	}
	rec.Trees = maps.Clone(now)
	return x.append(rec)
}
