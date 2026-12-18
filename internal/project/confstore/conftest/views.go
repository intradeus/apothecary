package conftest

import (
	"fmt"
	"sync"
	"testing"

	"apothecary/internal/ports/repoport"
	"apothecary/internal/ports/trackerport"
	"apothecary/internal/project/confstore"
)

// viewStore is a store with people u1 and u2, whose views the contract
// saves (a view's owner is a user where the store keeps users).
func viewStore(t *testing.T, open opener) store {
	t.Helper()
	s := store{open(t), t}
	withUsers(t, s, "u1", "u2")
	return s
}

func view(id, user, kind, name string, n int) confstore.View {
	return confstore.View{ID: id, UserID: user, Kind: kind, Name: name, CreatedAt: at(n), UpdatedAt: at(n)}
}

func viewIDs(t *testing.T, s store, user, kind string) []string {
	t.Helper()
	list, err := s.ListViews(ctx, user, kind)
	ok(t, err)
	return ids(list, func(v confstore.View) string { return v.ID })
}

func (s store) create(v confstore.View) confstore.View {
	s.t.Helper()
	out, err := s.CreateView(ctx, v)
	ok(s.t, err)
	return out
}

func views(t *testing.T, open opener) {
	tk, mr := confstore.ViewKindTickets, confstore.ViewKindMergeRequests

	t.Run("each is appended last of its kind; lists by kind then position", func(t *testing.T) {
		s := viewStore(t, open)
		same(t, "first position", s.create(view("a", "u1", tk, "A", 0)).Position, 0)
		s.create(view("m", "u1", mr, "M", 1))
		same(t, "second position", s.create(view("b", "u1", tk, "B", 2)).Position, 1)
		s.create(view("x", "u2", tk, "X", 3))
		same(t, "tickets", viewIDs(t, s, "u1", tk), []string{"a", "b"})
		same(t, "both", viewIDs(t, s, "u1", ""), []string{"m", "a", "b"})
		same(t, "u2", viewIDs(t, s, "u2", ""), []string{"x"})
	})

	t.Run("concurrent creates take distinct positions, in a stable order", func(t *testing.T) {
		s := viewStore(t, open)
		const n = 16
		out := make([]confstore.View, n)
		errs := make([]error, n)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				out[i], errs[i] = s.CreateView(ctx, view(fmt.Sprintf("v%02d", i), "u1", tk, fmt.Sprintf("V%02d", i), i))
			}()
		}
		close(start)
		wg.Wait()
		byPosition := make([]string, n)
		for i, v := range out {
			ok(t, errs[i])
			if v.Position < 0 || v.Position >= n || byPosition[v.Position] != "" {
				t.Fatalf("%s took position %d, held by %q", v.ID, v.Position, byPosition[min(max(v.Position, 0), n-1)])
			}
			byPosition[v.Position] = v.ID
		}
		same(t, "listed by the positions taken", viewIDs(t, s, "u1", tk), byPosition)
		same(t, "the same on a reload", viewIDs(t, s, "u1", tk), byPosition)
	})

	t.Run("roundtrip keeps every field", func(t *testing.T) {
		s := viewStore(t, open)
		v := view("a", "u1", tk, "Mine", 1)
		v.Filters = confstore.ViewFilters{Workshop: "p1", Text: "crash", Done: trackerport.DoneOpen,
			Tickets: trackerport.TicketFilter{Assignee: repoport.UserMatch{Me: true}, Project: "ABC",
				Statuses: []string{"To do"}, Types: []string{"Bug"}, Labels: []string{"ui", "p1"}}}
		v.UpdatedAt = at(2)
		got := s.create(v)
		same(t, "created", got, v)
		read, err := s.GetView(ctx, "u1", "a")
		ok(t, err)
		same(t, "read", read, v)
		m := view("m", "u1", mr, "Review", 3)
		m.Filters = confstore.ViewFilters{Repo: "repo", MRs: repoport.MRQuery{State: repoport.MRListMerged,
			Reviewer: repoport.UserMatch{Name: "kim"}, Draft: repoport.TriNo, Approved: repoport.TriYes,
			Target: "main", Labels: []string{"x"}}}
		s.create(m)
		read, err = s.GetView(ctx, "u1", "m")
		ok(t, err)
		same(t, "mr view", read, m)
	})

	t.Run("a name is unique per person and kind", func(t *testing.T) {
		s := viewStore(t, open)
		s.create(view("a", "u1", tk, "Mine", 0))
		_, err := s.CreateView(ctx, view("b", "u1", tk, "Mine", 1))
		is(t, "same name", err, confstore.ErrConflict)
		s.create(view("c", "u1", mr, "Mine", 2))
		s.create(view("d", "u2", tk, "Mine", 3))
		s.create(view("e", "u1", tk, "Other", 4))
		e, err := s.GetView(ctx, "u1", "e")
		ok(t, err)
		e.Name = "Mine"
		is(t, "rename onto another", s.UpdateView(ctx, e), confstore.ErrConflict)
	})

	t.Run("an update sets name, filters and updated_at, nothing else", func(t *testing.T) {
		s := viewStore(t, open)
		s.create(view("a", "u1", tk, "A", 0))
		s.create(view("b", "u1", tk, "B", 1))
		v, err := s.GetView(ctx, "u1", "b")
		ok(t, err)
		want := v
		v.Name, v.Filters, v.UpdatedAt = "Bee", confstore.ViewFilters{Text: "x"}, at(5)
		v.Position, v.CreatedAt, v.Kind = 9, at(9), mr
		ok(t, s.UpdateView(ctx, v))
		want.Name, want.Filters, want.UpdatedAt = "Bee", confstore.ViewFilters{Text: "x"}, at(5)
		got, err := s.GetView(ctx, "u1", "b")
		ok(t, err)
		same(t, "updated", got, want)
	})

	t.Run("reorder takes exactly the person's views of the kind", func(t *testing.T) {
		s := viewStore(t, open)
		for i, id := range []string{"a", "b", "c"} {
			s.create(view(id, "u1", tk, id, i))
		}
		s.create(view("m", "u1", mr, "m", 3))
		s.create(view("x", "u2", tk, "x", 4))
		ok(t, s.ReorderViews(ctx, "u1", tk, []string{"c", "a", "b"}, at(6)))
		same(t, "reordered", viewIDs(t, s, "u1", tk), []string{"c", "a", "b"})
		list, err := s.ListViews(ctx, "u1", tk)
		ok(t, err)
		same(t, "positions", []int{list[0].Position, list[1].Position, list[2].Position}, []int{0, 1, 2})
		for what, ids := range map[string][]string{
			"missing one":  {"c", "a"},
			"repeated":     {"c", "a", "a"},
			"another kind": {"c", "a", "b", "m"},
			"another's":    {"c", "a", "x"},
			"unknown":      {"c", "a", "zz"},
		} {
			is(t, what, s.ReorderViews(ctx, "u1", tk, ids, at(7)), confstore.ErrInvalid)
		}
		same(t, "unchanged", viewIDs(t, s, "u1", tk), []string{"c", "a", "b"})
		s.create(view("d", "u1", tk, "d", 8))
		same(t, "appended after the new order", viewIDs(t, s, "u1", tk), []string{"c", "a", "b", "d"})
	})

	t.Run("another person's view is not found", func(t *testing.T) {
		s := viewStore(t, open)
		s.create(view("a", "u1", tk, "A", 0))
		_, err := s.GetView(ctx, "u2", "a")
		is(t, "get", err, confstore.ErrNotFound)
		v := view("a", "u2", tk, "Taken", 1)
		is(t, "update", s.UpdateView(ctx, v), confstore.ErrNotFound)
		is(t, "delete", s.DeleteView(ctx, "u2", "a"), confstore.ErrNotFound)
		got, err := s.GetView(ctx, "u1", "a")
		ok(t, err)
		same(t, "untouched", got.Name, "A")
		_, err = s.GetView(ctx, "u1", "nope")
		is(t, "missing", err, confstore.ErrNotFound)
	})

	t.Run("delete removes the one view", func(t *testing.T) {
		s := viewStore(t, open)
		s.create(view("a", "u1", tk, "A", 0))
		s.create(view("b", "u1", tk, "B", 1))
		ok(t, s.DeleteView(ctx, "u1", "a"))
		same(t, "left", viewIDs(t, s, "u1", tk), []string{"b"})
		is(t, "again", s.DeleteView(ctx, "u1", "a"), confstore.ErrNotFound)
	})
}
