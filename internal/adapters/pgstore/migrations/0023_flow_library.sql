-- Flows belong to a person, a library like skills
-- (docs/notes/2026-12-03-flows-belong-to-a-person.md): a workshop runs its
-- owner's flows and the built-ins. Saved flows are dropped, not carried over
-- (a configuration that named one shows "flow not found" unless a built-in
-- has the name); their versions stay, re-keyed by the workshop's owner, for
-- the runs pinned to them.

DELETE FROM flows;
ALTER TABLE flows DROP CONSTRAINT flows_project_fkey;
ALTER TABLE flows DROP CONSTRAINT flows_pkey;
ALTER TABLE flows DROP COLUMN project_id;
-- No foreign key to users: the dev seed's workshop has the owner ''.
ALTER TABLE flows ADD COLUMN user_id text NOT NULL DEFAULT '';
ALTER TABLE flows ADD PRIMARY KEY (user_id, name);

-- The old key goes before the rows are rewritten: two workshops of one owner
-- may hold one hash, which is one document of that owner.
ALTER TABLE flow_versions DROP CONSTRAINT flow_versions_pkey;
ALTER TABLE flow_versions DROP CONSTRAINT flow_versions_project_fkey;
DROP INDEX flow_versions_project_name_idx;
ALTER TABLE flow_versions ADD COLUMN user_id text NOT NULL DEFAULT '';
UPDATE flow_versions v SET user_id = p.user_id FROM projects p WHERE p.id = v.project_id;
DELETE FROM flow_versions a
 USING flow_versions b
 WHERE a.user_id = b.user_id AND a.hash = b.hash
   AND (a.created_at, a.project_id) > (b.created_at, b.project_id);
ALTER TABLE flow_versions DROP COLUMN project_id;
ALTER TABLE flow_versions ADD PRIMARY KEY (user_id, hash);
CREATE INDEX flow_versions_user_name_idx ON flow_versions (user_id, name);

-- Flows split from project:author into a personal kind. A token limited to
-- some workshops gains nothing: flow:write there would change what every
-- workshop of its owner runs.
UPDATE api_tokens
   SET actions = actions || ARRAY['flow:read', 'flow:write']
 WHERE actions @> ARRAY['project:author']
   AND (project_ids IS NULL OR cardinality(project_ids) = 0)
   AND NOT actions @> ARRAY['flow:write'];
