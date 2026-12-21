-- Each internal ticket belongs to its workshop
-- (docs/notes/2026-12-21-each-internal-ticket-belongs-to-its-workshop.md):
-- the one it was made in lists, opens, edits and runs it, and no other
-- does, even one with the same owner and internal tracker. A remote record
-- still belongs to no workshop (0006): every workshop on its source sees
-- it. Deleting a workshop deletes its internal tickets; their comments,
-- links, versions and attachment rows go with them.

ALTER TABLE tickets ADD COLUMN project_id text REFERENCES projects(id) ON DELETE CASCADE;

-- An internal ticket's workshop is the first one that ran it, of those
-- still there and its owner's.
UPDATE tickets t SET project_id = f.project_id
  FROM (SELECT DISTINCT ON (r.ticket_id) r.ticket_id, r.project_id
          FROM runs r
          JOIN projects p ON p.id = r.project_id
          JOIN tickets k ON k.id = r.ticket_id AND k.user_id = p.user_id
         WHERE k.source_kind = 'internal'
         ORDER BY r.ticket_id, r.created_at, r.run_id) f
 WHERE f.ticket_id = t.id;

-- One never run there is its owner's oldest workshop's. An owner with no
-- workshop leaves it with none: no workshop shows it, and a run's link to
-- it opens what was last seen of it.
UPDATE tickets t
   SET project_id = (SELECT p.id FROM projects p WHERE p.user_id = t.user_id
                      ORDER BY p.created_at, p.id LIMIT 1)
 WHERE t.source_kind = 'internal' AND t.project_id IS NULL;

ALTER TABLE tickets
    ADD CONSTRAINT tickets_project_internal CHECK (source_kind = 'internal' OR project_id IS NULL);

-- A workshop's list, newest first.
CREATE INDEX tickets_project_created_idx ON tickets (project_id, created_at DESC, id DESC)
    WHERE project_id IS NOT NULL;

-- A cron automation runs a pinned ticket, which must be one its workshop
-- shows: an internal ticket that went to another workshop is disabled, and
-- says why, until someone pins another. A pin its workshop refused already
-- (another owner's ticket, another source's: 0006) keeps the reason it has.
UPDATE automations a
   SET enabled = false,
       last_error = format('Disabled: this automation runs ticket %s, which belongs to %s. Pin a ticket of this workshop, then enable it again.',
                           t.id, COALESCE('workshop ' || o.name, 'no workshop'))
  FROM projects p, tickets t
  LEFT JOIN projects o ON o.id = t.project_id
 WHERE p.id = a.project_id AND a.kind = 'cron' AND t.id = a.ticket_id
   AND t.source_kind = 'internal' AND t.source_id = p.ticket_source_id AND t.user_id = p.user_id
   AND t.project_id IS DISTINCT FROM a.project_id;
