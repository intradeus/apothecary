-- The artifacts library (GET /api/snapshots): an output snapshot records its
-- port's type ('file', 'verdict', 'review_threads'...), as its
-- snapshot_captured event already did, so the list can filter on it in SQL.
-- Only an output has a port; logs and ping files carry none. Rows captured
-- before this column stay NULL ("unknown") until a rebuild re-folds the
-- events that carried the type.

ALTER TABLE snapshots
    ADD COLUMN type text,
    ADD CONSTRAINT snapshots_type_output CHECK (type IS NULL OR kind = 'output');

-- The list reads one caller's visible runs, newest first, per kind; the type
-- filter and the name sort get theirs.
CREATE INDEX snapshots_list_idx ON snapshots (run_id, kind, created_at DESC, id);
CREATE INDEX snapshots_type_idx ON snapshots (type) WHERE type IS NOT NULL;
CREATE INDEX snapshots_filename_idx ON snapshots (run_id, lower(filename) COLLATE "C", id);
