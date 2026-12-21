// The URLs of everything in the app, built in one place. Components never
// hand-write a path.
//
// There is no organisation level (TODO 25): a person signs in and sees their
// own workshops, tickets, runs and pings, so a URL names the thing and
// nothing above it. Links an old /g/<guild>/… bookmark still carries are
// redirected by routes/g/[...rest].

const q = (params: Record<string, string | undefined>) => {
	const s = new URLSearchParams();
	for (const [k, v] of Object.entries(params)) if (v) s.set(k, v);
	const str = s.toString();
	return str ? `?${str}` : '';
};

/** A query string's text, given as params or as text with or without its
 *  `?`, less the keys in `drop`. Commas stay readable: a list filter is
 *  comma-joined, and a literal comma parses back the same. */
const qs = (query: URLSearchParams | string | undefined, drop: string[] = []) => {
	const s = new URLSearchParams(typeof query === 'string' ? query.replace(/^\?/, '') : query);
	for (const k of drop) s.delete(k);
	return s.toString().replace(/%2C/gi, ',');
};

export type WorkshopTab =
	| 'overview'
	| 'runs'
	| 'tickets'
	| 'mrs'
	| 'configurations'
	| 'artifacts'
	| 'automations'
	| 'health'
	| 'members'
	| 'settings';
/** The kinds of integration System lists, each on its own page, in nav order. */
export const INTEGRATION_PORTS = ['repository', 'ticketsource', 'harness'] as const;
export type IntegrationPort = (typeof INTEGRATION_PORTS)[number];
export type SystemSection =
	| 'integrations'
	| 'providers'
	| 'channels'
	| 'account'
	| 'users'
	| 'provisioner'
	| 'observability'
	| 'assistant';

/** `?project=` saying "every workshop" where a saved view names one: the
 *  picker's All chosen over the view's workshop. No workshop id is "*". */
export const EVERY_WORKSHOP = '*';

/** Route builders. */
export const to = {
	desk: () => '/',
	inbox: () => '/inbox',
	notices: () => '/notices',
	ping: (pingId: string) => `/inbox/${pingId}`,
	/** The runs list; `outcome` and `archived` narrow its Finished tab. */
	runs: (opts?: {
		project?: string;
		tab?: 'active' | 'finished';
		outcome?: 'completed' | 'abandoned' | 'failed';
		archived?: 'no' | 'yes';
	}) =>
		`/runs${q({ project: opts?.project, tab: opts?.tab, outcome: opts?.outcome, archived: opts?.archived })}`,
	run: (runId: string) => `/runs/${runId}`,
	/** The tickets page: one workshop's (else every workshop's), on a saved
	 *  view's tab (else All). */
	tickets: (opts?: { project?: string; view?: string }) =>
		`/tickets${q({ project: opts?.project, view: opts?.view })}`,
	newTicket: (opts?: { project?: string }) => `/tickets/new${q({ project: opts?.project })}`,
	/** A ticket by its record's id; the page redirects to it through a
	 *  workshop that has it: an internal ticket's own, a remote record's
	 *  hinted workshop when it is on the record's source. */
	ticket: (ticketId: string, opts?: { workshop?: string }) =>
		`/tickets/${ticketId}${q({ workshop: opts?.workshop })}`,
	/** A ticket through a workshop on its source: its page. */
	workshopTicket: (projectId: string, key: string) =>
		`/w/${projectId}/tickets/${encodeURIComponent(key)}`,
	// Merge requests, the other thing runs start on: across workshops, and
	// one of them — where a run is started on it. A repo other than the
	// primary is a query parameter.
	/** The merge requests page, scoped as `tickets` is; `project` may be
	 *  EVERY_WORKSHOP, All picked over a view's own workshop. */
	mergeRequests: (opts?: { project?: string; view?: string }) =>
		`/merge-requests${q({ project: opts?.project, view: opts?.view })}`,
	mergeRequest: (projectId: string, iid: number, repo?: string) =>
		`/merge-requests/${projectId}/${iid}${q({ repo })}`,
	workshops: () => '/w',
	newWorkshop: () => '/w/new',
	/** A workshop's page on a tab; `view` is a saved view's tab on Tickets
	 *  or Merge requests, never without a tab (another tab drops it). */
	workshop: (projectId: string, tab?: WorkshopTab, opts?: { view?: string }) =>
		`/w/${projectId}${tab && tab !== 'overview' ? q({ tab, view: opts?.view }) : ''}`,
	workshopSettings: (projectId: string) => `/w/${projectId}?tab=settings`,
	/** The artifacts library across workshops; `query` holds its filters
	 *  (`$lib/artifacts-ui/query`). */
	artifacts: (query?: URLSearchParams | string) => {
		const s = qs(query);
		return `/artifacts-library${s ? `?${s}` : ''}`;
	},
	/** One artifact on a page of its own; `query` holds the library filters
	 *  its previous / next walk through. */
	artifact: (snapshotId: string, query?: URLSearchParams | string) => {
		const s = qs(query);
		return `/artifacts-library/${snapshotId}${s ? `?${s}` : ''}`;
	},
	/** One workshop's artifacts tab: its filters, never a `project`. */
	workshopArtifacts: (projectId: string, query?: URLSearchParams | string) => {
		const s = qs(query, ['project', 'tab']);
		return `/w/${projectId}?tab=artifacts${s ? `&${s}` : ''}`;
	},
	/** One artifact through a workshop's tab: its filters, never a `project`.
	 *  `artifacts-library`, as the global page: named when an Apothecary
	 *  workspace kept every directory named `artifacts/` out of git, which a
	 *  run on this repository no longer does (its files live outside the
	 *  checkout); the name stays. */
	workshopArtifact: (projectId: string, snapshotId: string, query?: URLSearchParams | string) => {
		const s = qs(query, ['project', 'tab']);
		return `/w/${projectId}/artifacts-library/${snapshotId}${s ? `?${s}` : ''}`;
	},
	// The flow library: one's own flows and the built-ins, a section of its
	// own in the sidebar. A workshop's flow is read through the workshop: its
	// owner is sent on to the library editor, a member sees it read-only.
	flows: () => '/flows',
	flow: (name: string) => `/flows/${encodeURIComponent(name)}`,
	workshopFlow: (projectId: string, name: string) =>
		`/w/${projectId}/flows/${encodeURIComponent(name)}`,
	system: (section: SystemSection = 'integrations') => `/system/${section}`,
	integrations: (port: IntegrationPort) => `/system/integrations/${port}`,
	/** The instance's caps, on System → Provisioner. */
	limits: () => '/system/provisioner#limits',
	account: () => '/system/account',
	users: () => '/system/users',
	// The skill library (TODO 38): one's skills and skillsets, a section of
	// its own in the sidebar.
	skills: () => '/skills',
	newSkill: () => '/skills/new',
	skill: (skillId: string) => `/skills/${skillId}`,
	newSkillset: () => '/skills/sets/new',
	skillset: (skillsetId: string) => `/skills/sets/${skillsetId}`,
	// Run analytics (TODO 23): the user's dashboards and scorecards.
	analytics: () => '/analytics',
	dashboard: (id: string) => `/analytics/${encodeURIComponent(id)}`,
	scorecards: () => '/analytics/scorecards',
	// The war room: every sandbox in flight, across the person's workshops.
	warRoom: () => '/war-room'
};

// --- workshop identity ------------------------------------------------------

// Token references, not colours: a vial follows the theme like everything else.
// Chart series cycle the same list.
export const HUES = [
	'var(--success)',
	'var(--running)',
	'var(--accent)',
	'var(--accent-2)',
	'var(--brand)',
	'var(--warning)'
];

const hash = (s: string) => {
	let h = 2166136261;
	for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619);
	return h >>> 0;
};

/** A workshop's vial: a stable hue and a decorative fill level. */
export const workshopVial = (projectId: string): { hue: string; fill: number } => {
	const h = hash(projectId);
	return { hue: HUES[h % HUES.length], fill: 30 + ((h >>> 8) % 45) };
};

/** Two letters for an avatar, from a name. */
export const initialsOf = (name: string): string => {
	const parts = name.trim().split(/\s+/).filter(Boolean);
	if (parts.length === 0) return '?';
	if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
	return (parts[0][0] + parts[parts.length - 1][0]).toUpperCase();
};
