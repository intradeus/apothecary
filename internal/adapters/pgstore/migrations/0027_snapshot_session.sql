-- A stage attempt's whole agent session history is a snapshot of its own
-- kind, 'session' (JSON Lines). Like a log it carries no role name, no path,
-- no ping and no type; only an output and a ping file carry a path.
--
-- 0001 left these CHECKs unnamed; Postgres named them snapshots_kind_check
-- (the kind list) and snapshots_check2 (the third table CHECK, on the path).
-- The ping and name CHECKs (snapshots_check, snapshots_check1) and
-- snapshots_type_output (0021) already hold for a session as they stand.

ALTER TABLE snapshots
    DROP CONSTRAINT snapshots_kind_check,
    DROP CONSTRAINT snapshots_check2,
    ADD CONSTRAINT snapshots_kind_known
        CHECK (kind IN ('output', 'log', 'ping_file', 'session')),
    ADD CONSTRAINT snapshots_path_output_or_ping
        CHECK ((kind IN ('output', 'ping_file')) = (path IS NOT NULL));
