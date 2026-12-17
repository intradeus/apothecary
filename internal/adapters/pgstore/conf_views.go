package pgstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"apothecary/internal/project/confstore"
)

const viewCols = `id, user_id, kind, name, position, filters, created_at, updated_at`

func scanSavedView(row pgx.Row) (confstore.View, error) {
	var v confstore.View
	var filters []byte
	if err := row.Scan(&v.ID, &v.UserID, &v.Kind, &v.Name, &v.Position, &filters, &v.CreatedAt, &v.UpdatedAt); err != nil {
		return v, err
	}
	return v, json.Unmarshal(filters, &v.Filters)
}

func viewWriteErr(name string, err error) error {
	if isUnique(err) {
		return fmt.Errorf("view %q: %w", name, confstore.ErrConflict)
	}
	return err
}

func (s *Store) ListViews(ctx context.Context, userID, kind string) ([]confstore.View, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+viewCols+` FROM views
		WHERE user_id=$1 AND ($2 = '' OR kind=$2) ORDER BY kind, position`, userID, kind)
	return collect(rows, err, scanSavedView)
}

func (s *Store) GetView(ctx context.Context, userID, id string) (confstore.View, error) {
	v, err := scanSavedView(s.pool.QueryRow(ctx, `SELECT `+viewCols+` FROM views WHERE id=$1 AND user_id=$2`, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return v, fmt.Errorf("view %s: %w", id, confstore.ErrNotFound)
	}
	return v, err
}

// lockViews serializes, until tx ends, the writes that number one person's
// views of a kind: a create's append and a reorder. An advisory lock, not
// row locks: it holds with no view yet, where there is no row to lock.
func lockViews(ctx context.Context, tx pgx.Tx, userID, kind string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "views "+userID+" "+kind)
	return err
}

// CreateView appends the view after the person's others of its kind, under
// lockViews so two creates never take the same position.
func (s *Store) CreateView(ctx context.Context, v confstore.View) (confstore.View, error) {
	filters, err := json.Marshal(v.Filters)
	if err != nil {
		return v, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return v, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockViews(ctx, tx, v.UserID, v.Kind); err != nil {
		return v, err
	}
	out, err := scanSavedView(tx.QueryRow(ctx, `
		INSERT INTO views (id, user_id, kind, name, position, filters, created_at, updated_at)
		VALUES ($1, $2, $3, $4,
			(SELECT COALESCE(max(position) + 1, 0) FROM views WHERE user_id=$2 AND kind=$3),
			$5, $6, $7)
		RETURNING `+viewCols, v.ID, v.UserID, v.Kind, v.Name, filters, v.CreatedAt, v.UpdatedAt))
	if err != nil {
		return out, viewWriteErr(v.Name, err)
	}
	return out, tx.Commit(ctx)
}

func (s *Store) UpdateView(ctx context.Context, v confstore.View) error {
	filters, err := json.Marshal(v.Filters)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE views SET name=$3, filters=$4, updated_at=$5
		WHERE id=$1 AND user_id=$2`, v.ID, v.UserID, v.Name, filters, v.UpdatedAt)
	if err != nil {
		return viewWriteErr(v.Name, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("view %s: %w", v.ID, confstore.ErrNotFound)
	}
	return nil
}

// ReorderViews renumbers in one transaction under lockViews, so a
// concurrent create cannot append between the check and the writes, and
// with the person's rows of kind locked against a concurrent delete.
func (s *Store) ReorderViews(ctx context.Context, userID, kind string, ids []string, at time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockViews(ctx, tx, userID, kind); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM views WHERE user_id=$1 AND kind=$2 FOR UPDATE`, userID, kind)
	have, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var id string
		return id, row.Scan(&id)
	})
	if err != nil {
		return err
	}
	want := slices.Clone(ids)
	slices.Sort(want)
	slices.Sort(have)
	if !slices.Equal(want, have) {
		return fmt.Errorf("view order: want each of the %d %s views once: %w", len(have), kind, confstore.ErrInvalid)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE views v SET position = o.n - 1, updated_at = $4
		  FROM unnest($3::text[]) WITH ORDINALITY AS o(id, n)
		 WHERE v.id = o.id AND v.user_id=$1 AND v.kind=$2 AND v.position <> o.n - 1`,
		userID, kind, ids, at); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) DeleteView(ctx context.Context, userID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM views WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("view %s: %w", id, confstore.ErrNotFound)
	}
	return nil
}
