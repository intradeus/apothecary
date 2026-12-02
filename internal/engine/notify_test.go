package engine

import (
	"context"
	"testing"

	"apothecary/internal/ports/notifyport"
)

// A notification links back to what it asks the human about: the ping when
// there is one, else the run; nothing when the UI's origin is unknown, and
// never over the caller's own link.
func TestNotifyLinksToThePingElseTheRun(t *testing.T) {
	for _, c := range []struct {
		name, origin string
		n            notifyport.Notification
		want         string
	}{
		{"ping", "https://apo.example", notifyport.Notification{RunID: "r1", PingID: "p1"}, "https://apo.example/inbox/p1"},
		{"trailing slash", "https://apo.example/", notifyport.Notification{RunID: "r1", PingID: "p1"}, "https://apo.example/inbox/p1"},
		{"run only", "https://apo.example", notifyport.Notification{RunID: "r1"}, "https://apo.example/runs/r1"},
		{"neither", "https://apo.example", notifyport.Notification{UserID: "u"}, ""},
		{"origin unknown", "", notifyport.Notification{RunID: "r1", PingID: "p1"}, ""},
		{"caller's link", "https://apo.example", notifyport.Notification{PingID: "p1", URL: "https://mr/1"}, "https://mr/1"},
		{"escaped", "https://apo.example", notifyport.Notification{PingID: "a b/c"}, "https://apo.example/inbox/a%20b%2Fc"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarnessWith(t, func(_ *harness, d *Deps) { d.Config.PublicURL = c.origin }, mustFlow(t, loopFlowDoc))
			h.e.notify(context.Background(), c.n)
			if sent := h.ch.Sent(); len(sent) != 1 || sent[0].URL != c.want {
				t.Errorf("sent = %+v, want URL %q", sent, c.want)
			}
		})
	}
}
