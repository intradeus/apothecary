// A workshop's custom workspace definition: the YAML document it sets its
// workspace up with, in place of the repository's devcontainer. The engine
// reads it (internal/workspace/customdef) and is the authority; the schema
// here completes and lints as a person types, and the example is where a
// new document starts.

/** How a workshop's workspaces are set up: '' the repository's devcontainer. */
export type WorkspaceDefinition = '' | 'custom';

/** The definitions a workshop picks between, the default first. */
export const WORKSPACE_DEFINITIONS: WorkspaceDefinition[] = ['', 'custom'];

/** Where a new custom document starts: both scripts, commented. */
export const CUSTOM_EXAMPLE = `version: 1

# As root, each time the run's sandbox starts (a new run, a wake, a rebuild).
# System packages: what this installs goes with the sandbox when it stops.
on_sandbox_start:
  as_root: |
    apt-get update
    apt-get install -y --no-install-recommends postgresql-client

# As the workspace's user (dev), in the checkout, when the run's workspace
# is made. Toolchains and dependencies: the home and the checkout are kept.
on_workspace_create:
  as_user: |
    npm ci
`;

/** The document's JSON Schema, for the editor's completion and lint. */
export const CUSTOM_SCHEMA: Record<string, unknown> = {
	$schema: 'http://json-schema.org/draft-07/schema#',
	type: 'object',
	additionalProperties: false,
	required: ['version'],
	properties: {
		version: { const: 1, description: 'The document version: 1.' },
		on_sandbox_start: {
			type: ['object', 'null'],
			additionalProperties: false,
			description:
				"Runs each time the run's sandbox starts: a new run, a wake, a rebuild. Root runs only here.",
			properties: {
				as_root: {
					type: ['string', 'null'],
					description:
						'A bash script, run as root before anything of the agent. System packages: what it installs outside the home and the checkout goes with the sandbox.'
				}
			}
		},
		on_workspace_create: {
			type: ['object', 'null'],
			additionalProperties: false,
			description: "Runs when the run's workspace is made: a new run, a rebuild.",
			properties: {
				as_user: {
					type: ['string', 'null'],
					description:
						"A bash script, run as the workspace's user in the checkout. Toolchains and dependencies: the home and the checkout are kept across a stop."
				}
			}
		}
	}
};
