package pgstore

import (
	"context"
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
