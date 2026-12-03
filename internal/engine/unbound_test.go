package engine

import (
	"context"
	"strings"
	"testing"

	"apothecary/internal/run/event"
	"apothecary/internal/run/runinput"
)

// A flow that leaves its model to the project: the document is fine, the
// run is refused until its configuration sets a value or the run brings one.
const unboundFlowDoc = `name: unbound
version: 5
parameters:
  harness: fake
  review_model: { type: string, default: $model, description: "the reviewer's model" }
agents:
  - name: builder
    prompt: build
main:
  - { id: build, type: agent, agent: builder, harness: $harness, model: $model }
  - { id: review, type: agent, agent: builder, harness: $harness, model: $review_model, on_success: done }
`

func TestUnboundModelRefusesTheRunUntilBound(t *testing.T) {
	h := newHarness(t, mustFlow(t, unboundFlowDoc))
	ctx := context.Background()
	for _, flowName := range []string{"", "unbound"} { // the default configuration, then a custom start
		_, err := h.e.CreateRun(ctx, runinput.Ticket{Title: "T"}, flowName, testProject)
		if err == nil || !strings.Contains(err.Error(), "preflight: parameters") || !strings.Contains(err.Error(), `"model" has no value (read by build, review)`) || !strings.Contains(err.Error(), "Workshop → Configurations") {
			t.Fatalf("flow %q: err = %v, want the unbound refusal naming the parameter, its stages and where a value comes from", flowName, err)
		}
	}
	if len(h.envp.ExecCalls) != 0 {
		t.Error("a workspace was touched for a run that could not say what it runs on")
	}
	if s := stepNamed(h.e.PreflightProject(ctx, testProject, ""), "parameters"); s == nil || s.OK || !strings.Contains(s.Error, `"model" has no value`) {
		t.Errorf("preflight parameters step = %+v", s)
	}

	// The run may bring the value itself.
	id, err := h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T"}, "unbound", testProject, runinput.Input{Params: map[string]string{"model": "fake/model"}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	v := h.view(t, id)
	if v.Params["model"] != "fake/model" || v.Params["review_model"] != "fake/model" {
		t.Errorf("params = %v: review_model follows model through its default", v.Params)
	}
	if _, ok := findPayload[*event.RunCompleted](h.events(t, id)); !ok {
		t.Errorf("run did not complete: %v", eventTypes(h.events(t, id)))
	}

	// Or the configuration sets it, and the start's own value still wins.
	h.confs.params(map[string]string{"model": "fake/model"})
	if s := stepNamed(h.e.PreflightProject(ctx, testProject, ""), "parameters"); s == nil || !s.OK {
		t.Errorf("preflight parameters step once bound = %+v", s)
	}
	id, err = h.e.CreateRunWith(ctx, runinput.Ticket{Title: "T"}, "", testProject, runinput.Input{Params: map[string]string{"review_model": "fake/other"}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	v = h.view(t, id)
	if v.Params["model"] != "fake/model" || v.Params["review_model"] != "fake/other" {
		t.Errorf("params = %v: the bound model, the overridden review model", v.Params)
	}
	// The last two agent calls are this run's build and review.
	calls := h.runner.SnapshotRunCalls()
	if len(calls) >= 2 {
		calls = calls[len(calls)-2:]
	}
	if len(calls) != 2 || calls[0].Spec.Model != "fake/model" || calls[1].Spec.Model != "fake/other" {
		models := make([]string, len(calls))
		for i, c := range calls {
			models[i] = c.Spec.Model
		}
		t.Errorf("stages ran on %v, want [fake/model fake/other]", models)
	}
}

// A ticket status the flow leaves to the workshop waits the same way: the
// run is refused with the parameter and the stage that reads it, and once
// bound the ticket moves to the bound status.
func TestUnboundTicketStatusRefusesTheRunUntilBound(t *testing.T) {
	doc := `name: status
version: 5
parameters: { harness: fake, model: fake/model, done_status: { type: string } }
main:
  - { id: finish, type: action, action: ticket_transition, with: { to: $done_status }, on_success: done }
`
	h := newHarness(t, mustFlow(t, doc))
	h.tickets.remote.Tickets[0].Status = "In Review"
	ctx := context.Background()
	_, err := h.e.CreateRun(ctx, linkedTicket, "", testProject)
	if err == nil || !strings.Contains(err.Error(), "preflight: parameters") || !strings.Contains(err.Error(), `"done_status" has no value (read by finish)`) || !strings.Contains(err.Error(), "Workshop → Configurations") {
		t.Fatalf("err = %v, want the unbound refusal naming the parameter and its stage", err)
	}
	if len(h.tickets.remote.Calls) != 0 {
		t.Errorf("the tracker was called for a refused run: %v", h.tickets.remote.Calls)
	}
	if s := stepNamed(h.e.PreflightProject(ctx, testProject, ""), "parameters"); s == nil || s.OK || !strings.Contains(s.Error, `"done_status" has no value`) {
		t.Errorf("preflight parameters step = %+v", s)
	}

	h.confs.params(map[string]string{"done_status": "Done"})
	id, err := h.e.CreateRun(ctx, linkedTicket, "", testProject)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait(id)
	if _, ok := findPayload[*event.RunCompleted](h.events(t, id)); !ok {
		t.Errorf("run did not complete: %v", eventTypes(h.events(t, id)))
	}
	if got := strings.Join(h.tickets.remote.Calls, "; "); got != "transition DEV-1 Done" {
		t.Errorf("tracker calls = %q", got)
	}
}
