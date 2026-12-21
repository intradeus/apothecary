// Package analyticstest is the analytics.Store contract. Postgres is the only
// implementation — the fact tables are its projections — so the contract
// seeds runs the way production does, by appending their events, and reads
// them back through the analytics.Service (and so through Compile): what it
// proves is that the SQL the compiler writes means what the catalog says,
// and above all that a run outside the caller's visible projects never
// answers their query.
package analyticstest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"apothecary/internal/analytics"
	"apothecary/internal/run/event"
)

// Fixture is a fresh, empty store: the analytics side and the event log
// whose projections it reads. InternalTicket writes an internal ticket of
// owner's that belongs to workshop projectID, making the workshop when it
// is missing.
type Fixture struct {
	Store          analytics.Store
	Events         event.Store
	InternalTicket func(t *testing.T, ticketID, owner, projectID string)
}

// RunContract exercises one implementation. open must return a fresh, empty
// store per call.
func RunContract(t *testing.T, open func(t *testing.T) Fixture) {
	t.Helper()
	t.Run("every grain answers only its visible projects", func(t *testing.T) { runIsolation(t, open(t)) })
	t.Run("a shared workshop counts for every member, nothing outside the list", func(t *testing.T) { runShared(t, open(t)) })
	t.Run("aggregates mean what the catalog says", func(t *testing.T) { runAggregates(t, open(t)) })
	t.Run("drill and values", func(t *testing.T) { runDrill(t, open(t)) })
	t.Run("a remote record counts in every workshop that ran it", func(t *testing.T) { runTicketAcrossWorkshops(t, open(t)) })
	t.Run("an internal ticket counts in its own workshop alone", func(t *testing.T) { runInternalTicketInItsWorkshop(t, open(t)) })
	t.Run("dashboards", func(t *testing.T) { runDashboards(t, open(t)) })
	t.Run("scorecards", func(t *testing.T) { runScorecards(t, open(t)) })
	t.Run("dashboard versions", func(t *testing.T) { runDashboardVersions(t, open(t)) })
	t.Run("scorecard versions", func(t *testing.T) { runScorecardVersions(t, open(t)) })
}

// The seeded people: alice has three runs on one ticket (an abandoned
// attempt, the one that shipped — archived since —, one after it), bob one
// run of his own with values alice's never have. Each sees their own
// workshop: visible is what the caller's authorization hands analytics.
const (
	alice = "u-alice"
	bob   = "u-bob"
	carol = "u-carol"
)

var visible = map[string][]string{alice: {"p-a"}, bob: {"p-b"}, carol: {"p-x", "p-y"}}

type seedRun struct {
	id, user, project, ticket, title, flow, hash string
	skillset                                     event.SkillsetPin
	cost                                         float64
	ping                                         string // type; "" for none
	config                                       string // the configuration's name; "" for a flow named by hand
	answer                                       string
	completed                                    bool
	archived                                     bool
}

var seedRuns = []seedRun{
	{id: "an-a1", user: alice, project: "p-a", ticket: "t-a", title: "Alice one", flow: "fa", hash: "ha1", config: "fast",
		skillset: event.SkillsetPin{ID: "ss-a", Name: "lint", Seq: 1, Hash: "x1"}, cost: 1, ping: "gate", answer: "reject"},
	{id: "an-a2", user: alice, project: "p-a", ticket: "t-a", title: "Alice one", flow: "fa", hash: "ha1", config: "fast",
		skillset: event.SkillsetPin{ID: "ss-a", Name: "lint", Seq: 1, Hash: "x1"}, cost: 2, ping: "gate", answer: "approve", completed: true, archived: true},
	{id: "an-a3", user: alice, project: "p-a", ticket: "t-a", title: "Alice one", flow: "fa", hash: "ha2",
		skillset: event.SkillsetPin{ID: "ss-a", Name: "lint", Seq: 2, Hash: "x2"}, cost: 4, completed: true},
	{id: "an-b1", user: bob, project: "p-b", ticket: "t-b", title: "Bob one", flow: "fb", hash: "hb1", config: "careful",
		skillset: event.SkillsetPin{ID: "ss-b", Name: "secret", Seq: 1, Hash: "y1"}, cost: 100, ping: "blocker", completed: true},
}

func seed(t *testing.T, f Fixture) {
	t.Helper()
	seedOf(t, f, seedRuns)
}

func seedOf(t *testing.T, f Fixture, runs []seedRun) {
	t.Helper()
	ctx := context.Background()
	for _, r := range runs {
		created := &event.RunCreated{UserID: r.user, ProjectID: r.project, TicketID: r.ticket, TicketTitle: r.title,
			TicketChangeType: "feat", FlowName: r.flow, FlowHash: r.hash, Skillsets: []event.SkillsetPin{r.skillset}}
		if r.config != "" {
			created.Configuration = &event.RunConfiguration{ID: "c-" + r.config, Name: r.config}
		}
		evs := []event.Payload{
			created,
			&event.StageStarted{StageID: "build", Attempt: 1, Harness: "fake", Model: "m-" + r.user},
		}
		if r.ping != "" {
			evs = append(evs, &event.PingRaised{PingID: r.id + "-p", Type: r.ping, Question: "ok?", StageID: "build"})
			if r.answer != "" {
				evs = append(evs, &event.PingAnswered{PingID: r.id + "-p", Answer: r.answer})
			}
		}
		evs = append(evs, &event.StageCompleted{StageID: "build", TurnsUsed: 1, Usage: &event.Usage{CostUSD: r.cost}})
		if r.completed {
			evs = append(evs, &event.RunCompleted{})
		} else {
			evs = append(evs, &event.RunAbandoned{StalledAt: "build", Reason: "gave up"})
		}
		if r.archived {
			evs = append(evs, &event.RunArchived{})
		}
		// One append per event, as the engine writes them: each lands in its
		// own transaction with its projection.
		for _, e := range evs {
			if _, err := f.Events.Append(ctx, r.id, e); err != nil {
				t.Fatalf("seed %s %T: %v", r.id, e, err)
			}
		}
	}
}

func service(f Fixture) *analytics.Service { return &analytics.Service{Store: f.Store} }

func query(t *testing.T, s *analytics.Service, user string, q analytics.Query) analytics.Result {
	t.Helper()
	return queryIn(t, s, user, visible[user], q)
}

func queryIn(t *testing.T, s *analytics.Service, user string, projects []string, q analytics.Query) analytics.Result {
	t.Helper()
	res, err := s.Query(context.Background(), user, projects, q)
	if err != nil {
		t.Fatalf("%s %v %+v: %v", user, projects, q, err)
	}
	return res
}

// groupDim is a dimension of each grain whose values differ between alice
// and bob, and the values each may see.
var groupDims = []struct {
	grain        analytics.Grain
	dim          string
	alice, bob   []string
	nAlice, nBob int64
}{
	{analytics.GrainRuns, "flow_hash", []string{"ha1", "ha2"}, []string{"hb1"}, 3, 1},
	// By the configuration's recorded name; a run of a flow named by hand
	// has none.
	{analytics.GrainRuns, "configuration", []string{"", "fast"}, []string{"careful"}, 3, 1},
	{analytics.GrainAttempts, "model", []string{"m-" + alice}, []string{"m-" + bob}, 3, 1},
	{analytics.GrainSkillsets, "skillset_version", []string{"lint v1", "lint v2"}, []string{"secret v1"}, 3, 1},
	{analytics.GrainPings, "type", []string{"gate"}, []string{"blocker"}, 2, 1},
	{analytics.GrainTickets, "project_id", []string{"p-a"}, []string{"p-b"}, 1, 1},
}

func runIsolation(t *testing.T, f Fixture) {
	seed(t, f)
	s := service(f)
	for _, g := range groupDims {
		for _, who := range []struct {
			user string
			want []string
			n    int64
		}{{alice, g.alice, g.nAlice}, {bob, g.bob, g.nBob}, {"u-nobody", nil, 0}} {
			res := query(t, s, who.user, analytics.Query{Grain: g.grain, GroupBy: []string{g.dim}})
			var got []string
			var n int64
			for _, r := range res.Rows {
				got = append(got, r.Dims[0])
				n += r.N
			}
			slices.Sort(got)
			if !slices.Equal(got, who.want) || n != who.n {
				t.Errorf("%s by %s for %s = %v (n %d), want %v (n %d)", g.grain, g.dim, who.user, got, n, who.want, who.n)
			}
			// Ungrouped: one row, the user's count.
			all := query(t, s, who.user, analytics.Query{Grain: g.grain})
			if len(all.Rows) != 1 || all.Rows[0].N != who.n {
				t.Errorf("%s total for %s = %+v, want n %d", g.grain, who.user, all.Rows, who.n)
			}
			// A filter naming the other person's value finds nothing.
			other := g.bob
			if who.user == bob {
				other = g.alice
			}
			res = query(t, s, who.user, analytics.Query{Grain: g.grain,
				Filters: []analytics.Filter{{Field: g.dim, Op: analytics.OpIn, Values: other}}})
			if len(res.Rows) != 1 || res.Rows[0].N != 0 {
				t.Errorf("%s filtered to the other's values for %s = %+v", g.grain, who.user, res.Rows)
			}
		}
	}
}

// Visibility is the project list, not the user: bob, shown alice's
// workshop as well as his own, counts both; shown only alice's, he counts
// hers and not his own run, which lies outside the list.
func runShared(t *testing.T, f Fixture) {
	seed(t, f)
	s := service(f)
	ctx := context.Background()
	for _, g := range groupDims {
		if res := queryIn(t, s, bob, []string{"p-a", "p-b"}, analytics.Query{Grain: g.grain}); res.Rows[0].N != g.nAlice+g.nBob {
			t.Errorf("%s over both workshops = %+v, want n %d", g.grain, res.Rows, g.nAlice+g.nBob)
		}
		res := queryIn(t, s, bob, []string{"p-a"}, analytics.Query{Grain: g.grain, GroupBy: []string{g.dim}})
		var got []string
		for _, r := range res.Rows {
			got = append(got, r.Dims[0])
		}
		slices.Sort(got)
		if !slices.Equal(got, g.alice) {
			t.Errorf("%s by %s over p-a only = %v, want %v", g.grain, g.dim, got, g.alice)
		}
	}
	runs, err := s.Drill(ctx, []string{"p-a"}, analytics.GrainRuns, nil, analytics.TimeRange{})
	if err != nil || len(runs) != 3 || slices.ContainsFunc(runs, func(r analytics.DrillRun) bool { return r.RunID == "an-b1" }) {
		t.Errorf("drill over p-a = %+v, %v", runs, err)
	}
	vals, err := s.Values(ctx, []string{"p-a"}, analytics.GrainRuns, "flow_name", analytics.TimeRange{})
	if err != nil || len(vals) != 1 || vals[0].Value != "fa" {
		t.Errorf("values over p-a = %v, %v", vals, err)
	}
	if res := queryIn(t, s, bob, nil, analytics.Query{Grain: analytics.GrainRuns}); res.Rows[0].N != 0 {
		t.Errorf("no projects = %+v", res.Rows)
	}
}

func value(t *testing.T, res analytics.Result, row, measure int) float64 {
	t.Helper()
	if row >= len(res.Rows) || res.Rows[row].Values[measure] == nil {
		t.Fatalf("no value at row %d measure %d: %+v", row, measure, res.Rows)
	}
	return *res.Rows[row].Values[measure]
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func runAggregates(t *testing.T, f Fixture) {
	seed(t, f)
	s := service(f)
	m := func(field string, agg analytics.Agg) analytics.MeasureRef {
		return analytics.MeasureRef{Field: field, Agg: agg}
	}
	cases := []struct {
		name  string
		q     analytics.Query
		wants []float64
	}{
		{"runs: spend, success, attempts", analytics.Query{Grain: analytics.GrainRuns, Measures: []analytics.MeasureRef{
			m("cost_usd", analytics.AggSum), m("success_rate", ""), m("attempts", analytics.AggMax), m("cost_usd", analytics.AggMedian)}},
			[]float64{7, 2.0 / 3, 1, 2}},
		{"attempts: spend, failure rate", analytics.Query{Grain: analytics.GrainAttempts, Measures: []analytics.MeasureRef{
			m("cost_usd", analytics.AggSum), m("failure_rate", "")}}, []float64{7, 0}},
		{"skillsets: spend", analytics.Query{Grain: analytics.GrainSkillsets, Measures: []analytics.MeasureRef{
			m("cost_usd", analytics.AggSum)}}, []float64{7}},
		{"pings: reject rate", analytics.Query{Grain: analytics.GrainPings, Measures: []analytics.MeasureRef{
			m("reject_rate", "")}}, []float64{0.5}},
		{"tickets: what it took to ship", analytics.Query{Grain: analytics.GrainTickets, Measures: []analytics.MeasureRef{
			m("runs", analytics.AggSum), m("runs_to_ship", analytics.AggSum), m("cost_to_ship", analytics.AggSum),
			m("total_cost_usd", analytics.AggSum), m("ship_rate", "")}}, []float64{3, 2, 3, 7, 1}},
	}
	for _, c := range cases {
		res := query(t, s, alice, c.q)
		for i, want := range c.wants {
			if got := value(t, res, 0, i); !near(got, want) {
				t.Errorf("%s: measure %d = %v, want %v", c.name, i, got, want)
			}
		}
	}
	// Archived is apart from how a run ended: archiving the run that shipped
	// left success_rate above, and each dimension filters on its own, on
	// every grain that has both (a skillsets row is one run's pin, so its
	// counts are the runs').
	for _, grain := range []analytics.Grain{analytics.GrainRuns, analytics.GrainSkillsets} {
		for _, c := range []struct {
			filters []analytics.Filter
			n       int64
		}{
			{[]analytics.Filter{{Field: "archived", Op: analytics.OpEq, Values: []string{"true"}}}, 1},
			{[]analytics.Filter{{Field: "state", Op: analytics.OpEq, Values: []string{"completed"}}}, 2},
			{[]analytics.Filter{{Field: "state", Op: analytics.OpEq, Values: []string{"completed"}},
				{Field: "archived", Op: analytics.OpEq, Values: []string{"true"}}}, 1},
			{[]analytics.Filter{{Field: "state", Op: analytics.OpEq, Values: []string{"completed"}},
				{Field: "archived", Op: analytics.OpEq, Values: []string{"false"}}}, 1},
			{[]analytics.Filter{{Field: "state", Op: analytics.OpEq, Values: []string{"abandoned"}},
				{Field: "archived", Op: analytics.OpEq, Values: []string{"true"}}}, 0},
			{[]analytics.Filter{{Field: "state", Op: analytics.OpEq, Values: []string{"abandoned"}},
				{Field: "archived", Op: analytics.OpEq, Values: []string{"false"}}}, 1},
		} {
			if res := query(t, s, alice, analytics.Query{Grain: grain, Filters: c.filters}); res.Rows[0].N != c.n {
				t.Errorf("%s filtered by %+v = %d, want %d", grain, c.filters, res.Rows[0].N, c.n)
			}
		}
	}
	// The archived skillset pin is the shipped run's: lint v1.
	res := query(t, s, alice, analytics.Query{Grain: analytics.GrainSkillsets, GroupBy: []string{"skillset_version"},
		Filters: []analytics.Filter{{Field: "archived", Op: analytics.OpEq, Values: []string{"true"}}}})
	if len(res.Rows) != 1 || res.Rows[0].Dims[0] != "lint v1" || res.Rows[0].N != 1 {
		t.Errorf("archived skillsets by version = %+v", res.Rows)
	}
	// Grouped and bucketed: per flow version, then per day.
	res = query(t, s, alice, analytics.Query{Grain: analytics.GrainRuns, GroupBy: []string{"flow_hash"},
		Measures: []analytics.MeasureRef{m("cost_usd", analytics.AggSum)}, Order: &analytics.OrderBy{By: "flow_hash"}})
	if len(res.Rows) != 2 || res.Rows[0].Dims[0] != "ha1" || !near(value(t, res, 0, 0), 3) || !near(value(t, res, 1, 0), 4) {
		t.Errorf("by flow_hash = %+v", res.Rows)
	}
	res = query(t, s, alice, analytics.Query{Grain: analytics.GrainRuns, Time: analytics.TimeRange{Bucket: analytics.BucketDay}})
	if len(res.Rows) == 0 || res.Rows[0].Dims[0] == "" {
		t.Errorf("bucketed = %+v", res.Rows)
	}
	// The time range applies to the grain's own time field.
	future := time.Now().Add(time.Hour)
	for _, g := range groupDims {
		res = query(t, s, alice, analytics.Query{Grain: g.grain, Time: analytics.TimeRange{From: &future}})
		if res.Rows[0].N != 0 {
			t.Errorf("%s after now = %+v", g.grain, res.Rows)
		}
		res = query(t, s, alice, analytics.Query{Grain: g.grain, Time: analytics.TimeRange{To: &future}})
		if res.Rows[0].N != g.nAlice {
			t.Errorf("%s before now = %+v", g.grain, res.Rows)
		}
	}
	// No rows is no value, not zero.
	res = query(t, s, "u-nobody", analytics.Query{Grain: analytics.GrainRuns, Measures: []analytics.MeasureRef{m("cost_usd", analytics.AggSum)}})
	if len(res.Rows) != 1 || res.Rows[0].Values[0] != nil {
		t.Errorf("nobody's spend = %+v", res.Rows)
	}
	// Labels: nothing to name for a hash with no version row, and no error.
	labels, err := f.Store.FlowVersionLabels(context.Background(), visible[alice], []string{"ha1"})
	if err != nil || len(labels) != 0 {
		t.Errorf("labels = %v, %v", labels, err)
	}
	names, err := f.Store.ProjectNames(context.Background(), visible[alice], []string{"p-b"})
	if err != nil || len(names) != 0 {
		t.Errorf("names = %v, %v", names, err)
	}
}

// A remote record belongs to no workshop, and every workshop on its source
// may run it (t-c, with no workshop of its own, stands for one): the tickets
// grain counts it once under each workshop's filter, with that workshop's
// runs, and shipping is per workshop.
func runTicketAcrossWorkshops(t *testing.T, f Fixture) {
	pin := event.SkillsetPin{ID: "ss-c", Name: "lint", Seq: 1, Hash: "z1"}
	seedOf(t, f, []seedRun{
		{id: "cn-1", user: carol, project: "p-x", ticket: "t-c", title: "Shared", flow: "fc", hash: "hc1", skillset: pin, cost: 1},
		{id: "cn-2", user: carol, project: "p-y", ticket: "t-c", title: "Shared", flow: "fc", hash: "hc1", skillset: pin, cost: 2, completed: true},
		{id: "cn-3", user: carol, project: "p-x", ticket: "t-c", title: "Shared", flow: "fc", hash: "hc1", skillset: pin, cost: 4, completed: true},
	})
	s := service(f)
	measures := []analytics.MeasureRef{{Field: "runs", Agg: analytics.AggSum}, {Field: "runs_to_ship", Agg: analytics.AggSum},
		{Field: "cost_to_ship", Agg: analytics.AggSum}, {Field: "ship_rate"}}
	for _, c := range []struct {
		project string
		wants   []float64
	}{
		{"p-x", []float64{2, 2, 5, 1}},
		{"p-y", []float64{1, 1, 2, 1}},
	} {
		res := query(t, s, carol, analytics.Query{Grain: analytics.GrainTickets, Measures: measures,
			Filters: []analytics.Filter{{Field: "project_id", Op: analytics.OpEq, Values: []string{c.project}}}})
		if len(res.Rows) != 1 || res.Rows[0].N != 1 {
			t.Fatalf("tickets in %s = %+v, want the shared ticket once", c.project, res.Rows)
		}
		for i, want := range c.wants {
			if got := value(t, res, 0, i); !near(got, want) {
				t.Errorf("tickets in %s: measure %d = %v, want %v", c.project, i, got, want)
			}
		}
	}
	res := query(t, s, carol, analytics.Query{Grain: analytics.GrainTickets, GroupBy: []string{"project_id"},
		Order: &analytics.OrderBy{By: "project_id"}})
	if len(res.Rows) != 2 || res.Rows[0].Dims[0] != "p-x" || res.Rows[0].N != 1 || res.Rows[1].Dims[0] != "p-y" || res.Rows[1].N != 1 {
		t.Errorf("tickets by workshop = %+v", res.Rows)
	}
}

// An internal ticket belongs to its workshop: a run of it in another (one
// from before tickets had workshops) leaves the tickets grain, which counts
// it under its own workshop alone, with its runs there.
func runInternalTicketInItsWorkshop(t *testing.T, f Fixture) {
	f.InternalTicket(t, "t-own", carol, "p-x")
	pin := event.SkillsetPin{ID: "ss-c", Name: "lint", Seq: 1, Hash: "z1"}
	seedOf(t, f, []seedRun{
		{id: "on-1", user: carol, project: "p-y", ticket: "t-own", title: "Own", flow: "fc", hash: "hc1", skillset: pin, cost: 1, completed: true},
		{id: "on-2", user: carol, project: "p-x", ticket: "t-own", title: "Own", flow: "fc", hash: "hc1", skillset: pin, cost: 2},
		{id: "on-3", user: carol, project: "p-x", ticket: "t-own", title: "Own", flow: "fc", hash: "hc1", skillset: pin, cost: 4, completed: true},
	})
	s := service(f)
	res := query(t, s, carol, analytics.Query{Grain: analytics.GrainTickets, GroupBy: []string{"project_id"},
		Measures: []analytics.MeasureRef{{Field: "runs", Agg: analytics.AggSum}, {Field: "cost_to_ship", Agg: analytics.AggSum}}})
	if len(res.Rows) != 1 || res.Rows[0].Dims[0] != "p-x" || res.Rows[0].N != 1 {
		t.Fatalf("tickets by workshop = %+v, want the ticket in p-x alone", res.Rows)
	}
	for i, want := range []float64{2, 6} {
		if got := value(t, res, 0, i); !near(got, want) {
			t.Errorf("measure %d = %v, want %v", i, got, want)
		}
	}
	// The Runs grain is unchanged: a run stays its workshop's.
	runs := query(t, s, carol, analytics.Query{Grain: analytics.GrainRuns, GroupBy: []string{"project_id"},
		Order: &analytics.OrderBy{By: "project_id"}})
	if len(runs.Rows) != 2 || runs.Rows[0].N != 2 || runs.Rows[1].N != 1 {
		t.Errorf("runs by workshop = %+v", runs.Rows)
	}
}

func runDrill(t *testing.T, f Fixture) {
	seed(t, f)
	s := service(f)
	ctx := context.Background()
	ids := func(runs []analytics.DrillRun) []string {
		out := make([]string, len(runs))
		for i, r := range runs {
			out[i] = r.RunID
		}
		return out
	}
	runs, err := s.Drill(ctx, visible[alice], analytics.GrainRuns,
		[]analytics.Filter{{Field: "flow_hash", Op: analytics.OpEq, Values: []string{"ha1"}}}, analytics.TimeRange{})
	if err != nil || fmt.Sprint(ids(runs)) != "[an-a2 an-a1]" {
		t.Fatalf("drill ha1 = %v, %v", ids(runs), err)
	}
	r := runs[0]
	if r.Title != "Alice one" || r.FlowName != "fa" || r.FlowHash != "ha1" || r.State != "completed" || !r.Archived ||
		!near(r.CostUSD, 2) || r.CreatedAt.IsZero() {
		t.Errorf("drill row = %+v", r)
	}
	if runs[1].State != "abandoned" || runs[1].Archived {
		t.Errorf("drill row = %+v", runs[1])
	}
	for _, g := range []struct {
		grain   analytics.Grain
		filters []analytics.Filter
		want    string
	}{
		{analytics.GrainAttempts, nil, "[an-a3 an-a2 an-a1]"},
		{analytics.GrainSkillsets, []analytics.Filter{{Field: "skillset_version", Op: analytics.OpEq, Values: []string{"lint v2"}}}, "[an-a3]"},
		{analytics.GrainPings, []analytics.Filter{{Field: "answer", Op: analytics.OpEq, Values: []string{"reject"}}}, "[an-a1]"},
	} {
		runs, err := s.Drill(ctx, visible[alice], g.grain, g.filters, analytics.TimeRange{})
		if err != nil || fmt.Sprint(ids(runs)) != g.want {
			t.Errorf("drill %s = %v, %v, want %s", g.grain, ids(runs), err, g.want)
		}
	}
	// Bob drilling into alice's values finds nothing.
	runs, err = s.Drill(ctx, visible[bob], analytics.GrainRuns,
		[]analytics.Filter{{Field: "flow_hash", Op: analytics.OpEq, Values: []string{"ha1"}}}, analytics.TimeRange{})
	if err != nil || len(runs) != 0 {
		t.Errorf("bob's drill = %v, %v", ids(runs), err)
	}

	vals, err := s.Values(ctx, visible[alice], analytics.GrainSkillsets, "skillset", analytics.TimeRange{})
	if err != nil || len(vals) != 1 || vals[0].Value != "lint" {
		t.Errorf("alice's skillsets = %v, %v", vals, err)
	}
	vals, err = s.Values(ctx, visible[bob], analytics.GrainRuns, "flow_name", analytics.TimeRange{})
	if err != nil || len(vals) != 1 || vals[0].Value != "fb" {
		t.Errorf("bob's flows = %v, %v", vals, err)
	}
}

// at is a time the store keeps exactly (microseconds, UTC).
func at(m int) time.Time {
	return time.Date(2026, 10, 1, 9, m, 0, 0, time.UTC)
}

// sameDashboard / sameScorecard compare a row as read back: instants by
// value (the driver may hand them back in another zone), the rest by content.
func sameDashboard(a, b analytics.Dashboard) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) || !a.UpdatedAt.Equal(b.UpdatedAt) {
		return false
	}
	a.CreatedAt, a.UpdatedAt, b.CreatedAt, b.UpdatedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	return fmt.Sprintf("%+v", a) == fmt.Sprintf("%+v", b)
}

func sameScorecard(a, b analytics.Scorecard) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) || !a.UpdatedAt.Equal(b.UpdatedAt) {
		return false
	}
	a.CreatedAt, a.UpdatedAt, b.CreatedAt, b.UpdatedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	return fmt.Sprintf("%+v", a) == fmt.Sprintf("%+v", b)
}

func runDashboards(t *testing.T, f Fixture) {
	ctx := context.Background()
	st := f.Store
	if _, err := st.GetDashboard(ctx, "nope"); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("missing = %v", err)
	}
	if err := st.DeleteDashboard(ctx, "nope"); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("delete missing = %v", err)
	}
	d := analytics.Dashboard{ID: "d1", UserID: alice, Name: "Mine", Filters: []string{"flow_name"},
		Panels: []analytics.Panel{{ID: "p1", Title: "Spend", Viz: "bar", Width: 6, Query: analytics.Query{
			Grain: analytics.GrainRuns, GroupBy: []string{"flow_name"},
			Measures: []analytics.MeasureRef{{Field: "cost_usd", Agg: analytics.AggSum}},
			Time:     analytics.TimeRange{Bucket: analytics.BucketWeek}}}},
		CreatedAt: at(0), UpdatedAt: at(0)}
	if err := st.PutDashboard(ctx, d, byAlice); err != nil {
		t.Fatal(err)
	}
	if err := st.PutDashboard(ctx, analytics.Dashboard{ID: "d2", UserID: bob, Name: "His", CreatedAt: at(1), UpdatedAt: at(1)}, byAlice); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetDashboard(ctx, "d1")
	if err != nil || !sameDashboard(got, d) {
		t.Errorf("round trip = %+v, %v\nwant %+v", got, err, d)
	}
	list, err := st.ListDashboards(ctx, alice)
	if err != nil || len(list) != 1 || list[0].ID != "d1" {
		t.Errorf("alice's = %+v, %v", list, err)
	}
	if list, _ := st.ListDashboards(ctx, "u-nobody"); len(list) != 0 {
		t.Errorf("nobody's = %+v", list)
	}
	// A replace keeps the owner and the creation time, whatever it is handed.
	if err := st.PutDashboard(ctx, analytics.Dashboard{ID: "d1", UserID: bob, Name: "Renamed", CreatedAt: at(5), UpdatedAt: at(6)}, byAlice); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetDashboard(ctx, "d1")
	if got.UserID != alice || got.Name != "Renamed" || !got.CreatedAt.Equal(at(0)) || !got.UpdatedAt.Equal(at(6)) || got.Panels == nil || len(got.Panels) != 0 {
		t.Errorf("replaced = %+v", got)
	}
	if list, _ := st.ListDashboards(ctx, bob); len(list) != 1 || list[0].ID != "d2" {
		t.Errorf("bob's = %+v", list)
	}
	// Through the service: built-ins first, then one's own.
	all, err := service(f).ListDashboards(ctx, alice)
	if err != nil || len(all) < 2 || !all[0].Builtin || all[len(all)-1].ID != "d1" {
		t.Errorf("service list = %d, %v", len(all), err)
	}
	if err := st.DeleteDashboard(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetDashboard(ctx, "d1"); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("deleted = %v", err)
	}
}

func runScorecards(t *testing.T, f Fixture) {
	ctx := context.Background()
	st := f.Store
	if _, err := st.GetScorecard(ctx, "nope"); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("missing = %v", err)
	}
	if err := st.DeleteScorecard(ctx, "nope"); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("delete missing = %v", err)
	}
	sc := analytics.Scorecard{ID: "s1", UserID: alice, Name: "Cheap", Terms: []analytics.Term{
		{Measure: analytics.MeasureRef{Field: "cost_usd", Agg: analytics.AggMedian}, Direction: analytics.DirLower, Weight: 0.7},
		{Measure: analytics.MeasureRef{Field: "success_rate"}, Direction: analytics.DirHigher, Weight: 0.3},
	}, CreatedAt: at(0), UpdatedAt: at(0)}
	if err := st.PutScorecard(ctx, sc, byAlice); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetScorecard(ctx, "s1")
	if err != nil || !sameScorecard(got, sc) {
		t.Errorf("round trip = %+v, %v", got, err)
	}
	if list, err := st.ListScorecards(ctx, alice); err != nil || len(list) != 1 {
		t.Errorf("alice's = %+v, %v", list, err)
	}
	if list, _ := st.ListScorecards(ctx, bob); len(list) != 0 {
		t.Errorf("bob's = %+v", list)
	}
	if err := st.PutScorecard(ctx, analytics.Scorecard{ID: "s1", UserID: bob, Name: "Renamed", CreatedAt: at(5), UpdatedAt: at(6)}, byAlice); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetScorecard(ctx, "s1")
	if got.UserID != alice || got.Name != "Renamed" || !got.CreatedAt.Equal(at(0)) || !got.UpdatedAt.Equal(at(6)) || got.Terms == nil {
		t.Errorf("replaced = %+v", got)
	}
	if err := st.DeleteScorecard(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetScorecard(ctx, "s1"); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("deleted = %v", err)
	}
}

var byAlice = analytics.Change{Kind: analytics.AuthorUser, AuthorID: alice}

func seqs[V any](vs []V, seq func(V) int) []int {
	out := make([]int, len(vs))
	for i, v := range vs {
		out[i] = seq(v)
	}
	return out
}

func dashSeq(v analytics.DashboardVersion) int { return v.Seq }
func cardSeq(v analytics.ScorecardVersion) int { return v.Seq }

func runDashboardVersions(t *testing.T, f Fixture) {
	ctx := context.Background()
	st := f.Store
	n := 0
	s := &analytics.Service{Store: st, NewID: func() string { return "d1" }, Clock: func() time.Time { n++; return at(n % 60) }}
	if _, err := st.ListDashboardVersions(ctx, "nope"); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("missing list = %v", err)
	}
	in := analytics.DashboardInput{Name: "Mine", Filters: []string{"flow_name"}, Panels: []analytics.Panel{{ID: "p1", Title: "Spend", Viz: "bar", Width: 6,
		Query: analytics.Query{Grain: analytics.GrainRuns, GroupBy: []string{"flow_name"}, Measures: []analytics.MeasureRef{{Field: "cost_usd", Agg: analytics.AggSum}}}}}}
	if _, err := s.CreateDashboard(ctx, alice, in, byAlice); err != nil {
		t.Fatal(err)
	}
	// The same content again (and once more, round-tripped through the
	// store, as jsonb hands it back) is no version.
	if _, err := s.UpdateDashboard(ctx, "d1", in, byAlice); err != nil {
		t.Fatal(err)
	}
	cur, _ := st.GetDashboard(ctx, "d1")
	if err := st.PutDashboard(ctx, cur, byAlice); err != nil {
		t.Fatal(err)
	}
	if vs, err := st.ListDashboardVersions(ctx, "d1"); err != nil || len(vs) != 1 {
		t.Fatalf("identical saves = %+v, %v", vs, err)
	}
	renamed := in
	renamed.Name = "Renamed"
	assistant := analytics.Change{Kind: analytics.AuthorAssistant, AuthorID: alice}
	if _, err := s.UpdateDashboard(ctx, "d1", renamed, assistant); err != nil {
		t.Fatal(err)
	}
	vs, err := st.ListDashboardVersions(ctx, "d1")
	if err != nil || !slices.Equal(seqs(vs, dashSeq), []int{2, 1}) || vs[0].Name != "Renamed" || vs[0].Kind != analytics.AuthorAssistant || vs[1].Kind != analytics.AuthorUser || vs[1].AuthorID != alice {
		t.Fatalf("two saves = %+v, %v", vs, err)
	}
	v1, err := st.GetDashboardVersion(ctx, "d1", 1)
	if err != nil || v1.Name != "Mine" || len(v1.Panels) != 1 || v1.Panels[0].Title != "Spend" || !slices.Equal(v1.Filters, in.Filters) {
		t.Errorf("version 1 = %+v, %v", v1, err)
	}
	if _, err := st.GetDashboardVersion(ctx, "d1", 9); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("missing seq = %v", err)
	}
	// A restore is a new version equal to the old content.
	if _, err := s.RestoreDashboardVersion(ctx, "d1", 1, byAlice); err != nil {
		t.Fatal(err)
	}
	v3, err := st.GetDashboardVersion(ctx, "d1", 3)
	if err != nil || v3.Name != "Mine" || v3.RestoredFrom != 1 || len(v3.Panels) != 1 {
		t.Errorf("restored = %+v, %v", v3, err)
	}
	if got, _ := st.GetDashboard(ctx, "d1"); got.Name != "Mine" {
		t.Errorf("after restore = %+v", got)
	}
	// 101 more changes keep the newest 100; seqs are never reused.
	for i := range 101 {
		next := in
		next.Name = fmt.Sprintf("n%d", i)
		if _, err := s.UpdateDashboard(ctx, "d1", next, byAlice); err != nil {
			t.Fatal(err)
		}
	}
	vs, err = st.ListDashboardVersions(ctx, "d1")
	if err != nil || len(vs) != 100 || vs[0].Seq != 104 || vs[99].Seq != 5 {
		t.Fatalf("pruned = %d versions (%v), %v", len(vs), seqs(vs, dashSeq), err)
	}
	if _, err := st.GetDashboardVersion(ctx, "d1", 1); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("pruned oldest = %v", err)
	}
	if err := st.DeleteDashboard(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetDashboardVersion(ctx, "d1", 104); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("deleted dashboard's version = %v", err)
	}
	if _, err := st.ListDashboardVersions(ctx, "d1"); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("deleted dashboard's list = %v", err)
	}
}

func runScorecardVersions(t *testing.T, f Fixture) {
	ctx := context.Background()
	st := f.Store
	s := &analytics.Service{Store: st, NewID: func() string { return "s1" }, Clock: func() time.Time { return at(1) }}
	if _, err := st.ListScorecardVersions(ctx, "nope"); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("missing list = %v", err)
	}
	in := analytics.ScorecardInput{Name: "Cheap", Terms: []analytics.Term{
		{Measure: analytics.MeasureRef{Field: "cost_usd", Agg: analytics.AggMedian}, Direction: analytics.DirLower, Weight: 1}}}
	if _, err := s.CreateScorecard(ctx, alice, in, byAlice); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateScorecard(ctx, "s1", in, byAlice); err != nil {
		t.Fatal(err)
	}
	cur, _ := st.GetScorecard(ctx, "s1")
	if err := st.PutScorecard(ctx, cur, byAlice); err != nil {
		t.Fatal(err)
	}
	if vs, err := st.ListScorecardVersions(ctx, "s1"); err != nil || len(vs) != 1 {
		t.Fatalf("identical saves = %+v, %v", vs, err)
	}
	heavier := analytics.ScorecardInput{Name: "Cheap", Terms: []analytics.Term{
		{Measure: analytics.MeasureRef{Field: "cost_usd", Agg: analytics.AggMedian}, Direction: analytics.DirLower, Weight: 2}}}
	if _, err := s.UpdateScorecard(ctx, "s1", heavier, byAlice); err != nil {
		t.Fatal(err)
	}
	vs, err := st.ListScorecardVersions(ctx, "s1")
	if err != nil || !slices.Equal(seqs(vs, cardSeq), []int{2, 1}) || vs[0].Terms[0].Weight != 2 || vs[1].Terms[0].Weight != 1 {
		t.Fatalf("two saves = %+v, %v", vs, err)
	}
	if _, err := st.GetScorecardVersion(ctx, "s1", 9); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("missing seq = %v", err)
	}
	if _, err := s.RestoreScorecardVersion(ctx, "s1", 1, byAlice); err != nil {
		t.Fatal(err)
	}
	v3, err := st.GetScorecardVersion(ctx, "s1", 3)
	if err != nil || v3.Terms[0].Weight != 1 || v3.RestoredFrom != 1 {
		t.Errorf("restored = %+v, %v", v3, err)
	}
	for i := range 101 {
		next := in
		next.Name = fmt.Sprintf("n%d", i)
		if _, err := s.UpdateScorecard(ctx, "s1", next, byAlice); err != nil {
			t.Fatal(err)
		}
	}
	vs, err = st.ListScorecardVersions(ctx, "s1")
	if err != nil || len(vs) != 100 || vs[0].Seq != 104 || vs[99].Seq != 5 {
		t.Fatalf("pruned = %d versions (%v), %v", len(vs), seqs(vs, cardSeq), err)
	}
	if err := st.DeleteScorecard(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetScorecardVersion(ctx, "s1", 104); !errors.Is(err, analytics.ErrNotFound) {
		t.Errorf("deleted scorecard's version = %v", err)
	}
}
