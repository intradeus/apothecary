// A project: the repository, the integrations and the workspace policy every
// run of it inherits.

import type { ServiceConfig } from './service';
import type { SandboxSize } from './sandbox';
import type { CacheFolderConfig } from './cacheFolders';

export interface Project {
	id: string;
	name: string;
	repoAccountId: string;
	provisionerId: string;
	/** The available harness integrations (no default — the flow names the
	 *  harness kind). One integration per kind. */
	harnessIds: string[];
	repo: ProjectRepo;
	repos: ExtraRepo[];
	commands: Record<string, string>;
	workspace: WorkspacePolicy;
	/** The ticket-source integration the workshop's tickets come from: a
	 *  remote tracker or the owner's internal one. Several workshops may
	 *  share one. '' on a draft = the owner's internal tracker. */
	ticketSourceId: string;
	/** That source as anyone the workshop is shared with may know it (the
	 *  integration itself is its owner's); undefined when it is gone. */
	ticketSource?: TicketSource;
	/** The account that owns the workshop. */
	ownerId: string;
	/** The owner's handle, set only when the caller is not the owner: the
	 *  workshop is shared with them. */
	ownerHandle?: string;
	/** What the caller may do here: their role and the actions it holds. */
	access: ProjectAccess;
	createdAt: string;
	updatedAt: string;
}

/** A workshop's ticket source: its kind (internal: tickets are written
 *  here), its name, and home, where a remote tracker's issues are browsed
 *  ('' when there is no telling). */
export interface TicketSource {
	kind: string;
	name: string;
	home: string;
}

/** A caller's standing in a workshop: viewer < operator < maintainer, and
 *  the owner above them all. */
export type ProjectRole = 'owner' | 'maintainer' | 'operator' | 'viewer';

/** The role a workshop is shared with: everything but owner. */
export type MemberRole = Exclude<ProjectRole, 'owner'>;

export const MEMBER_ROLES: readonly MemberRole[] = ['viewer', 'operator', 'maintainer'];

/** The actions a workshop role can hold. */
export type ProjectAction =
	| 'project:read'
	| 'project:write'
	| 'project:author'
	| 'project:secrets'
	| 'project:members'
	| 'project:leave'
	| 'project:delete'
	| 'run:read'
	| 'run:operate'
	| 'run:answer'
	| 'run:egress'
	| 'run:shell'
	| 'ticket:read'
	| 'ticket:write';

export interface ProjectAccess {
	role: ProjectRole;
	/** Which of the ProjectActions the caller holds here. */
	actions: string[];
}

/** Whether the caller may do `action` in this workshop. An unknown
 *  workshop (not loaded, or not readable) grants nothing. */
export function projectCan(p: Pick<Project, 'access'> | undefined, action: ProjectAction): boolean {
	return !!p?.access.actions.includes(action);
}

/** An account a workshop is shared with. */
export interface Member {
	userId: string;
	handle: string;
	name: string;
	role: MemberRole;
	createdAt: string;
}

export interface ProjectRepo {
	url: string;
	locator: string;
	defaultBranch: string;
	agentsMdPath: string;
	/** Names a new ticket's base branch from {ticket_type}, {ticket_number}
	 *  and {ticket_title} ($lib/core/branchname); '' is the default. */
	branchFormat: string;
}

/** An additional repository of a multi-repo project: cloned beside the
 *  primary as ~/repos/<name>, branched like it, and published as its own
 *  merge request when a run changes it. Without a locator it is context
 *  only (cloned, never published). */
export interface ExtraRepo {
	name: string;
	url: string;
	locator?: string;
	defaultBranch: string;
}

export interface WorkspacePolicy {
	extraDomains: string[];
	/** 'deny' = allow-all plus deniedDomains; anything else = deny-all plus the
	 *  derived allowlist ∪ extraDomains. */
	egressMode?: string;
	deniedDomains: string[];
	/** Force-deny override that wins in BOTH modes, managed live from the run
	 *  page. */
	blockedDomains: string[];
	/** The 'allow' mode escape hatch for legitimate raw (non-HTTP/TLS) egress
	 *  the default backstop drops. Carried through the form untouched — the UI
	 *  does not edit these, and dropping them on save would silently change the
	 *  firewall. */
	allowedCidrs: string[];
	allowedPorts: number[];
	codeServerExtensions: string[];
	editor?: EditorPrefs;
	/** The workshop's services, in the order the run page lists them. */
	services: ServiceConfig[];
	/** The workshop's managed browser: one container its runs share, a
	 *  Chromium per agent session — what a flow's `builtin: browser` MCP
	 *  server drives. */
	browserEnabled: boolean;
	/** Docker in this workshop's workspaces: the run's own docker daemon
	 *  (testcontainers, compose, `docker run`) without the repo declaring the
	 *  docker-outside-of-docker feature itself — the engine adds it to the
	 *  build. The instance's daemon door decides whether it is allowed. */
	docker: boolean;
	/** What each sandbox may use; absent or a null field takes the instance's
	 *  default. Applies to the next provision or rebuild. */
	size?: SandboxSize;
	/** The sandbox runtime, one an admin approved; '' or absent is the
	 *  provisioner's default. Applies to the next provision or rebuild. */
	runtime?: string;
	/** How the workshop's workspaces are set up: '' or absent the
	 *  repository's devcontainer, 'custom' the workshop's own document.
	 *  Applies to the next provision or rebuild. */
	definition?: string;
	/** The custom definition's YAML document, as written; kept under the
	 *  devcontainer too, so switching back loses nothing. */
	custom?: string;
	/** Minutes a sandbox may sit unused before it is stopped and kept: 0 or
	 *  absent the instance's default, IDLE_NEVER never. */
	idleMinutes?: number;
	/** Variables every process in the workshop's workspaces gets, over the
	 *  repository's own; a value may name ${APO_CPUS} / ${APO_MEMORY_MIB}.
	 *  Plain configuration, not secrets. Reaches the next process started,
	 *  with no rebuild. */
	env?: Record<string, string>;
	/** The workshop's cached folders: restored into each run before its
	 *  setup, saved by a clean run after it. */
	caches?: CacheFolderConfig[];
}

/** code-server defaults, applied as VS Code user settings when the browser
 *  editor opens — no image rebuild, unlike extensions. */
export interface EditorPrefs {
	theme?: string;
	fontSize?: number;
	tabSize?: number;
	formatOnSave?: boolean;
	wordWrap?: boolean;
	/** Disable VS Code Workspace Trust prompts. */
	trustWorkspace?: boolean;
}

/** What creating or replacing a project needs: everything but the identity
 *  and timestamps the engine owns. */
export type ProjectDraft = Omit<
	Project,
	'id' | 'createdAt' | 'updatedAt' | 'ownerId' | 'ownerHandle' | 'access' | 'ticketSource'
>;

/** One branch a run can fork off from; isDefault marks the repo's default so
 *  the picker can pre-select it. */
export interface Branch {
	name: string;
	isDefault: boolean;
}

export interface Repo {
	name: string;
	url: string;
	locator: string;
	defaultBranch: string;
}

/** id is the exact `provider/model` string flows use. */
export interface Model {
	id: string;
	name: string;
}

/** One readiness check on a project. */
export interface PreflightStep {
	id: string;
	ok: boolean;
	error?: string;
	/** The configuration it checked (the configuration step). */
	configuration?: string;
	/** Not run: no configuration resolved for it. */
	skipped?: boolean;
}

export interface Preflight {
	ok: boolean;
	steps: PreflightStep[];
}

/** A throwaway provision that proves the project's workspace really builds. */
export interface EnvCheck {
	id: string;
	projectId: string;
	/** The configuration it checked with (its skillsets, flow); absent when
	 *  none resolved. */
	configuration?: string;
	/** cancelled: stopped by hand, or superseded by a newer check. */
	status: 'running' | 'pass' | 'fail' | 'cancelled';
	keep: boolean;
	/** The verdict is in; the throwaway workspace is still being destroyed. */
	tearingDown: boolean;
	steps: EnvCheckStep[];
	startedAt: string;
	finishedAt?: string;
}

export interface EnvCheckStep {
	id: string;
	status: 'pass' | 'fail' | 'skip';
	detail?: string;
}

/** A workshop secret: its name and when it was last set. The value never
 *  comes back — flows read it as ${secrets.<name>} in an MCP server's env
 *  or headers. */
export interface ProjectSecret {
	name: string;
	updatedAt: string;
}

/** The workshop's browser as it stands. available false = this apothecary
 *  runs no workshop browsers. image is what the container runs, current
 *  what this build would: they differ until the browser is next idle, when
 *  it is recreated. Stopped after a while with no session, started on
 *  demand. */
export interface BrowserStatus {
	enabled: boolean;
	available: boolean;
	container?: string;
	state: 'absent' | 'running' | 'stopped';
	image?: string;
	current?: string;
	sessions: number;
	error?: string;
}

/** The project's devcontainer build cache: what makes its second run fast.
 *  available:false means this provisioner keeps no cache of its own — an
 *  honest "not applicable", not an empty one. */
export interface BuildCache {
	available: boolean;
	bytes: number;
}
