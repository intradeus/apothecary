package confstore

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"
)

// storedView is v as the views row holds it: filters through jsonb.
func storedView(v View) View {
	v.Filters, _ = viaJSON(v.Filters) // plain data: can't fail
	v.CreatedAt, v.UpdatedAt = pgTime(v.CreatedAt), pgTime(v.UpdatedAt)
	return v
}

// viewsOf is userID's views of kind ("" = both), by kind then position.
func (m *Mem) viewsOf(userID, kind string) []View {
	var out []View
	for _, v := range m.views {
		if v.UserID == userID && (kind == "" || v.Kind == kind) {
			out = append(out, storedView(v))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Position < out[j].Position
	})
	return out
}

func (m *Mem) ListViews(_ context.Context, userID, kind string) ([]View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.viewsOf(userID, kind), nil
}

func (m *Mem) GetView(_ context.Context, userID, id string) (View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.views[id]
	if !ok || v.UserID != userID {
		return View{}, notFound("view", id)
	}
	return storedView(v), nil
}

func (m *Mem) nameTaken(v View) bool {
	for _, x := range m.views {
		if x.ID != v.ID && x.UserID == v.UserID && x.Kind == v.Kind && x.Name == v.Name {
			return true
		}
	}
	return false
}

func (m *Mem) CreateView(_ context.Context, v View) (View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.views[v.ID]; ok || m.nameTaken(v) {
		return View{}, fmt.Errorf("view %q: %w", v.Name, ErrConflict)
	}
	v.Position = 0
	for _, x := range m.views {
		if x.UserID == v.UserID && x.Kind == v.Kind && x.Position >= v.Position {
			v.Position = x.Position + 1
		}
	}
	v = storedView(v)
	m.views[v.ID] = v
	return storedView(v), nil
}

func (m *Mem) UpdateView(_ context.Context, v View) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.views[v.ID]
	if !ok || cur.UserID != v.UserID {
		return notFound("view", v.ID)
	}
	v.Kind = cur.Kind
	if m.nameTaken(v) {
		return fmt.Errorf("view %q: %w", v.Name, ErrConflict)
	}
	cur.Name, cur.Filters, cur.UpdatedAt = v.Name, v.Filters, v.UpdatedAt
	m.views[v.ID] = storedView(cur)
	return nil
}

func (m *Mem) ReorderViews(_ context.Context, userID, kind string, ids []string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	have := m.viewsOf(userID, kind)
	got := slices.Clone(ids)
	slices.Sort(got)
	if len(slices.Compact(got)) != len(ids) || len(ids) != len(have) {
		return invalidf("view order: want each of the %d %s views once", len(have), kind)
	}
	for _, v := range have {
		if !slices.Contains(ids, v.ID) {
			return invalidf("view order: want each of the %d %s views once", len(have), kind)
		}
	}
	for i, id := range ids {
		v := m.views[id]
		if v.Position != i {
			v.Position, v.UpdatedAt = i, pgTime(at)
			m.views[id] = v
		}
	}
	return nil
}

func (m *Mem) DeleteView(_ context.Context, userID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.views[id]
	if !ok || v.UserID != userID {
		return notFound("view", id)
	}
	delete(m.views, id)
	return nil
}
