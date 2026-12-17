-- Saved views: a person's named filters over the tickets or the merge
-- requests page, ordered per kind by position. A view is its owner's alone,
-- like a flow, and goes with them. filters is never queried in SQL: the
-- tracker or the repository host applies it.

CREATE TABLE views (
    id         text PRIMARY KEY,
    user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind IN ('tickets', 'merge_requests')),
    name       text NOT NULL,
    filters    jsonb NOT NULL,
    position   integer NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    UNIQUE (user_id, kind, name)
);

CREATE INDEX views_user_kind_position_idx ON views (user_id, kind, position);
