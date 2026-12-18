package pgstore

import (
	"context"
	"errors"
	"testing"

	"apothecary/internal/project/confstore"
	"apothecary/internal/project/confstore/conftest"
)

func TestConfContract(t *testing.T) {
	conftest.RunDBContract(t, func(t *testing.T) confstore.DB {
		s := openConf(t)
		// The contract's configurations list skillsets s1, s2 and s3: a
		// configuration's skillset key needs the rows.
		if _, err := s.pool.Exec(context.Background(), `INSERT INTO skillsets (id, user_id, name, created_at, updated_at)
			SELECT id, 'u1', id, now(), now() FROM unnest(ARRAY['s1','s2','s3']) id`); err != nil {
			t.Fatal(err)
		}
		return s
	})
}

// A person's views go with them; another person's stay.
func TestViewsGoWithTheirUser(t *testing.T) {
	s := openConf(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `INSERT INTO users (id, handle, email, name, created_at, updated_at)
		VALUES ('u1', 'u1', 'u1@x', 'U1', now(), now()), ('u2', 'u2', 'u2@x', 'U2', now(), now())`); err != nil {
		t.Fatal(err)
	}
	for _, v := range []confstore.View{
		{ID: "a", UserID: "u1", Kind: confstore.ViewKindTickets, Name: "A"},
		{ID: "b", UserID: "u2", Kind: confstore.ViewKindTickets, Name: "B"},
	} {
		if _, err := s.CreateView(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM users WHERE id='u1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetView(ctx, "u1", "a"); !errors.Is(err, confstore.ErrNotFound) {
		t.Errorf("u1's view after u1 went: %v", err)
	}
	if _, err := s.GetView(ctx, "u2", "b"); err != nil {
		t.Errorf("u2's view: %v", err)
	}
}
