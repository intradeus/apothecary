package items

import (
	"testing"

	"apothecary/internal/run/runinput"
)

// A ticket names the run's branch before a merge request puts its checkout
// on its own: registration order is preparation order. Nothing, which
// prepares none, comes last.
func TestAllRegistersEveryKindInOrder(t *testing.T) {
	ks := All().Kinds()
	if len(ks) != 3 || ks[0].Name() != "ticket" || ks[1].Name() != "merge_request" || ks[2].Name() != "nothing" {
		t.Errorf("kinds = %v", ks)
	}
}

// On is what a start names no configuration for: the default of its kind
// and type. A merge request decides it even with a ticket along; a ticket
// brings its type; a start on neither is on nothing. Only a ticket has
// types.
func TestOnIsTheKindAndTypeADefaultIsFor(t *testing.T) {
	mr := runinput.Input{MR: &runinput.MR{IID: 7}}
	fix := runinput.Ticket{TicketID: "tk", ChangeType: "fix"}
	for _, c := range []struct {
		name      string
		t         runinput.Ticket
		in        runinput.Input
		kind, typ string
	}{
		{"a merge request", runinput.Ticket{Title: "x"}, mr, "merge_request", ""},
		{"a merge request with a ticket", fix, mr, "merge_request", ""},
		{"a fix", fix, runinput.Input{}, "ticket", "fix"},
		{"a ticket with no change type", runinput.Ticket{TicketID: "tk"}, runinput.Input{}, "ticket", "feat"},
		{"neither", runinput.Ticket{Title: "x"}, runinput.Input{}, "nothing", ""},
	} {
		if kind, typ := All().On("p", c.t, c.in); kind != c.kind || typ != c.typ {
			t.Errorf("%s: on %q/%q, want %q/%q", c.name, kind, typ, c.kind, c.typ)
		}
	}
	for _, k := range All().Kinds() {
		if k.Name() != "ticket" && (k.Types() != nil || k.Type(fix, mr) != "") {
			t.Errorf("%s has types %v / %q", k.Name(), k.Types(), k.Type(fix, mr))
		}
	}
}
