-- Flow configurations replace flow bindings and the workshop's default flow
-- (docs/notes/2026-12-03-configurations-replace-flow-bindings.md). A
-- configuration is a workshop's named choice of a flow, values for its
-- parameters and the workshop owner's skillsets; a workshop says which one a
-- start gets per kind of work item and type. Nothing is carried over: the
-- bindings, the default flows and the flows automations named are dropped,
-- and every automation is switched off until it names a configuration.

CREATE TABLE flow_configurations (
    id          text PRIMARY KEY,
    project_id  text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    flow_name   text NOT NULL,
    params      jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at  timestamptz NOT NULL,
    updated_at  timestamptz NOT NULL
);
CREATE UNIQUE INDEX flow_configurations_project_name_idx ON flow_configurations (project_id, name);

-- A configuration's skillsets, ordered: always their latest version. The
-- skillset's key is NO ACTION, so a skillset a configuration lists cannot be
-- deleted.
CREATE TABLE flow_configuration_skillsets (
    configuration_id text NOT NULL REFERENCES flow_configurations(id) ON DELETE CASCADE,
    skillset_id      text NOT NULL REFERENCES skillsets(id),
    position         integer NOT NULL,
    PRIMARY KEY (configuration_id, skillset_id)
);
CREATE INDEX flow_configuration_skillsets_skillset_idx ON flow_configuration_skillsets (skillset_id);

-- What a start that names no configuration gets: per kind of work item
-- (ticket, merge_request, nothing) and type of that kind ('' = every item of
-- the kind with no default of its own).
CREATE TABLE configuration_defaults (
    project_id       text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    kind             text NOT NULL,
    type             text NOT NULL DEFAULT '',
    configuration_id text NOT NULL REFERENCES flow_configurations(id) ON DELETE CASCADE,
    PRIMARY KEY (project_id, kind, type)
);
CREATE INDEX configuration_defaults_configuration_idx ON configuration_defaults (configuration_id);

-- An automation names a configuration and nothing else. NO ACTION, not
-- RESTRICT: both tables cascade from projects, and a workshop's deletion must
-- not depend on the order of the cascade. One with none is off.
UPDATE automations SET enabled = false;
ALTER TABLE automations ADD COLUMN configuration_id text REFERENCES flow_configurations(id);
CREATE INDEX automations_configuration_idx ON automations (configuration_id);
ALTER TABLE automations ADD CONSTRAINT automations_enabled_configured
    CHECK (NOT enabled OR configuration_id IS NOT NULL);
ALTER TABLE automations DROP COLUMN flow;
ALTER TABLE automations DROP COLUMN params;

ALTER TABLE projects DROP COLUMN default_flow;
DROP TABLE flow_bindings;

-- The configuration a run started with, by its name then: the analytics
-- dimension.
ALTER TABLE run_facts ADD COLUMN configuration text NOT NULL DEFAULT '';
