// The engine, as this UI sees it.
//
// THE BOUNDARY. Components import from here and from $lib/domain, never from
// ./generated — that directory is machine-written from api/openapi.yaml and its
// types are the engine's, not ours. Everything below takes domain types in and
// hands domain types back; the generated SDK and the wire shapes stop at this
// file and its mappers.
//
// `task api` regenerates the client after an engine change. What breaks then
// is a mapper, which is the point: the compiler shows you every place the
// change actually lands instead of letting a renamed field reach a component
// as undefined.

import * as gen from './generated/sdk.gen';
import type * as Wire from './generated/types.gen';
import { ApiError, unwrap, unwrapOptional, unwrapVoid } from './client';
import * as map from './mappers';
import type {
	AssistantFrame,
	AssistantKind,
	AssistantMessage,
	AssistantRepo,
	AssistantSession,
	AssistantSkillsetRef,
	AssistantStatus,
	AskFrame,
	AskMessage,
	AskSession,
	AskState,
	AuthStatus,
	CliLogin,
	Limits,
	SandboxRunUsage,
	RuntimeOffer,
	Me,
	Notice,
	Permission,
	Passkey,
	SshKey,
	Token,
	TokenCall,
	TokenGrant,
	User,
	UserRole
} from '$lib/domain';
import type {
	Credential,
	CredentialImport,
	CustomProvider,
	CustomProviderTest,
	ProviderInfo,
	SignInPending
} from '$lib/domain';
import type { Swarm } from '$lib/domain';
import type { MRFilterParams, Unapplied, View, ViewFilters, ViewKind } from '$lib/domain/view';
import type {
	AnalyticsFilter,
	AnalyticsQuery,
	AnalyticsResult,
	AnalyticsValue,
	Catalog,
	Dashboard,
	DashboardDraft,
	DashboardVersion,
	DashboardVersionSummary,
	DrillRun,
	Grain,
	MeasureRef,
	Panel,
	Scorecard,
	ScorecardDraft,
	TimeRange
} from '$lib/domain';
import type {
	Skill,
	SkillDetail,
	SkillDraft,
	SkillImportResult,
	Skillset,
	SkillsetDraft,
	SkillsetRef,
	SkillsetRefresh,
	SkillsetVersion
} from '$lib/domain';
import type {
	MergeRequestRow,
	ActionSpec,
	Attachment,
	Automation,
	AutomationDraft,
	HarnessSpec,
	Branch,
	BrowserStatus,
	BuildCache,
	FolderCaches,
	ChannelEntry,
	EgressAuditRow,
	EgressDenial,
	EgressPolicy,
	LogRange,
	EnvCheck,
	ExposedPort,
	FileDiff,
	Flow,
	FlowLayout,
	FlowSaved,
	FlowValidation,
	FlowVersion,
	Configuration,
	ConfigurationDefault,
	ConfigurationInput,
	ConfigurationProblem,
	DefaultKind,
	ProjectHarness,
	ProjectSkillset,
	Integration,
	IntegrationDraft,
	KindDescriptor,
	LiveDelta,
	MergeRequestLive,
	Model,
	Ping,
	PingAnswerInput,
	PingPayload,
	CurationView,
	Member,
	MemberRole,
	Preflight,
	Project,
	ProjectDraft,
	ProjectSecret,
	Repo,
	ResourceSample,
	Run,
	RunCheckout,
	RunDetail,
	RunEvent,
	RunFiles,
	RunInput,
	RunPhase,
	RunPorts,
	RunSsh,
	RunServices,
	ServiceConfig,
	ServiceStatus,
	Settings,
	SignalSpec,
	SnapshotPage,
	SnapshotQuery,
	TicketAttachments,
	TicketComment,
	TicketVersion,
	TicketVersionSummary,
	TicketDetail,
	TicketDraft,
	TicketPage,
	TicketQuery,
	TicketRecord,
	TrackerStatus,
	TrackerStatusList,
	TrackerType,
	UploadLimits,
	WorkspaceChanges,
	WorkspaceEntry,
	WorkspaceFile
} from '$lib/domain';
import type { FileLoc, PathStat, ResolvedPath, TerminalSession } from '$lib/domain';

/** Go marshals a nil slice as null, so a list endpoint can legitimately answer
 *  `null` rather than `[]`. Every list goes through here: absent and empty are
 *  the same thing to this app, and no component should have to know that Go
 *  thinks otherwise. */
const many = <W, D>(rows: W[] | null | undefined, to: (row: W) => D): D[] => (rows ?? []).map(to);

// --- request builders --------------------------------------------------------
//
// Domain → wire, at the only place each shape is ever built.

// What every start says about its configuration, the four paths alike. The
// skillsets key travels exactly when the caller passed a list: absent means
// the configuration's (or, on a rerun, the original's), [] means none — so
// an untouched picker must not turn into an empty list.
const startChoice = (o?: { configuration?: string; skillsets?: SkillsetRef[] }) => ({
	...(o?.configuration ? { configuration: o.configuration } : {}),
	...(o?.skillsets !== undefined
		? { skillsets: o.skillsets.map((s) => ({ id: s.id, ...(s.seq ? { seq: s.seq } : {}) })) }
		: {})
});

const runInputBody = (o?: RunInput) => ({
	...startChoice(o),
	...(o?.flow ? { flow: o.flow } : {}),
	...(o?.goal ? { goal: o.goal } : {}),
	...(o?.sourceBranch ? { source_branch: o.sourceBranch } : {}),
	...(o?.attachmentIds?.length ? { attachment_ids: o.attachmentIds } : {}),
	...(o?.params && Object.keys(o.params).length ? { params: o.params } : {}),
	...(o?.mr ? { mr: { iid: o.mr.iid, ...(o.mr.repo ? { repo: o.mr.repo } : {}) } } : {})
});

// A skill's whole folder, bytes base64'd; the engine normalises modes.
const skillBody = (d: SkillDraft): Wire.SkillRequest => ({
	name: d.name,
	files: d.files.map((f) => ({
		path: f.path,
		content_b64: map.base64FromBytes(f.bytes),
		...(f.mode ? { mode: f.mode } : {})
	}))
});

const skillsetBody = (d: SkillsetDraft): Wire.SkillsetRequest => ({
	name: d.name,
	...(d.description ? { description: d.description } : {}),
	skill_ids: d.skillIds
});

const pathRefBody = (l: FileLoc): Wire.WorkspacePathRef =>
	'abs' in l ? { abs: l.abs } : { repo: l.repo, path: l.path };

// Every field always travels: an internal ticket's edit replaces it, so an
// absent key and an empty one would mean the same thing anyway — saying so
// is honest. A remote issue takes only base_branch.
const ticketBody = (t: TicketDraft): Wire.TicketRequest => ({
	title: t.title,
	goal: t.goal,
	base_branch: t.baseBranch ?? '',
	change_type: t.changeType ?? '',
	attachment_ids: t.attachmentIds ?? [],
	...(t.statusId ? { status_id: t.statusId } : {}),
	...(t.typeId ? { type_id: t.typeId } : {}),
	...(t.labels?.length ? { labels: t.labels } : {}),
	...(t.assisted ? { assisted: true } : {})
});

/** `refresh=1` reads the tracker now rather than the cached copy. */
const refreshQuery = (refresh?: boolean) => (refresh ? { refresh: '1' as const } : undefined);

/** A list filter as its query param: an empty list is still said, as the
 *  param with one empty value (none, over what a view saved), since the
 *  query serializer leaves an empty array off the wire. */
const listQuery = (vs: string[]) => (vs.length ? vs : ['']);

// Empty optionals stay off the wire: the engine reads an absent probe as
// "up once started", and the name check is the engine's.
const serviceBody = (s: ServiceConfig): Wire.ServiceConfig => {
	const h = s.health;
	const health: Wire.ServiceHealth = {
		...(h?.http ? { http: h.http } : {}),
		...(h?.tcp ? { tcp: h.tcp } : {}),
		...(h?.command ? { command: h.command } : {}),
		...(h?.timeout ? { timeout: h.timeout } : {}),
		...(h?.interval ? { interval: h.interval } : {})
	};
	return {
		name: s.name,
		start: s.start,
		...(s.description ? { description: s.description } : {}),
		...(s.stop ? { stop: s.stop } : {}),
		...(Object.keys(health).length ? { health } : {}),
		...(s.ports.length
			? {
					ports: s.ports.map((p) => ({
						port: p.port,
						...(p.label ? { label: p.label } : {}),
						...(p.path ? { path: p.path } : {}),
						...(p.protocol === 'tcp' ? { protocol: 'tcp' } : {})
					}))
				}
			: {})
	};
};

const projectBody = (p: ProjectDraft): Wire.ProjectRequest => ({
	name: p.name,
	repo_account_id: p.repoAccountId,
	provisioner_id: p.provisionerId,
	harness_ids: p.harnessIds,
	repo: {
		url: p.repo.url,
		locator: p.repo.locator,
		default_branch: p.repo.defaultBranch,
		agents_md_path: p.repo.agentsMdPath,
		branch_format: p.repo.branchFormat
	},
	repos: (p.repos ?? []).map((r) => ({
		name: r.name,
		url: r.url,
		locator: r.locator ?? '',
		default_branch: r.defaultBranch
	})),
	commands: p.commands,
	workspace: {
		extra_domains: p.workspace.extraDomains,
		denied_domains: p.workspace.deniedDomains,
		blocked_domains: p.workspace.blockedDomains,
		// Not editable here, but a project save replaces the whole object:
		// dropping them would quietly rewrite the firewall.
		egress_allowed_cidrs: p.workspace.allowedCidrs,
		egress_allowed_ports: p.workspace.allowedPorts,
		code_server_extensions: p.workspace.codeServerExtensions,
		services: p.workspace.services.map(serviceBody),
		browser: { enabled: p.workspace.browserEnabled },
		docker: p.workspace.docker,
		size: map.fromSandboxSize(p.workspace.size),
		runtime: p.workspace.runtime || undefined,
		definition: p.workspace.definition || undefined,
		custom: p.workspace.custom || undefined,
		idle_minutes: p.workspace.idleMinutes || undefined,
		env: p.workspace.env,
		caches: (p.workspace.caches ?? []).map((c) => ({
			name: c.name,
			path: c.path,
			max_size: c.maxSize || undefined
		})),
		...(p.workspace.egressMode ? { egress_mode: p.workspace.egressMode } : {}),
		editor: {
			theme: p.workspace.editor?.theme,
			font_size: p.workspace.editor?.fontSize,
			tab_size: p.workspace.editor?.tabSize,
			format_on_save: p.workspace.editor?.formatOnSave,
			word_wrap: p.workspace.editor?.wordWrap,
			trust_workspace: p.workspace.editor?.trustWorkspace
		}
	},
	ticket_source_id: p.ticketSourceId
});

// --- runs --------------------------------------------------------------------

/** How long a stream the engine refused waits before asking again. */
const STREAM_RETRY_MS = 3000;

export const runs = {
	list: async (filter?: { project?: string; ticket?: string }): Promise<Run[]> =>
		many(
			await unwrap(gen.listRuns({ query: { project: filter?.project, ticket: filter?.ticket } })),
			map.toRun
		),

	get: async (id: string): Promise<RunDetail> =>
		map.toRunDetail(await unwrap(gen.getRun({ path: { id } }))),

	/** Every phase of the run's flow: what opens it, its runs, its live run,
	 *  the signals holding for it. */
	phases: async (id: string): Promise<RunPhase[]> =>
		many(await unwrap(gen.getRunPhases({ path: { id } })), map.toRunPhase),

	/** Start a phase now, by hand, on one checkout's merge request ('' = the
	 *  run's single open one, else none); only while the run is idle. */
	startPhase: (id: string, phase: string, subject = '') =>
		unwrapVoid(gen.startPhase({ path: { id, phase }, body: subject ? { subject } : {} })),

	/** Each merge request as its repository host reports it now (polled by the run page). */
	mrStatus: async (id: string): Promise<MergeRequestLive[]> =>
		many(await unwrap(gen.getRunMrStatus({ path: { id } })), map.toMergeRequestLive),

	/** Stop the run for good. archive archives it too once it is abandoned,
	 *  destroying its workspace; without it the workspace stays (retry works). */
	abort: (id: string, { archive = false }: { archive?: boolean } = {}) =>
		unwrapVoid(gen.abortRun({ path: { id }, body: { archive } })),
	/** Park the run: the workspace stays up and nothing moves until play. */
	pause: (id: string) => unwrapVoid(gen.pauseRun({ path: { id } })),
	/** Continue mid-stage, like crash recovery; retry budgets are untouched. */
	play: (id: string) => unwrapVoid(gen.playRun({ path: { id } })),
	archive: (id: string) => unwrapVoid(gen.archiveRun({ path: { id } })),
	/** Retry: re-enter the failed stage in the same workspace. */
	retry: (id: string) => unwrapVoid(gen.retryRun({ path: { id } })),
	/** Rerun: the ticket again as a NEW run in a fresh workspace. */
	rerun: async (id: string, opts?: RunInput): Promise<string> =>
		(await unwrap(gen.rerunRun({ path: { id }, body: runInputBody(opts) }))).run_id,
	/** Recreate the container in place (keeps the checkout and the commits).
	 *  Blocks until done; the run page shows progress through the workspace
	 *  log tail and the rebuilding badge.
	 *
	 *  noCache rebuilds the image from scratch. The build cache is keyed by what
	 *  the build reads, so a changed Dockerfile already rebuilds itself — this is
	 *  for what a cache key cannot see, like a floating base tag that moved. */
	rebuild: (id: string, noCache = false) =>
		unwrapVoid(gen.rebuildWorkspace({ path: { id }, body: { no_cache: noCache } })),
	/** Start a workspace stopped when idle, on its kept checkout and containers. */
	wake: (id: string) => unwrapVoid(gen.wakeRunWorkspace({ path: { id } })),

	/** Lazily start code-server in the workspace and get its browser URL.
	 *  Blocks while code-server boots on first open. */
	openEditor: async (id: string): Promise<string> =>
		(await unwrap(gen.openEditor({ path: { id } }))).url,

	files: async (id: string): Promise<RunFiles> =>
		map.toRunFiles(await unwrap(gen.getRunFiles({ path: { id } }))),

	resources: async (id: string): Promise<ResourceSample[]> =>
		many((await unwrap(gen.getRunResources({ path: { id } }))).samples, map.toResourceSample),

	ports: async (id: string): Promise<RunPorts> =>
		map.toRunPorts(await unwrap(gen.getRunPorts({ path: { id } }))),

	/** How to reach the run's workspace over SSH (TODO 46): the command, the
	 *  VS Code link and the door's fingerprint — or why nothing lets one in yet.
	 *  Starts the sidecar when it is down, so the first call can take a moment. */
	ssh: async (id: string): Promise<RunSsh> =>
		map.toRunSsh(await unwrap(gen.getRunSsh({ path: { id } }))),

	/** Publish a workspace port and get its URL. Idempotent per port. */
	exposePort: async (id: string, port: number): Promise<ExposedPort> => {
		const r = await unwrap(gen.exposeRunPort({ path: { id }, body: { port } }));
		return { port: r.port, url: r.url };
	},

	/** The workshop's services and how each stands in the run's workspace,
	 *  read live on each call (poll while on screen). */
	services: async (id: string): Promise<RunServices> =>
		map.toRunServices(await unwrap(gen.getRunServices({ path: { id } }))),

	/** Start a service by hand: it stays up until a person stops it or the
	 *  workspace goes. Resolves once the workspace runs it (state starting);
	 *  whether it comes up shows on the list. */
	startService: async (id: string, name: string): Promise<ServiceStatus> =>
		map.toServiceStatus(await unwrap(gen.startRunService({ path: { id, name } }))),

	restartService: async (id: string, name: string): Promise<ServiceStatus> =>
		map.toServiceStatus(await unwrap(gen.restartRunService({ path: { id, name } }))),

	/** Stop a service, whoever started it. */
	stopService: async (id: string, name: string): Promise<ServiceStatus> =>
		map.toServiceStatus(await unwrap(gen.stopRunService({ path: { id, name } }))),

	/** The last `tail` lines of a service's output (at most 5000). */
	serviceLog: (id: string, name: string, tail = 200): Promise<string> =>
		unwrap(gen.getRunServiceLogs({ path: { id, name }, query: { tail } })) as Promise<string>,

	/** A stage's captured log (latest attempt). */
	stageLog: (id: string, stage: string, n = 65536): Promise<string> =>
		unwrap(gen.getStageLog({ path: { id, stage }, query: { n } })) as Promise<string>,

	/** A range of the workspace's live exec output: the last `n` bytes, or
	 *  up to `n` from byte `from`. An optional provisioner capability, so
	 *  null means "not available here", not "failed". */
	workspaceLog: async (
		id: string,
		range: { from?: number; n?: number } = {}
	): Promise<LogRange | null> => {
		const w = await unwrapOptional(gen.getWorkspaceLog({ path: { id }, query: range }));
		return w ? map.toLogRange(w) : null;
	},

	/** SSE stream of a run's events: replays from afterSeq, then follows live.
	 *  Returns the unsubscribe. EventSource is the browser's, not the SDK's —
	 *  OpenAPI describes the endpoint but cannot hand us a stream.
	 *
	 *  onDelta receives the agent's live progress (text being written, tool
	 *  calls in flight). Deltas are not in the log: they carry no id, so a
	 *  reconnect never resumes from one, and the persisted event that follows
	 *  supersedes each.
	 *
	 *  The browser retries a dropped connection by itself, but an error status
	 *  (a proxy's 502 while the engine restarts) ends the stream for good, so
	 *  that one is re-opened here, from the last event seen. */
	events(
		id: string,
		afterSeq: number,
		onEvent: (e: RunEvent) => void,
		onDelta?: (d: LiveDelta) => void
	): () => void {
		let after = afterSeq;
		let es: EventSource;
		let retry: ReturnType<typeof setTimeout> | undefined;
		const open = () => {
			const source = new EventSource(`/api/runs/${id}/events?after_seq=${after}`);
			es = source;
			source.onmessage = (m) => {
				const ev = map.toRunEvent(JSON.parse(m.data) as Wire.Event);
				after = ev.seq;
				onEvent(ev);
			};
			if (onDelta) {
				source.addEventListener('delta', (m) => {
					const d = map.toLiveDelta(JSON.parse((m as MessageEvent).data));
					if (d) onDelta(d);
				});
			}
			source.onerror = () => {
				if (source.readyState === EventSource.CLOSED) retry = setTimeout(open, STREAM_RETRY_MS);
			};
		};
		open();
		return () => {
			clearTimeout(retry);
			es.close();
		};
	},

	/** Send a message to the agent you took over. Delivered into its live
	 *  session when the current turn ends. Rejects (409) without a take-over. */
	sendMessage: async (id: string, text: string, attachmentIds?: string[]): Promise<string> =>
		(
			await unwrap(
				gen.sendRunMessage({
					path: { id },
					body: { text, ...(attachmentIds?.length ? { attachment_ids: attachmentIds } : {}) }
				})
			)
		).message_id,

	/** Take over the running agent's session: its turns no longer end the
	 *  stage, they wait for your next message — until you release. force
	 *  stops the agent's turn in flight so it waits on you at once; without
	 *  it the turn finishes first. Rejects (409) when no agent is running, or
	 *  someone already holds it. */
	takeOver: (id: string, force: boolean) =>
		unwrapVoid(gen.takeOverRun({ path: { id }, body: { force } })),
	/** Hand the task back: the hold closes on the record and the agent gets
	 *  the handback prompt (after its turn in flight, if one). */
	release: (id: string) => unwrapVoid(gen.releaseRun({ path: { id } }))
};

// --- the assistant (the global drawer, and the fill modal on a page) ------------

/** A session, its messages, and whether it is answering now. */
type AssistantSessionView = {
	session: AssistantSession;
	messages: AssistantMessage[];
	busy: boolean;
};
const toSessionView = (w: Wire.AssistantSessionView): AssistantSessionView => ({
	session: map.toAssistantSession(w.session),
	messages: many(w.messages, map.toAssistantMessage),
	busy: w.busy
});

export const assistant = {
	/** Whether it can run (and why not), on what, the pod, and a workshop's
	 *  repositories as their last fetch left them. */
	status: async (workshop?: string): Promise<AssistantStatus> =>
		map.toAssistantStatus(
			await unwrap(gen.getAssistant({ query: workshop ? { workshop } : undefined }))
		),
	/** Pick the harness integration (one's own), the model to start with and
	 *  the skillsets (one's own) to install: for conversations opened from
	 *  now on. */
	setChoice: (choice: {
		integration: string;
		model?: string;
		skillsets?: AssistantSkillsetRef[];
	}) =>
		unwrapVoid(
			gen.setAssistantChoice({
				body: {
					integration: choice.integration,
					model: choice.model ?? '',
					skillsets: choice.skillsets?.length ? choice.skillsets : undefined
				}
			})
		),
	/** The session about a subject (one's latest, or a new one when fresh),
	 *  its messages, and whether it is answering now. */
	open: async (
		kind: AssistantKind,
		subject: string,
		workshop?: string,
		opts: { fresh?: boolean } = {}
	): Promise<AssistantSessionView> =>
		toSessionView(
			await unwrap(
				gen.openAssistantSession({
					body: {
						kind,
						subject,
						workshop_id: workshop || undefined,
						fresh: opts.fresh || undefined
					}
				})
			)
		),
	/** One's session by its id, as open answers it: the one held, never
	 *  another about the same subject. */
	session: async (id: string): Promise<AssistantSessionView> =>
		toSessionView(await unwrap(gen.getAssistantSession({ path: { id } }))),
	/** Start one's pod ahead of a question being typed: answers at once.
	 *  With the workshop on screen, its repositories are fetched too. */
	warm: (workshop?: string) =>
		unwrapVoid(
			workshop ? gen.warmAssistant({ body: { workshop_id: workshop } }) : gen.warmAssistant()
		),
	messages: async (id: string, after = 0): Promise<AssistantMessage[]> =>
		many(
			await unwrap(gen.listAssistantMessages({ path: { id }, query: { after } })),
			map.toAssistantMessage
		),
	/** Ask; the answer arrives on the stream. context is the page as it
	 *  stands, unsaved edits included. */
	send: async (id: string, text: string, context?: unknown): Promise<AssistantMessage> =>
		map.toAssistantMessage(
			await unwrap(gen.sendAssistantMessage({ path: { id }, body: { text, context } }))
		),
	cancel: (id: string) => unwrapVoid(gen.cancelAssistantTurn({ path: { id } })),
	/** Run the acts an answer asked for, as the caller, in order until one
	 *  fails; answers the message with what came of each. */
	confirm: async (id: string, seq: number): Promise<AssistantMessage> =>
		map.toAssistantMessage(
			await unwrap(gen.confirmAssistantRequest({ path: { id, seq: String(seq) } }))
		),
	/** A dashboard fill's panels (the engine's shape, as get_dashboard
	 *  shows them) as the editor holds them, each with an id; null when the
	 *  fill is not a list of panels. */
	panelsOf: (fill: unknown): Panel[] | null => {
		const list = (fill as { panels?: unknown } | null)?.panels;
		if (!Array.isArray(list)) return null;
		try {
			return list.map((w, i) => {
				const p = map.toPanel(w as Wire.Panel);
				return { ...p, id: p.id || `filled-${Date.now().toString(36)}-${i}` };
			});
		} catch {
			return null;
		}
	},
	/** Decline the acts an answer asked for: none runs. */
	decline: async (id: string, seq: number): Promise<AssistantMessage> =>
		map.toAssistantMessage(
			await unwrap(gen.declineAssistantRequest({ path: { id, seq: String(seq) } }))
		),
	setModel: async (id: string, model: string): Promise<AssistantSession> =>
		map.toAssistantSession(await unwrap(gen.setAssistantModel({ path: { id }, body: { model } }))),
	refresh: async (workshop: string): Promise<AssistantRepo[]> =>
		many(
			await unwrap(gen.refreshAssistantRepos({ body: { workshop_id: workshop } })),
			map.toAssistantRepo
		),
	/** Follow one's assistant from now: every session's messages (an
	 *  answer once it is in), state, fills, fetches. A reconnect resumes
	 *  from the last frame seen; a gap frame says some were lost (reload).
	 *  onReady fires each time it connects, once the engine follows it:
	 *  every frame from then on reaches onFrame, so a record read after it
	 *  misses none. */
	stream(onFrame: (f: AssistantFrame) => void, onReady?: () => void): () => void {
		// -1: not connected yet, so from now (nothing kept is replayed).
		let after = -1;
		let es: EventSource;
		let retry: ReturnType<typeof setTimeout> | undefined;
		const open = () => {
			const source = new EventSource(
				after < 0 ? '/api/assistant/stream' : `/api/assistant/stream?after=${after}`
			);
			es = source;
			const on = (name: string, fn: (w: Record<string, unknown>, seq: number) => void) =>
				source.addEventListener(name, (m) => {
					const w = JSON.parse((m as MessageEvent).data) as Record<string, unknown>;
					const seq = typeof w.seq === 'number' ? w.seq : 0;
					if (seq) after = Math.max(after, seq);
					fn(w, seq);
				});
			const str = (v: unknown) => (typeof v === 'string' ? v : '');
			on('message', (w, seq) => {
				if (!w.message) return;
				onFrame({
					kind: 'message',
					seq,
					sessionId: str(w.session),
					message: map.toAssistantMessage(w.message as Wire.AssistantMessage)
				});
			});
			on('state', (w, seq) =>
				onFrame({ kind: 'state', seq, sessionId: str(w.session), busy: !!w.busy })
			);
			on('status', (w, seq) =>
				onFrame({ kind: 'status', seq, sessionId: str(w.session), text: str(w.text) })
			);
			on('fill', (w, seq) =>
				onFrame({
					kind: 'fill',
					seq,
					sessionId: str(w.session),
					page: map.toAssistantKind(str(w.page)),
					subject: str(w.subject),
					fill: w.fill
				})
			);
			on('repos', (w, seq) =>
				onFrame({
					kind: 'repos',
					seq,
					workshop: str(w.workshop),
					text: str(w.text) || undefined,
					repos: Array.isArray(w.repos)
						? (w.repos as Wire.AssistantRepo[]).map(map.toAssistantRepo)
						: undefined,
					error: str(w.error) || undefined
				})
			);
			// Where the stream starts. A position past it is from before the
			// engine restarted: start again from it.
			on('head', (w) => {
				const head = typeof w.seq === 'number' ? w.seq : 0;
				if (after < 0 || after > head) after = head;
				onReady?.();
			});
			on('request', (w, seq) => {
				if (!w.message) return;
				onFrame({
					kind: 'request',
					seq,
					sessionId: str(w.session),
					message: map.toAssistantMessage(w.message as Wire.AssistantMessage)
				});
			});
			on('gap', () => onFrame({ kind: 'gap' }));
			source.onerror = () => {
				if (source.readyState === EventSource.CLOSED) retry = setTimeout(open, STREAM_RETRY_MS);
			};
		};
		open();
		return () => {
			clearTimeout(retry);
			es.close();
		};
	}
};

// --- ask (read-only sessions beside the run) ----------------------------------

export const ask = {
	/** The pane: on or off (and why), its sessions, their conversations and
	 *  models, and the models it could answer with. */
	state: async (runId: string): Promise<AskState> =>
		map.toAskState(await unwrap(gen.getAsk({ path: { id: runId } }))),
	/** Ask a question in a session (none: the run's latest, opened when it
	 *  has none); the answer arrives on the stream. Rejects (409) when the
	 *  pane is off or the session is writing an answer, (404) for a session
	 *  the run does not have. */
	send: async (
		runId: string,
		text: string,
		sessionId?: string,
		attachmentIds?: string[]
	): Promise<AskMessage> =>
		map.toAskMessage(
			await unwrap(
				gen.askRun({
					path: { id: runId },
					body: {
						text,
						thread_id: sessionId || undefined,
						...(attachmentIds?.length ? { attachment_ids: attachmentIds } : {})
					}
				})
			)
		),
	/** Pick the model a session (none: the run's latest) answers with. */
	setModel: (runId: string, model: string, sessionId?: string) =>
		unwrapVoid(
			gen.setAskModel({ path: { id: runId }, body: { model, thread_id: sessionId || undefined } })
		),
	/** Open a new session: no messages, the model of the run's latest. */
	newSession: async (runId: string): Promise<AskSession> =>
		map.toAskSession(await unwrap(gen.newAskThread({ path: { id: runId } }))),
	/** Follow the pane: every session's messages as they land (replayed from
	 *  afterSeq), an answer's text as it is written, a session's state as it
	 *  changes, sessions as they open. onReconnect fires when the browser
	 *  re-opens the stream, so the caller can refetch what a dropped
	 *  connection may have missed. */
	stream(
		runId: string,
		onFrame: (f: AskFrame) => void,
		onReconnect?: () => void,
		afterSeq = 0
	): () => void {
		let after = afterSeq;
		let opened = false;
		let es: EventSource;
		let retry: ReturnType<typeof setTimeout> | undefined;
		const open = () => {
			const source = new EventSource(`/api/runs/${runId}/ask/stream?after_seq=${after}`);
			es = source;
			source.onopen = () => {
				if (opened) onReconnect?.();
				opened = true;
			};
			source.onmessage = (m) => {
				const w = JSON.parse(m.data) as { message?: Wire.Message };
				if (!w.message) return;
				const message = map.toAskMessage(w.message);
				after = message.seq;
				onFrame({ kind: 'message', sessionId: message.sessionId, message });
			};
			source.addEventListener('delta', (m) => {
				const w = JSON.parse((m as MessageEvent).data) as {
					thread_id?: string;
					text?: string;
					tool?: string;
				};
				onFrame({
					kind: 'delta',
					sessionId: w.thread_id ?? '',
					text: w.text ?? '',
					tool: w.tool || undefined
				});
			});
			source.addEventListener('state', (m) => {
				const w = JSON.parse((m as MessageEvent).data) as {
					thread_id?: string;
					busy?: boolean;
					model?: string;
				};
				onFrame({
					kind: 'state',
					sessionId: w.thread_id ?? '',
					busy: !!w.busy,
					model: w.model || undefined
				});
			});
			source.addEventListener('thread', (m) => {
				const w = JSON.parse((m as MessageEvent).data) as { thread?: Wire.ThreadState };
				if (!w.thread) return;
				onFrame({ kind: 'session', session: map.toAskSession(w.thread) });
			});
			// As runs.events: an error status ends a stream for good.
			source.onerror = () => {
				if (source.readyState === EventSource.CLOSED) retry = setTimeout(open, STREAM_RETRY_MS);
			};
		};
		open();
		return () => {
			clearTimeout(retry);
			es.close();
		};
	}
};

// --- workspace (files, changes, terminal) -------------------------------------

// Every workspace call takes repo: the checkout of a multi-repo run ('' =
// the primary).
export const workspace = {
	/** The run's checkouts, the primary first. */
	repos: async (runId: string): Promise<RunCheckout[]> =>
		many(await unwrap(gen.getWorkspaceRepos({ path: { id: runId } })), (c) => ({
			name: c.name,
			dir: c.dir,
			url: c.url,
			branch: c.branch,
			source: c.source,
			primary: c.primary ?? false
		})),

	/** One directory level of the checkout; '' is the root. */
	tree: async (runId: string, path = '', repo = ''): Promise<WorkspaceEntry[]> =>
		many(
			await unwrap(gen.getWorkspaceTree({ path: { id: runId }, query: { path, repo } })),
			map.toWorkspaceEntry
		),

	file: async (runId: string, path: string, repo = ''): Promise<WorkspaceFile> =>
		map.toWorkspaceFile(
			await unwrap(gen.getWorkspaceFile({ path: { id: runId }, query: { path, repo } }))
		),

	/** One directory level anywhere in the workspace, as its remote user:
	 *  path is absolute or ~ / ~/…; entries carry absolute paths. */
	pathTree: async (runId: string, path: string): Promise<WorkspaceEntry[]> =>
		many(
			await unwrap(gen.getWorkspacePathTree({ path: { id: runId }, query: { path } })),
			map.toWorkspaceEntry
		),

	/** One file by absolute or ~/… path; file.path is the expanded, cleaned
	 *  absolute path. 400 for anything but a regular file, 403 unreadable. */
	pathFile: async (runId: string, path: string): Promise<WorkspaceFile> =>
		map.toWorkspaceFile(
			await unwrap(gen.getWorkspacePathFile({ path: { id: runId }, query: { path } }))
		),

	/** Each location's existence, size and mtime, in the order asked (at most
	 *  256 per call). One unreadable location carries its own error. */
	stat: async (runId: string, locs: FileLoc[]): Promise<PathStat[]> =>
		many(
			(
				await unwrap(
					gen.statWorkspacePaths({ path: { id: runId }, body: { items: locs.map(pathRefBody) } })
				)
			).items,
			map.toPathStat
		),

	/** Where a mentioned path lives: tried in checkout repo first, then the
	 *  others; absolute paths inside a checkout map back to it. 404 when
	 *  nothing exists. */
	resolve: async (runId: string, path: string, repo = ''): Promise<ResolvedPath> =>
		map.toResolvedPath(
			await unwrap(gen.resolveWorkspacePath({ path: { id: runId }, query: { path, repo } }))
		),

	/** A checkout's changes against the branch it forked from. */
	changes: async (runId: string, repo = ''): Promise<WorkspaceChanges> =>
		map.toWorkspaceChanges(
			await unwrap(gen.getWorkspaceChanges({ path: { id: runId }, query: { repo } }))
		),

	diff: async (runId: string, path: string, repo = ''): Promise<FileDiff> =>
		map.toFileDiff(
			await unwrap(gen.getWorkspaceDiff({ path: { id: runId }, query: { path, repo } }))
		),

	/** The workspace's terminal sessions, oldest first: shared by everyone with
	 *  run:shell; a busy one runs a program that keeps the workspace awake.
	 *  501 when the workspace's sidecar predates sessions. */
	terminals: async (runId: string): Promise<TerminalSession[]> =>
		many(await unwrap(gen.listRunTerminals({ path: { id: runId } })), map.toTerminalSession),

	/** End a terminal session's shell; 404 when it already ended. */
	closeTerminal: (runId: string, session: string): Promise<void> =>
		unwrapVoid(gen.closeRunTerminal({ path: { id: runId, session } })),

	/** WebSocket URL of a terminal in the workspace: a new session in repo's
	 *  checkout, or the given session re-attached (binary frames are
	 *  keystrokes/output; JSON text frames are control: {type:'resize',cols,
	 *  rows} from the page, {type:'session'|'exit',…} from the workspace).
	 *  Not in the generated client: a protocol switch is not an OpenAPI call. */
	terminalUrl: (
		runId: string,
		cols: number,
		rows: number,
		repo = '',
		session = '',
		page: Pick<Location, 'protocol' | 'host'> = location
	): string => {
		const proto = page.protocol === 'https:' ? 'wss:' : 'ws:';
		const q = new URLSearchParams({ cols: String(cols), rows: String(rows), repo });
		if (session) q.set('session', session);
		return `${proto}//${page.host}/api/runs/${runId}/terminal?${q}`;
	}
};

// --- egress ------------------------------------------------------------------

/** How the audit views filter: by verdict, by host substring, capped. */
export interface EgressAuditFilter {
	verdict?: 'allow' | 'deny';
	host?: string;
	limit?: number;
}

export const egress = {
	/** The compiled-in "sensible defaults" allowlist the project form offers. */
	defaults: async (): Promise<string[]> => (await unwrap(gen.getEgressDefaults())).domains ?? [],

	denials: async (runId: string): Promise<EgressDenial[]> =>
		many(await unwrap(gen.listEgressDenials({ path: { id: runId } })), map.toEgressDenial),

	/** The rule in force right now; null when the run has no live gateway. */
	policy: async (runId: string): Promise<EgressPolicy | null> => {
		const w = await unwrapOptional(gen.getRunEgressPolicy({ path: { id: runId } }));
		return w ? map.toEgressPolicy(w) : null;
	},

	/** Allow a host instantly (no restart) and persist it to the project. */
	allow: async (runId: string, host: string): Promise<boolean> =>
		(await unwrap(gen.allowEgressHost({ path: { id: runId }, body: { host } }))).persisted,

	/** allow=true permits, allow=false force-blocks (overriding the base
	 *  allowlist). Live, and persisted to the project. */
	setRule: async (runId: string, host: string, allow: boolean): Promise<boolean> =>
		(await unwrap(gen.setEgressRule({ path: { id: runId }, body: { host, allow } }))).persisted,

	runAudit: async (runId: string, opts?: EgressAuditFilter): Promise<EgressAuditRow[]> =>
		many(
			await unwrap(gen.getRunEgressAudit({ path: { id: runId }, query: { ...opts } })),
			map.toEgressAuditRow
		),

	projectAudit: async (projectId: string, opts?: EgressAuditFilter): Promise<EgressAuditRow[]> =>
		many(
			await unwrap(gen.getProjectEgressAudit({ path: { id: projectId }, query: { ...opts } })),
			map.toEgressAuditRow
		)
};

// --- notices -----------------------------------------------------------------

export const notices = {
	list: async (): Promise<Notice[]> => many(await unwrap(gen.listNotices()), map.toNotice),
	dismiss: (id: string) => unwrapVoid(gen.dismissNotice({ path: { id } })),
	dismissAll: () => unwrapVoid(gen.dismissAllNotices())
};

// --- pings -------------------------------------------------------------------

export const pings = {
	list: async (status: 'pending' | 'answered' | 'all' = 'pending', limit = 100): Promise<Ping[]> =>
		many(await unwrap(gen.listPings({ query: { status, limit } })), map.toPing),

	pending: async (): Promise<Ping[]> =>
		many(await unwrap(gen.listPings({ query: { status: 'pending' } })), map.toPing),

	get: async (pingId: string): Promise<Ping> =>
		map.toPing(await unwrap(gen.getPing({ path: { pid: pingId } }))),

	/** A ping's attached files: the declared refs joined with their raise-time
	 *  snapshots, primary first. What the review workbench renders. */
	payload: async (pingId: string): Promise<PingPayload> =>
		map.toPingPayload(await unwrap(gen.getPingFiles({ path: { pid: pingId } }))),

	/** An answer: approve|reject, or a form's accept (with its `content`)
	 *  or decline (the reason in `feedback`). With `review`, the person's
	 *  comments on the files shown (feedback is then the review's summary);
	 *  a comment's attachments are among `attachmentIds`. With `curated`,
	 *  what they made of each review document the gate showed. */
	answer: (pingId: string, input: PingAnswerInput) =>
		unwrapVoid(
			gen.answerPing({
				path: { pid: pingId },
				body: {
					answer: input.answer,
					...(input.feedback ? { feedback: input.feedback } : {}),
					...(input.content ? { content: input.content } : {}),
					...(input.attachmentIds?.length ? { attachment_ids: input.attachmentIds } : {}),
					...(input.review?.length ? { review: input.review.map(map.fromReviewComment) } : {}),
					...(input.curated && Object.keys(input.curated).length
						? {
								curated: Object.fromEntries(
									Object.entries(input.curated).map(([p, c]) => [p, map.fromCuration(c)])
								)
							}
						: {})
				}
			})
		),

	/** A question's review documents, decoded as the gate showed them: what
	 *  the curation page lists item by item. */
	curation: async (pingId: string): Promise<CurationView> =>
		map.toCurationView(await unwrap(gen.getPingCuration({ path: { pid: pingId } })))
};

// --- tickets -----------------------------------------------------------------

// A ticket is addressed by its workshop and its key in the workshop's
// source (the ticket's id on the internal tracker). The SDK escapes path
// values with encodeURIComponent, so a key with '/' or '#' in it (GitLab's
// 'group/project#12') stays one segment. See projects.tickets / .ticket for
// the reads.
export const tickets = {
	/** A ticket's local record by its id (what runs point at), with the
	 *  workshops on its source: where a link from a run lands. */
	get: async (id: string): Promise<TicketRecord> =>
		map.toTicketRecord(await unwrap(gen.getTicketRecord({ path: { id } }))),

	/** A new ticket on the workshop's internal tracker; a remote source is
	 *  refused (400). */
	create: async (projectId: string, draft: TicketDraft): Promise<TicketDetail> =>
		map.toTicketDetail(
			await unwrap(gen.createWorkshopTicket({ path: { id: projectId }, body: ticketBody(draft) }))
		),

	/** An internal ticket takes the whole draft; a remote issue only its base
	 *  branch (which makes its record). */
	update: async (projectId: string, key: string, draft: TicketDraft): Promise<TicketDetail> =>
		map.toTicketDetail(
			await unwrap(
				gen.updateWorkshopTicket({ path: { id: projectId, key }, body: ticketBody(draft) })
			)
		),

	/** The ticket's history, newest first (the newest is the ticket now). */
	versions: async (projectId: string, key: string): Promise<TicketVersionSummary[]> =>
		many(
			await unwrap(gen.listWorkshopTicketVersions({ path: { id: projectId, key } })),
			map.toTicketVersionSummary
		),

	version: async (projectId: string, key: string, seq: number): Promise<TicketVersion> =>
		map.toTicketVersion(
			await unwrap(gen.getWorkshopTicketVersion({ path: { id: projectId, key, seq: String(seq) } }))
		),

	/** Applies an old version as a new one. A remote record is refused (400),
	 *  as is content no longer valid. */
	restore: async (projectId: string, key: string, seq: number): Promise<TicketDetail> =>
		map.toTicketDetail(
			await unwrap(
				gen.restoreWorkshopTicketVersion({ path: { id: projectId, key, seq: String(seq) } })
			)
		),

	/** Internal tickets only. */
	remove: (projectId: string, key: string) =>
		unwrapVoid(gen.deleteWorkshopTicket({ path: { id: projectId, key } })),

	/** Move the ticket in its tracker, to a status or transition named as the
	 *  tracker names it. One it cannot reach is refused (400) naming those it
	 *  can. */
	setStatus: async (projectId: string, key: string, status: string): Promise<TicketDetail> =>
		map.toTicketDetail(
			await unwrap(gen.setWorkshopTicketStatus({ path: { id: projectId, key }, body: { status } }))
		),

	setLabels: async (projectId: string, key: string, labels: string[]): Promise<TicketDetail> =>
		map.toTicketDetail(
			await unwrap(gen.setWorkshopTicketLabels({ path: { id: projectId, key }, body: { labels } }))
		),

	/** Oldest first. */
	comments: async (
		projectId: string,
		key: string,
		opts?: { refresh?: boolean }
	): Promise<TicketComment[]> =>
		many(
			await unwrap(
				gen.listWorkshopTicketComments({
					path: { id: projectId, key },
					query: refreshQuery(opts?.refresh)
				})
			),
			map.toTicketComment
		),

	/** Posts to the ticket's tracker; resolves to the whole updated thread. */
	addComment: async (projectId: string, key: string, body: string): Promise<TicketComment[]> =>
		many(
			await unwrap(gen.addWorkshopTicketComment({ path: { id: projectId, key }, body: { body } })),
			map.toTicketComment
		),

	/** A ticket's files: those uploaded here (shared by every run of it, so
	 *  they hang off the ticket rather than a run) and the remote issue's own. */
	attachments: async (projectId: string, key: string): Promise<TicketAttachments> =>
		map.toTicketAttachments(
			await unwrap(gen.getWorkshopTicketAttachments({ path: { id: projectId, key } }))
		),

	/** Start one attempt. The input is per-attempt and never modifies the
	 *  ticket. Returns the new run's id. A ticket has one active run at a
	 *  time across every workshop: see busyRunOf for the refusal. */
	startRun: async (projectId: string, key: string, opts?: RunInput): Promise<string> =>
		(
			await unwrap(
				gen.startWorkshopTicketRun({ path: { id: projectId, key }, body: runInputBody(opts) })
			)
		).run_id
};

/** The 409 body of a refusal, when the error is one. */
function conflictBody(e: unknown): Record<string, unknown> | undefined {
	if (!(e instanceof ApiError) || e.status !== 409) return undefined;
	return e.body && typeof e.body === 'object' ? (e.body as Record<string, unknown>) : {};
}

/** Whether a call was refused because what it names is not there (404): an
 *  expired terminal sign-in code, say. */
export function isNotFound(e: unknown): boolean {
	return e instanceof ApiError && e.status === 404;
}

/** The run in the way, when starting a run was refused because the ticket
 *  already has an active one. */
export function busyRunOf(e: unknown): string | undefined {
	const runId = conflictBody(e)?.run_id;
	return typeof runId === 'string' && runId ? runId : undefined;
}

/** A tracker list save refused because a deleted row is still in use: it
 *  needs a replacement. */
export const isInUse = (e: unknown): boolean => conflictBody(e) !== undefined;

// --- views -------------------------------------------------------------------

// One's saved views of the Tickets and Merge requests pages (a person's own:
// another's is a 404). A duplicate name of a kind is a 409.
export const views = {
	/** One's views of a kind, in their order. */
	list: async (kind: ViewKind): Promise<View[]> =>
		many(await unwrap(gen.listMyViews({ query: { kind } })), map.toView),

	/** A new view, last of its kind. */
	create: async (v: { kind: ViewKind; name: string; filters: ViewFilters }): Promise<View> =>
		map.toView(await unwrap(gen.createMyView({ body: v }))),

	update: async (id: string, v: { name: string; filters: ViewFilters }): Promise<View> =>
		map.toView(await unwrap(gen.updateMyView({ path: { id }, body: v }))),

	/** ids: every one of one's views of the kind, each once, in the new
	 *  order; the views come back in it. */
	reorder: async (kind: ViewKind, ids: string[]): Promise<View[]> =>
		many(await unwrap(gen.reorderMyViews({ body: { kind, ids } })), map.toView),

	remove: (id: string) => unwrapVoid(gen.deleteMyView({ path: { id } }))
};

// --- projects ----------------------------------------------------------------

export const projects = {
	list: async (): Promise<Project[]> => many(await unwrap(gen.listProjects()), map.toProject),

	get: async (id: string): Promise<Project> =>
		map.toProject(await unwrap(gen.getProject({ path: { id } }))),

	create: async (draft: ProjectDraft): Promise<Project> =>
		map.toProject(await unwrap(gen.createProject({ body: projectBody(draft) }))),

	update: async (id: string, draft: ProjectDraft): Promise<Project> =>
		map.toProject(await unwrap(gen.updateProject({ path: { id }, body: projectBody(draft) }))),

	remove: (id: string) => unwrapVoid(gen.deleteProject({ path: { id } })),

	// Sharing: the accounts a workshop is shared with, and their roles. Only
	// the owner may add, change or remove a maintainer (403).

	members: async (id: string): Promise<Member[]> =>
		many(await unwrap(gen.listMembers({ path: { id } })), map.toMember),

	/** Share the workshop with an account, by handle or email. An unknown
	 *  account is a 404; the owner itself a 400. */
	addMember: async (id: string, login: string, role: MemberRole): Promise<Member> =>
		map.toMember(await unwrap(gen.addMember({ path: { id }, body: { login, role } }))),

	updateMember: async (id: string, userId: string, role: MemberRole): Promise<Member> =>
		map.toMember(await unwrap(gen.updateMember({ path: { id, uid: userId }, body: { role } }))),

	removeMember: (id: string, userId: string) =>
		unwrapVoid(gen.removeMember({ path: { id, uid: userId } })),

	/** A member leaving a workshop shared with them. */
	leave: (id: string) => unwrapVoid(gen.leaveProject({ path: { id } })),

	/** One page of the workshop's tickets, read live from its source. done
	 *  defaults to open; pass the last page's next as cursor for the one
	 *  after it. view is one of one's tickets views, and a filter given
	 *  beside it replaces the view's; warnings name the filters the source
	 *  could not apply. A tracker holding off for its rate limit with
	 *  nothing cached answers 503. */
	tickets: async (id: string, query: TicketQuery = {}): Promise<TicketPage> =>
		map.toTicketPage(
			await unwrap(
				gen.listWorkshopTickets({
					path: { id },
					query: {
						...(query.view ? { view: query.view } : {}),
						...(query.q !== undefined ? { q: query.q } : {}),
						...(query.done ? { done: query.done } : {}),
						...(query.assignee !== undefined ? { assignee: query.assignee } : {}),
						...(query.project !== undefined ? { project: query.project } : {}),
						...(query.status ? { status: listQuery(query.status) } : {}),
						...(query.type ? { type: listQuery(query.type) } : {}),
						...(query.label ? { label: listQuery(query.label) } : {}),
						...(query.cursor ? { cursor: query.cursor } : {}),
						...(query.limit ? { limit: query.limit } : {}),
						...refreshQuery(query.refresh)
					}
				})
			)
		),

	/** One ticket of the workshop's source by its key (on the internal
	 *  tracker, its id), live, with its record. */
	ticket: async (id: string, key: string, opts?: { refresh?: boolean }): Promise<TicketDetail> =>
		map.toTicketDetail(
			await unwrap(gen.getWorkshopTicket({ path: { id, key }, query: refreshQuery(opts?.refresh) }))
		),

	/** The statuses of the workshop's ticket source: what its tickets move
	 *  through, read by whoever reads its tickets (the source is its owner's). */
	ticketStatuses: async (id: string): Promise<TrackerStatusList> =>
		map.toTrackerStatusList(await unwrap(gen.listWorkshopTicketStatuses({ path: { id } }))),

	/** The issue types of the workshop's ticket source, like ticketStatuses. */
	ticketTypes: async (id: string): Promise<TrackerType[]> =>
		many((await unwrap(gen.listWorkshopTicketTypes({ path: { id } }))).types, map.toTrackerType),

	/** The labels the workshop's ticket source has, sorted, for a label
	 *  filter to suggest; none when the tracker cannot list them. */
	ticketLabels: async (id: string): Promise<string[]> =>
		(await unwrap(gen.listWorkshopTicketLabels({ path: { id } }))) ?? [],

	/** Branches of the project's repository, for the source-branch picker. */
	branches: async (id: string): Promise<Branch[]> =>
		many(await unwrap(gen.listProjectBranches({ path: { id } })), map.toBranch),
	/** The repository's open merge requests, newest first: what a run of a
	 *  flow with operates_on: merge_request may be started on. */
	mergeRequests: async (id: string, repo?: string): Promise<MergeRequestRow[]> =>
		(await projects.mergeRequestList(id, repo)).mrs,
	/** The repository's merge requests a view or filters pick, newest first
	 *  (open ones with neither), and the filters the host could not apply.
	 *  A filter given beside view replaces the view's. */
	mergeRequestList: async (
		id: string,
		repo?: string,
		params: MRFilterParams & { view?: string } = {}
	): Promise<{ mrs: MergeRequestRow[]; warnings: Unapplied[] }> => {
		const query = {
			...(repo ? { repo } : {}),
			...params,
			...(params.label ? { label: listQuery(params.label) } : {})
		};
		const page = await unwrap(
			gen.listProjectMrs({
				path: { id },
				query: Object.keys(query).length ? query : undefined
			})
		);
		return {
			mrs: many(page.mrs, map.toMergeRequestRow),
			warnings: many(page.warnings, map.toUnapplied)
		};
	},
	/** The labels the repository's host has, sorted, for a label filter to
	 *  suggest; none when it cannot list them. */
	mrLabels: async (id: string, repo?: string): Promise<string[]> =>
		(await unwrap(gen.listProjectMrLabels({ path: { id }, query: repo ? { repo } : undefined }))) ??
		[],
	/** One merge request, with its description and the runs on it. */
	mergeRequest: async (id: string, iid: number, repo?: string): Promise<MergeRequestRow> =>
		map.toMergeRequestRow(
			await unwrap(
				gen.getProjectMr({ path: { id, iid: String(iid) }, query: repo ? { repo } : undefined })
			)
		),
	/** Start a run of a flow on a merge request (the flow's operates_on must
	 *  be merge_request), given its title and description: no ticket. */
	startRunOnMR: async (
		id: string,
		iid: number,
		opts?: {
			configuration?: string;
			flow?: string;
			repo?: string;
			params?: Record<string, string>;
			/** undefined = not sent (the configuration's); [] = none. */
			skillsets?: SkillsetRef[];
		}
	): Promise<{ runId: string }> => {
		const r = await unwrap(
			gen.startMrRun({
				path: { id, iid: String(iid) },
				body: {
					...startChoice(opts),
					...(opts?.flow ? { flow: opts.flow } : {}),
					...(opts?.repo ? { repo: opts.repo } : {}),
					...(opts?.params && Object.keys(opts.params).length ? { params: opts.params } : {})
				}
			})
		);
		return { runId: r.run_id };
	},
	/** Start a run on nothing (the flow's operates_on must be nothing): a
	 *  workspace on a branch, with no ticket or merge request. Everything is
	 *  optional — the engine names an unnamed run "manual run - <time>" and
	 *  starts from the repository's default branch. newBranch names the fresh
	 *  branch forked from it (after the run when left out); onBranch works on
	 *  the branch itself instead. */
	startRunOnNothing: async (
		id: string,
		opts?: {
			configuration?: string;
			flow?: string;
			title?: string;
			branch?: string;
			onBranch?: boolean;
			newBranch?: string;
			params?: Record<string, string>;
			/** undefined = not sent (the configuration's); [] = none. */
			skillsets?: SkillsetRef[];
		}
	): Promise<{ runId: string }> => {
		const r = await unwrap(
			gen.startNothingRun({
				path: { id },
				body: {
					...startChoice(opts),
					...(opts?.flow ? { flow: opts.flow } : {}),
					...(opts?.title?.trim() ? { title: opts.title.trim() } : {}),
					...(opts?.branch ? { branch: opts.branch } : {}),
					...(opts?.onBranch ? { on_branch: true } : {}),
					...(opts?.newBranch?.trim() ? { new_branch: opts.newBranch.trim() } : {}),
					...(opts?.params && Object.keys(opts.params).length ? { params: opts.params } : {})
				}
			})
		);
		return { runId: r.run_id };
	},

	/** Readiness of the workshop; with a configuration, checked as a start on
	 *  it would be (its flow, skillsets, secrets). */
	preflight: async (id: string, configurationId?: string): Promise<Preflight> =>
		map.toPreflight(
			await unwrap(
				gen.preflightProject({
					path: { id },
					query: configurationId ? { configuration: configurationId } : undefined
				})
			)
		),

	/** The harness integrations the workshop's runs may use. */
	harnesses: async (id: string): Promise<ProjectHarness[]> =>
		many(await unwrap(gen.listProjectHarnesses({ path: { id } })), map.toProjectHarness),

	/** One of those harnesses' models, for a configuration's model parameter. */
	harnessModels: async (id: string, harnessId: string): Promise<Model[]> =>
		many(await unwrap(gen.listProjectHarnessModels({ path: { id, hid: harnessId } })), map.toModel),

	/** The skillsets a configuration of the workshop may install. */
	skillsets: async (id: string): Promise<ProjectSkillset[]> =>
		many(await unwrap(gen.listProjectSkillsets({ path: { id } })), map.toProjectSkillset),

	/** What the workshop's recent runs' sandboxes reached, newest first
	 *  (engine memory: empty since it started). */
	sandboxUsage: async (id: string): Promise<SandboxRunUsage[]> =>
		many((await unwrap(gen.getSandboxUsage({ path: { id } }))).runs, map.toSandboxRunUsage),

	/** Prove the workspace really builds. keep leaves the container up; a
	 *  configuration checks with its skillsets (absent = the default's). */
	startEnvCheck: async (id: string, keep: boolean, configuration?: string): Promise<string> =>
		(
			await unwrap(
				gen.startEnvCheck({
					path: { id },
					body: { keep, ...(configuration ? { configuration } : {}) }
				})
			)
		).check_id,

	envCheck: async (checkId: string): Promise<EnvCheck> =>
		map.toEnvCheck(await unwrap(gen.getEnvCheck({ path: { id: checkId } }))),

	/** The project's latest check, running or not; null when none has run
	 *  since the engine started. */
	latestEnvCheck: async (id: string): Promise<EnvCheck | null> => {
		const w = await unwrapOptional(gen.getLatestEnvCheck({ path: { id } }));
		return w ? map.toEnvCheck(w) : null;
	},

	/** Stop a running check; it still destroys its workspace. */
	cancelEnvCheck: (checkId: string) => unwrapVoid(gen.cancelEnvCheck({ path: { id: checkId } })),

	/** The devcontainer build cache: what makes a second run of this project
	 *  fast. null when the provisioner keeps none — a different answer from an
	 *  empty one, and the UI says so. */
	buildCache: async (id: string): Promise<BuildCache | null> => {
		const w = await unwrapOptional(gen.getBuildCache({ path: { id } }));
		return w ? map.toBuildCache(w) : null;
	},

	/** Empty it. The next build repopulates it, so the cost of being wrong is
	 *  one slow build. */
	clearBuildCache: (id: string) => unwrapVoid(gen.clearBuildCache({ path: { id } })),

	/** The cached folders the project's gateway keeps: sizes, saves, hits and
	 *  misses. null when the provisioner keeps none. */
	folderCaches: async (id: string): Promise<FolderCaches | null> => {
		const w = await unwrapOptional(gen.getFolderCaches({ path: { id } }));
		return w ? map.toFolderCaches(w) : null;
	},

	/** Delete one cached folder (name), or all of them: the next clean run
	 *  saves each afresh. */
	clearFolderCache: (id: string, name?: string) =>
		name
			? unwrapVoid(gen.clearFolderCache({ path: { id, name } }))
			: unwrapVoid(gen.clearFolderCaches({ path: { id } })),

	/** The workshop's secrets: names and when each was last set, never a value. */
	secrets: async (id: string): Promise<ProjectSecret[]> =>
		many(await unwrap(gen.listProjectSecrets({ path: { id } })), map.toProjectSecret),

	/** Set (or replace) a secret's value. */
	setSecret: async (id: string, name: string, value: string): Promise<ProjectSecret> =>
		map.toProjectSecret(
			await unwrap(gen.setProjectSecret({ path: { id, name }, body: { value } }))
		),

	deleteSecret: (id: string, name: string) =>
		unwrapVoid(gen.deleteProjectSecret({ path: { id, name } })),

	/** The workshop's browser: its toggle, and whether its container runs. */
	browser: async (id: string): Promise<BrowserStatus> =>
		map.toBrowserStatus(await unwrap(gen.getProjectBrowser({ path: { id } })))
};

// --- model provider credentials ---------------------------------------------

export const credentials = {
	/** The providers apothecary manages, narrowed to one harness kind. */
	providers: async (harness?: string): Promise<ProviderInfo[]> =>
		many(
			await unwrap(gen.listProviders({ query: harness ? { harness } : {} })),
			map.toProviderInfo
		),

	list: async (): Promise<Credential[]> =>
		many(await unwrap(gen.listCredentials()), map.toCredential),

	/** Add an API key. */
	addKey: async (provider: string, key: string, name?: string): Promise<Credential> =>
		map.toCredential(await unwrap(gen.createCredential({ body: { provider, key, name } }))),

	/** Import a credential file a harness CLI wrote. */
	importFile: async (text: string): Promise<CredentialImport> => {
		const r = await unwrap(gen.importCredentials({ body: { text } }));
		return { created: many(r.created, map.toCredential), rejected: r.rejected ?? [] };
	},

	rename: async (id: string, name: string): Promise<Credential> =>
		map.toCredential(await unwrap(gen.renameCredential({ path: { id }, body: { name } }))),

	remove: (id: string) => unwrapVoid(gen.deleteCredential({ path: { id } })),

	test: async (id: string): Promise<{ ok: boolean; error?: string; warnings: string[] }> => {
		const r = await unwrap(gen.testCredential({ path: { id } }));
		return { ok: r.ok, error: r.error, warnings: r.warnings ?? [] };
	},

	/** Start signing in to a provider from the engine. */
	signIn: async (provider: string): Promise<SignInPending> =>
		map.toSignInPending(await unwrap(gen.startSignIn({ body: { provider } }))),

	/** Finish a sign-in: null while a device sign-in waits for approval.
	 *  into: signing in again, the login whose tokens it replaces. */
	completeSignIn: async (
		id: string,
		pasted?: string,
		name?: string,
		into?: string
	): Promise<Credential | null> => {
		const r = await unwrap(
			gen.completeSignIn({ path: { sid: id }, body: { pasted, name, credential_id: into } })
		);
		return r.pending || !r.credential ? null : map.toCredential(r.credential);
	}
};

// --- custom model providers (admin) -----------------------------------------

const customBody = (c: CustomProvider) => ({
	id: c.id,
	name: c.name,
	base_url: c.baseUrl,
	key_required: c.keyRequired
});

export const customProviders = {
	list: async (): Promise<CustomProvider[]> =>
		many(await unwrap(gen.listCustomProviders()), map.toCustomProvider),

	/** Add one; its id gets the custom- prefix when it lacks it. */
	create: async (c: CustomProvider): Promise<CustomProvider> =>
		map.toCustomProvider(await unwrap(gen.createCustomProvider({ body: customBody(c) }))),

	/** Change its name, base URL or key requirement; the id is fixed. */
	update: async (c: CustomProvider): Promise<CustomProvider> =>
		map.toCustomProvider(
			await unwrap(gen.updateCustomProvider({ path: { id: c.id }, body: customBody(c) }))
		),

	remove: (id: string) => unwrapVoid(gen.deleteCustomProvider({ path: { id } })),

	/** List its models from the engine, with no key. */
	test: async (id: string): Promise<CustomProviderTest> =>
		map.toCustomProviderTest(await unwrap(gen.testCustomProvider({ path: { id } })))
};

// --- integrations ------------------------------------------------------------

/** An integration's edit: config replaces whole; secrets merge (a key
 *  present replaces, "" deletes, absent keeps). */
export interface IntegrationPatch {
	name?: string;
	config?: Record<string, unknown>;
	secrets?: Record<string, string>;
}
type TestOutcome = { ok: boolean; error?: string; warnings: string[] };
const toTestOutcome = (r: { ok: boolean; error?: string; warnings?: string[] }): TestOutcome => ({
	ok: r.ok,
	error: r.error,
	warnings: r.warnings ?? []
});

export const integrations = {
	list: async (): Promise<Integration[]> =>
		many(await unwrap(gen.listIntegrations()), map.toIntegration),

	create: async (draft: IntegrationDraft): Promise<Integration> =>
		map.toIntegration(await unwrap(gen.createIntegration({ body: { ...draft } }))),

	update: async (id: string, patch: IntegrationPatch): Promise<Integration> =>
		map.toIntegration(
			await unwrap(
				gen.updateIntegration({ path: { id }, body: { name: patch.name ?? '', ...patch } })
			)
		),

	/** One a workshop uses (its ticket source included) is refused (409)
	 *  naming the workshops; the internal tracker always is (400). */
	remove: (id: string) => unwrapVoid(gen.deleteIntegration({ path: { id } })),

	/** A tracker's statuses: a remote one's read live (refresh reads the
	 *  tracker now rather than the cached copy) and read-only. */
	statuses: async (id: string, refresh = false): Promise<TrackerStatusList> =>
		map.toTrackerStatusList(
			await unwrap(gen.listTrackerStatuses({ path: { id }, query: refreshQuery(refresh) }))
		),

	/** The internal tracker's list as given (no id = new, missing = deleted).
	 *  replaceWith maps a deleted status in use to the one its tickets move
	 *  to (see isInUse). */
	saveStatuses: async (
		id: string,
		statuses: TrackerStatus[],
		replaceWith?: Record<string, string>
	): Promise<TrackerStatusList> =>
		map.toTrackerStatusList(
			await unwrap(
				gen.putTrackerStatuses({
					path: { id },
					body: {
						statuses: statuses.map(map.fromTrackerStatus),
						...(replaceWith ? { replace_with: replaceWith } : {})
					}
				})
			)
		),

	/** refresh reads a remote tracker's types now rather than the cached copy. */
	types: async (id: string, refresh = false): Promise<TrackerType[]> =>
		many(
			(await unwrap(gen.listTrackerTypes({ path: { id }, query: refreshQuery(refresh) }))).types,
			map.toTrackerType
		),

	/** The internal tracker's list as given, like saveStatuses; a remote
	 *  tracker's rows only take changeType. */
	saveTypes: async (
		id: string,
		types: TrackerType[],
		replaceWith?: Record<string, string>
	): Promise<TrackerType[]> =>
		many(
			(
				await unwrap(
					gen.putTrackerTypes({
						path: { id },
						body: {
							types: types.map(map.fromTrackerType),
							...(replaceWith ? { replace_with: replaceWith } : {})
						}
					})
				)
			).types,
			map.toTrackerType
		),

	/** Check the credentials against the real service. */
	test: async (id: string): Promise<TestOutcome> =>
		toTestOutcome(await unwrap(gen.testIntegration({ path: { id } }))),

	repos: async (id: string): Promise<Repo[]> =>
		many(await unwrap(gen.listIntegrationRepos({ path: { id } })), map.toRepo),

	models: async (id: string): Promise<Model[]> =>
		many(await unwrap(gen.listIntegrationModels({ path: { id } })), map.toModel)
};

// --- flows -------------------------------------------------------------------

// A flow belongs to a person's library, so the library calls name no project:
// they always act on the caller's own. A workshop reads its owner's library
// through the read-through calls (inWorkshop…), which is what a member who is
// not the owner sees. validate is pure parsing; templates are compiled in.
export const flows = {
	/** The caller's library: their flows plus the built-ins they have not
	 *  saved, each with the configurations that name it. */
	list: async (): Promise<Flow[]> => many(await unwrap(gen.listAllFlows()), map.toFlow),

	/** The compiled-in templates. */
	templates: async (): Promise<Flow[]> => many(await unwrap(gen.listFlowTemplates()), map.toFlow),

	/** One of the caller's flows; the built-in of that name (marked builtin)
	 *  when they have not saved their own. */
	get: async (name: string): Promise<Flow> =>
		map.toFlow(await unwrap(gen.getFlow({ path: { name } }))),

	/** The answer names the configurations the new document leaves unable to
	 *  run (none on a fresh name; a shadowed built-in's may be). */
	create: async (name: string, yaml: string, layout?: FlowLayout): Promise<FlowSaved> =>
		map.toFlowSaved(
			await unwrap(gen.createFlow({ body: { name, yaml, ...(layout ? { layout } : {}) } }))
		),

	/** Saving a built-in's name for the first time creates the caller's copy.
	 *  Every configuration naming it runs the new document: the answer lists
	 *  those the edit broke. */
	save: async (name: string, yaml: string, layout?: FlowLayout): Promise<FlowSaved> =>
		map.toFlowSaved(
			await unwrap(
				gen.updateFlow({ path: { name }, body: { yaml, ...(layout ? { layout } : {}) } })
			)
		),

	/** The configurations left naming a flow that is gone (a shadowing copy's
	 *  delete falls back to the built-in and may leave none). */
	remove: async (name: string): Promise<ConfigurationProblem[]> =>
		many((await unwrap(gen.deleteFlow({ path: { name } }))).problems, map.toConfigurationProblem),

	/** A new document with its own history. No newName = the same name: adopts
	 *  a built-in into the library. */
	copy: async (name: string, newName?: string): Promise<Flow> =>
		map.toFlow(await unwrap(gen.copyFlow({ path: { name }, body: { name: newName ?? '' } }))),

	/** The JSON Schema of a flow document as written, for the YAML editor. */
	schema: async (): Promise<Record<string, unknown>> =>
		(await unwrap(gen.getFlowSchema())) as Record<string, unknown>,

	/** Library-independent: the parser checks the document itself. */
	validate: async (yaml: string): Promise<FlowValidation> =>
		map.toFlowValidation(await unwrap(gen.validateFlow({ body: { yaml } }))),

	versions: async (name: string): Promise<FlowVersion[]> =>
		many(await unwrap(gen.listFlowVersions({ path: { name } })), map.toFlowVersion),

	version: async (hash: string): Promise<FlowVersion> =>
		map.toFlowVersion(await unwrap(gen.getFlowVersion({ path: { hash } }))),

	/** The workshop owner's flows as the caller may see them: without
	 *  authoring, only the configured ones and the built-ins not shadowed. */
	inWorkshop: async (projectId: string): Promise<Flow[]> =>
		many(await unwrap(gen.listWorkshopFlows({ path: { id: projectId } })), map.toFlow),

	getInWorkshop: async (projectId: string, name: string): Promise<Flow> =>
		map.toFlow(await unwrap(gen.getWorkshopFlow({ path: { id: projectId, name } }))),

	workshopVersions: async (projectId: string, name: string): Promise<FlowVersion[]> =>
		many(
			await unwrap(gen.listWorkshopFlowVersions({ path: { id: projectId, name } })),
			map.toFlowVersion
		),

	/** A version of the workshop owner's library (with authoring), one a run
	 *  of the workshop pinned, or a built-in's. */
	workshopVersion: async (projectId: string, hash: string): Promise<FlowVersion> =>
		map.toFlowVersion(await unwrap(gen.getWorkshopFlowVersion({ path: { id: projectId, hash } }))),

	/** The version a run is pinned to, read through the run: it outlives the
	 *  workshop it ran in. */
	runVersion: async (runId: string): Promise<FlowVersion> =>
		map.toFlowVersion(await unwrap(gen.getRunFlowVersion({ path: { id: runId } })))
};

// --- configurations ----------------------------------------------------------

// A workshop's named ways of running its owner's flows, and which one a start
// gets when it names none (per kind of work item and type: '' = any).
const configurationBody = (c: ConfigurationInput): Wire.ConfigurationRequest => ({
	name: c.name,
	description: c.description,
	flow_name: c.flowName,
	params: c.params,
	skillsets: c.skillsets
});

export const configurations = {
	list: async (projectId: string): Promise<Configuration[]> =>
		many(await unwrap(gen.listConfigurations({ path: { id: projectId } })), map.toConfiguration),

	get: async (projectId: string, id: string): Promise<Configuration> =>
		map.toConfiguration(await unwrap(gen.getConfiguration({ path: { id: projectId, cid: id } }))),

	create: async (projectId: string, input: ConfigurationInput): Promise<Configuration> =>
		map.toConfiguration(
			await unwrap(
				gen.createConfiguration({ path: { id: projectId }, body: configurationBody(input) })
			)
		),

	update: async (
		projectId: string,
		id: string,
		input: ConfigurationInput
	): Promise<Configuration> =>
		map.toConfiguration(
			await unwrap(
				gen.updateConfiguration({
					path: { id: projectId, cid: id },
					body: configurationBody(input)
				})
			)
		),

	/** Also removes the defaults that named it. */
	remove: (projectId: string, id: string) =>
		unwrapVoid(gen.deleteConfiguration({ path: { id: projectId, cid: id } })),

	defaults: async (projectId: string): Promise<ConfigurationDefault[]> =>
		many(
			await unwrap(gen.listConfigurationDefaults({ path: { id: projectId } })),
			map.toConfigurationDefault
		),

	/** Refused unless the configuration's flow starts on that kind. */
	setDefault: async (
		projectId: string,
		kind: DefaultKind,
		type: string,
		configurationId: string
	): Promise<ConfigurationDefault> =>
		map.toConfigurationDefault(
			await unwrap(
				gen.setConfigurationDefault({
					path: { id: projectId },
					body: { kind, type, configuration_id: configurationId }
				})
			)
		),

	removeDefault: (projectId: string, kind: DefaultKind, type: string) =>
		unwrapVoid(gen.deleteConfigurationDefault({ path: { id: projectId }, query: { kind, type } }))
};

// --- files -------------------------------------------------------------------

export const files = {
	/** Human uploads for tickets, run goals and ping answers. */
	upload: async (list: File[]): Promise<Attachment[]> => {
		const body = new FormData();
		for (const f of list) body.append('files', f);
		// The browser sets the multipart boundary; the SDK must not touch it.
		const r = await unwrap(gen.uploadAttachments({ body: body as never }));
		return many(r.attachments, map.toAttachment);
	},

	limits: async (): Promise<UploadLimits> =>
		map.toUploadLimits(await unwrap(gen.getAttachmentLimits())),

	/** The artifacts library: one page of the snapshots of every run the
	 *  caller sees, filtered and sorted by query (empties omitted); pass the
	 *  last page's next as cursor for the one after it. */
	snapshots: async (query: SnapshotQuery = {}): Promise<SnapshotPage> =>
		map.toSnapshotPage(await unwrap(gen.listSnapshots({ query: snapshotParams(query) }))),

	/** Attachments made of snapshots (sharing their bytes), unclaimed and the
	 *  caller's, in the order given: claimed by id like uploads. */
	fromSnapshots: async (ids: string[]): Promise<Attachment[]> => {
		const r = await unwrap(gen.attachSnapshots({ body: { snapshot_ids: ids } }));
		return many(r.attachments, map.toAttachment);
	},

	/** Direct links: the browser fetches these itself (img src, download). */
	attachmentUrl: (id: string, download = false) =>
		`/api/attachments/${id}${download ? '?download=1' : ''}`,
	snapshotUrl: (id: string, download = false) =>
		`/api/snapshots/${id}${download ? '?download=1' : ''}`,
	/** Everything on a run's Record, in one zip. */
	runZipUrl: (runId: string) => `/api/runs/${runId}/files.zip`
};

/** A library query as the wire's query string: lists comma-joined, empty
 *  values left out. */
function snapshotParams(q: SnapshotQuery): Wire.ListSnapshotsData['query'] {
	const out: Record<string, string | number> = {};
	for (const [k, v] of Object.entries(q) as [string, unknown][]) {
		const value = Array.isArray(v) ? v.join(',') : v;
		if (value !== undefined && value !== '' && value !== 0) out[k] = value as string | number;
	}
	return out;
}

// --- system ------------------------------------------------------------------

export const system = {
	kinds: async (): Promise<KindDescriptor[]> =>
		many(await unwrap(gen.listKinds()), map.toKindDescriptor),

	actions: async (): Promise<ActionSpec[]> =>
		many(await unwrap(gen.listActions()), map.toActionSpec),

	harnessOptions: async (): Promise<HarnessSpec[]> =>
		many(await unwrap(gen.listHarnessOptions()), map.toHarnessSpec),

	signals: async (): Promise<SignalSpec[]> =>
		many(await unwrap(gen.listSignals()), map.toSignalSpec),

	settings: async (): Promise<Settings> => map.toSettings(await unwrap(gen.getSettings())),

	saveSettings: async (s: Settings): Promise<Settings> =>
		map.toSettings(await unwrap(gen.updateSettings({ body: map.fromSettings(s) }))),

	/** The instance's provisioner: what every workshop's workspaces are built
	 *  on (secrets masked). */
	provisioner: async (): Promise<Integration> =>
		map.toIntegration(await unwrap(gen.getProvisioner())),

	/** Change it (admin); an empty field takes the deployment's value. */
	saveProvisioner: async (patch: IntegrationPatch): Promise<Integration> =>
		map.toIntegration(
			await unwrap(gen.updateProvisioner({ body: { name: patch.name ?? '', ...patch } }))
		),

	/** The sandbox runtimes a workshop may choose on it. */
	runtimeOffer: async (): Promise<RuntimeOffer> =>
		map.toRuntimeOffer(await unwrap(gen.getRuntimeOffer())),

	/** What saving a custom workspace document would say of it: its errors,
	 *  each naming the key and its line; none when it reads. Stores nothing. */
	checkCustomWorkspace: async (document: string): Promise<string[]> =>
		(await unwrap(gen.validateCustomWorkspace({ body: { document } }))).errors ?? [],

	/** Check it reaches its cluster (admin). */
	testProvisioner: async (): Promise<TestOutcome> =>
		toTestOutcome(await unwrap(gen.testProvisioner())),

	/** The instance's capacity caps (null = no cap). */
	limits: async (): Promise<Limits> => map.toLimits(await unwrap(gen.getLimits())),

	/** Set them (admin); they apply to the next run admission. */
	setLimits: async (l: Limits): Promise<Limits> =>
		map.toLimits(await unwrap(gen.setLimits({ body: map.fromLimits(l) }))),

	/** The operator's Grafana URL (admin); '' when not configured. */
	observability: async (): Promise<string> => (await unwrap(gen.getObservability())).grafana_url,

	channels: async (): Promise<ChannelEntry[]> =>
		many(await unwrap(gen.listChannels()), map.toChannelEntry),

	addChannel: async (kind: string, config: Record<string, string>): Promise<ChannelEntry> =>
		map.toChannelEntry(await unwrap(gen.addChannel({ body: { kind, ...config } }))),

	removeChannel: (id: string) => unwrapVoid(gen.deleteChannel({ path: { id } }))
};

/** Everything, grouped. Import the group you need — `api.runs.list()` reads
 *  better at a call site than a flat namespace of sixty functions. */
// Automations: how runs begin without a person. Validated by the server
// the way a firing would be, so a refusal names what the watcher could not
// run.
function automationBody(d: AutomationDraft): Wire.AutomationRequest {
	return {
		name: d.name,
		kind: d.kind,
		configuration_id: d.configurationId,
		enabled: d.enabled,
		...(d.query ? { query: d.query } : {}),
		...(d.schedule ? { schedule: d.schedule } : {}),
		...(d.ticketKey ? { ticket_key: d.ticketKey } : d.ticketId ? { ticket_id: d.ticketId } : {}),
		...(d.repo ? { repo: d.repo } : {})
	};
}

export const automations = {
	list: async (projectId: string): Promise<Automation[]> =>
		many(await unwrap(gen.listAutomations({ path: { id: projectId } })), map.toAutomation),

	create: async (projectId: string, d: AutomationDraft): Promise<Automation> =>
		map.toAutomation(
			await unwrap(gen.createAutomation({ path: { id: projectId }, body: automationBody(d) }))
		),

	/** Replaces the rule; the watcher's last poll, firing and error are kept. */
	update: async (projectId: string, id: string, d: AutomationDraft): Promise<Automation> =>
		map.toAutomation(
			await unwrap(
				gen.updateAutomation({ path: { id: projectId, aid: id }, body: automationBody(d) })
			)
		),

	/** The tickets and runs it created stay. */
	remove: (projectId: string, id: string) =>
		unwrapVoid(gen.deleteAutomation({ path: { id: projectId, aid: id } }))
};

// --- accounts ----------------------------------------------------------------
//
// Who is signed in (TODO 25). The browser's proof is a session cookie the
// engine sets on setup and login; the SDK sends it with every call.

export const auth = {
	/** Whether the instance still needs its first account, and how one may
	 *  sign in. The one call that needs no session. */
	status: async (): Promise<AuthStatus> => map.toAuthStatus(await unwrap(gen.getAuthStatus())),

	/** Claim a fresh instance: the first account, an admin, signed in at once. */
	setup: async (d: {
		handle: string;
		email: string;
		name: string;
		password: string;
	}): Promise<Me> =>
		map.toMe(
			await unwrap(
				gen.setupInstance({
					body: { handle: d.handle, email: d.email, name: d.name, password: d.password }
				})
			)
		),

	/** Sign in with a handle or an email and a password. */
	login: async (login: string, password: string): Promise<Me> =>
		map.toMe(await unwrap(gen.login({ body: { method: 'password', login, proof: password } }))),

	logout: () => unwrapVoid(gen.logout()),

	me: async (): Promise<Me> => map.toMe(await unwrap(gen.getMe())),

	/** Change one's own profile (absent fields keep their value). */
	updateMe: async (d: { handle?: string; email?: string; name?: string }): Promise<Me> =>
		map.toMe(await unwrap(gen.updateMe({ body: d }))),

	changePassword: (current: string, password: string) =>
		unwrapVoid(gen.changeMyPassword({ body: { current, password } })),

	tokens: async (): Promise<Token[]> => many(await unwrap(gen.listMyTokens()), map.toToken),

	/** What one of one's tokens did, newest first: its writes and its MCP
	 *  tool calls, refused or done (its last 200). */
	tokenCalls: async (id: string): Promise<TokenCall[]> =>
		many(await unwrap(gen.listMyTokenCalls({ path: { id } })), map.toTokenCall),

	/** Mint a token with what it may do; the secret is in the answer and
	 *  nowhere else. A limited token with no workshop chosen reaches every
	 *  workshop its actions apply to. */
	createToken: async (
		name: string,
		grant: TokenGrant
	): Promise<{ token: Token; secret: string }> => {
		const w = await unwrap(
			gen.createMyToken({
				body: {
					name,
					...(grant.full
						? { full_access: true }
						: {
								actions: grant.actions,
								...(grant.projectIds.length ? { project_ids: grant.projectIds } : {})
							})
				}
			})
		);
		return { token: map.toToken(w.token), secret: w.secret };
	},

	/** The actions a token can be limited to, with what each allows. */
	permissions: async (): Promise<Permission[]> =>
		many(await unwrap(gen.listPermissions()), map.toPermission),

	revokeToken: (id: string) => unwrapVoid(gen.deleteMyToken({ path: { id } })),

	// SSH keys (TODO 46): what the engine's SSH door lets one in with.
	sshKeys: async (): Promise<SshKey[]> => many(await unwrap(gen.listMySshKeys()), map.toSshKey),

	/** Register a public key from its .pub line. The name defaults to the
	 *  line's comment, then to the key's type. */
	addSshKey: async (publicKey: string, name?: string): Promise<SshKey> =>
		map.toSshKey(
			await unwrap(gen.addMySshKey({ body: { public_key: publicKey, name: name || undefined } }))
		),

	removeSshKey: (id: string) => unwrapVoid(gen.deleteMySshKey({ path: { id } })),

	// Passkeys (WebAuthn). A ceremony is a challenge the engine holds for two
	// minutes and that takes one finish; `options` is the JSON form of the
	// browser's options (core/webauthn decodes it), `credential` the JSON
	// form of what the browser answered.

	/** Begin a passkey sign-in. 503 when the instance has passkeys off. */
	passkeyChallenge: async (): Promise<{ ceremony: string; options: unknown }> =>
		await unwrap(gen.passkeyChallenge()),

	/** Finish a passkey sign-in: the session cookie is set, as by login. */
	passkeyLogin: async (ceremony: string, credential: unknown): Promise<Me> =>
		map.toMe(await unwrap(gen.passkeyLogin({ body: { ceremony, credential } }))),

	passkeys: async (): Promise<Passkey[]> => many(await unwrap(gen.listMyPasskeys()), map.toPasskey),

	/** Begin registering a passkey on one's account. */
	passkeyRegistration: async (): Promise<{ ceremony: string; options: unknown }> =>
		await unwrap(gen.passkeyRegistration()),

	addPasskey: async (ceremony: string, label: string, credential: unknown): Promise<Passkey> =>
		map.toPasskey(await unwrap(gen.addMyPasskey({ body: { ceremony, label, credential } }))),

	renamePasskey: async (id: string, label: string): Promise<Passkey> =>
		map.toPasskey(await unwrap(gen.renameMyPasskey({ path: { id }, body: { label } }))),

	/** A 400 when it is the account's last way to sign in. */
	removePasskey: (id: string) => unwrapVoid(gen.deleteMyPasskey({ path: { id } })),

	// The terminal client's sign-in (`apothecary login`): the browser sees
	// the waiting sign-in by the code the terminal printed, and answers it.
	// An unknown or expired code is a 404 (ApiError.status).

	/** A sign-in waiting for approval; the code in any case, dash or not. */
	cliLogin: async (code: string): Promise<CliLogin> =>
		map.toCliLogin(await unwrap(gen.getCliLogin({ path: { code } }))),

	/** Sign the terminal in as oneself: it collects a token on its next poll. */
	approveCliLogin: (code: string) => unwrapVoid(gen.approveCliLogin({ path: { code } })),

	/** Refuse it: the terminal stays signed out. */
	denyCliLogin: (code: string) => unwrapVoid(gen.denyCliLogin({ path: { code } }))
};

/** Accounts, for the instance admin. */
export const users = {
	list: async (): Promise<User[]> => many(await unwrap(gen.listUsers()), map.toUser),

	create: async (d: {
		handle: string;
		email: string;
		name: string;
		password: string;
		role: UserRole;
	}): Promise<User> =>
		map.toUser(
			await unwrap(
				gen.createUser({
					body: {
						handle: d.handle,
						email: d.email,
						name: d.name,
						password: d.password,
						role: d.role
					}
				})
			)
		),

	/** Change an account: profile fields, its role, whether it is disabled.
	 *  Demoting or disabling the last admin is a 400. */
	update: async (
		id: string,
		d: { handle?: string; email?: string; name?: string; role?: UserRole; disabled?: boolean }
	): Promise<User> => map.toUser(await unwrap(gen.updateUser({ path: { id }, body: d }))),

	resetPassword: (id: string, password: string) =>
		unwrapVoid(gen.resetUserPassword({ path: { id }, body: { password } }))
};

// --- skills -------------------------------------------------------------------

export const skills = {
	list: async (): Promise<Skill[]> => many(await unwrap(gen.listSkills()), map.toSkill),

	/** One skill with its file contents. */
	get: async (id: string): Promise<SkillDetail> =>
		map.toSkillDetail(await unwrap(gen.getSkill({ path: { id } }))),

	create: async (draft: SkillDraft): Promise<Skill> =>
		map.toSkill(await unwrap(gen.createSkill({ body: skillBody(draft) }))),

	/** Replace the folder. Every skillset listing the skill gets a new
	 *  version if its content changed. */
	update: async (id: string, draft: SkillDraft): Promise<Skill> =>
		map.toSkill(await unwrap(gen.updateSkill({ path: { id }, body: skillBody(draft) }))),

	remove: (id: string) => unwrapVoid(gen.deleteSkill({ path: { id } })),

	/** Re-download an imported skill. */
	refresh: async (id: string): Promise<Skill> =>
		map.toSkill(await unwrap(gen.refreshSkill({ path: { id } }))),

	/** Import a skill or a folder of skills from a public URL. */
	import: async (url: string, path?: string): Promise<SkillImportResult> =>
		map.toSkillImportResult(
			await unwrap(gen.importSkills({ body: { url, ...(path ? { path } : {}) } }))
		)
};

export const skillsets = {
	list: async (): Promise<Skillset[]> => many(await unwrap(gen.listSkillsets()), map.toSkillset),

	get: async (id: string): Promise<Skillset> =>
		map.toSkillset(await unwrap(gen.getSkillset({ path: { id } }))),

	create: async (draft: SkillsetDraft): Promise<Skillset> =>
		map.toSkillset(await unwrap(gen.createSkillset({ body: skillsetBody(draft) }))),

	update: async (id: string, draft: SkillsetDraft): Promise<Skillset> =>
		map.toSkillset(await unwrap(gen.updateSkillset({ path: { id }, body: skillsetBody(draft) }))),

	remove: (id: string) => unwrapVoid(gen.deleteSkillset({ path: { id } })),

	/** Newest first. */
	versions: async (id: string): Promise<SkillsetVersion[]> =>
		many(await unwrap(gen.listSkillsetVersions({ path: { id } })), map.toSkillsetVersion),

	/** One version; seq 0 = the latest. */
	version: async (id: string, seq: number): Promise<SkillsetVersion> =>
		map.toSkillsetVersion(await unwrap(gen.getSkillsetVersion({ path: { id, seq: String(seq) } }))),

	/** Re-download an imported skillset's folder and reconcile its members. */
	refresh: async (id: string): Promise<SkillsetRefresh> =>
		map.toSkillsetRefresh(await unwrap(gen.refreshSkillset({ path: { id } })))
};

const measureBody = (m: MeasureRef): Wire.AnalyticsMeasure =>
	m.agg ? { field: m.field, agg: m.agg } : { field: m.field };

const filterBody = (f: AnalyticsFilter): Wire.AnalyticsFilter => ({
	field: f.field,
	op: f.op,
	values: f.values
});

const timeBody = (t: TimeRange): Wire.AnalyticsTimeRange => ({
	...(t.from ? { from: t.from } : {}),
	...(t.to ? { to: t.to } : {}),
	...(t.bucket ? { bucket: t.bucket } : {})
});

const queryBody = (q: AnalyticsQuery): Wire.AnalyticsQuery => ({
	grain: q.grain,
	measures: q.measures.map(measureBody),
	group_by: q.groupBy,
	filters: q.filters.map(filterBody),
	time: timeBody(q.time),
	...(q.order ? { order: { by: q.order.by, desc: q.order.desc } } : {}),
	...(q.limit ? { limit: q.limit } : {}),
	...(q.score
		? {
				score: {
					scorecard: q.score.scorecard,
					...(q.score.baseline?.length ? { baseline: q.score.baseline } : {})
				}
			}
		: {})
});

const dashboardBody = (d: DashboardDraft, assisted?: boolean): Wire.DashboardBody => ({
	...(assisted ? { assisted } : {}),
	name: d.name,
	filters: d.filters,
	panels: d.panels.map((p) => ({
		id: p.id,
		title: p.title,
		query: queryBody(p.query),
		viz: p.viz,
		width: p.width
	}))
});

const scorecardBody = (s: ScorecardDraft): Wire.ScorecardBody => ({
	name: s.name,
	terms: s.terms.map((t) => ({
		measure: measureBody(t.measure),
		direction: t.direction,
		weight: t.weight
	}))
});

/** The user's own run analytics: the catalog of what can be asked, the
 *  queries, and the dashboards and scorecards built from them. Built-ins come
 *  first in each list and are read-only (409 on update or delete). */
export const analytics = {
	catalog: async (): Promise<Catalog> => map.toCatalog(await unwrap(gen.getAnalyticsCatalog())),

	/** Run one query. 400 names the invalid token; 422 when it took too long. */
	query: async (q: AnalyticsQuery): Promise<AnalyticsResult> =>
		map.toAnalyticsResult(await unwrap(gen.queryAnalytics({ body: queryBody(q) }))),

	/** The distinct values of one dimension (up to 200), labelled. */
	values: async (grain: Grain, field: string, time: TimeRange = {}): Promise<AnalyticsValue[]> =>
		many(
			await unwrap(gen.analyticsValues({ body: { grain, field, time: timeBody(time) } })),
			map.toAnalyticsValue
		),

	/** The runs behind an aggregate (newest first, up to 200). Dimension
	 *  filters only: a time bucket is a range, not a filter. */
	drill: async (
		grain: Grain,
		filters: AnalyticsFilter[],
		time: TimeRange = {}
	): Promise<DrillRun[]> =>
		many(
			await unwrap(
				gen.drillAnalytics({
					body: { grain, filters: filters.map(filterBody), time: timeBody(time) }
				})
			),
			map.toDrillRun
		),

	dashboards: {
		list: async (): Promise<Dashboard[]> =>
			many(await unwrap(gen.listDashboards()), map.toDashboard),

		get: async (id: string): Promise<Dashboard> =>
			map.toDashboard(await unwrap(gen.getDashboard({ path: { id } }))),

		/** `assisted`: the save holds the assistant's fill. */
		create: async (d: DashboardDraft, assisted?: boolean): Promise<Dashboard> =>
			map.toDashboard(await unwrap(gen.createDashboard({ body: dashboardBody(d, assisted) }))),

		update: async (id: string, d: DashboardDraft, assisted?: boolean): Promise<Dashboard> =>
			map.toDashboard(
				await unwrap(gen.updateDashboard({ path: { id }, body: dashboardBody(d, assisted) }))
			),

		remove: (id: string) => unwrapVoid(gen.deleteDashboard({ path: { id } })),

		/** Its saved versions, newest first; none on a built-in. */
		versions: async (id: string): Promise<DashboardVersionSummary[]> =>
			many(
				await unwrap(gen.listDashboardVersions({ path: { id } })),
				map.toDashboardVersionSummary
			),

		version: async (id: string, seq: number): Promise<DashboardVersion> =>
			map.toDashboardVersion(
				await unwrap(gen.getDashboardVersion({ path: { id, seq: String(seq) } }))
			),

		/** Saves version `seq`'s content as a new version. */
		restore: async (id: string, seq: number): Promise<Dashboard> =>
			map.toDashboard(await unwrap(gen.restoreDashboardVersion({ path: { id, seq: String(seq) } })))
	},

	scorecards: {
		list: async (): Promise<Scorecard[]> =>
			many(await unwrap(gen.listScorecards()), map.toScorecard),

		get: async (id: string): Promise<Scorecard> =>
			map.toScorecard(await unwrap(gen.getScorecard({ path: { id } }))),

		create: async (s: ScorecardDraft): Promise<Scorecard> =>
			map.toScorecard(await unwrap(gen.createScorecard({ body: scorecardBody(s) }))),

		update: async (id: string, s: ScorecardDraft): Promise<Scorecard> =>
			map.toScorecard(await unwrap(gen.updateScorecard({ path: { id }, body: scorecardBody(s) }))),

		remove: (id: string) => unwrapVoid(gen.deleteScorecard({ path: { id } }))
	}
};

/** The war room: every sandbox one has in flight, across one's workshops. */
export const swarm = {
	get: async (): Promise<Swarm> => map.toSwarm(await unwrap(gen.getSwarm()))
};

export const api = {
	runs,
	workspace,
	egress,
	pings,
	configurations,
	tickets,
	projects,
	views,
	integrations,
	credentials,
	customProviders,
	flows,
	automations,
	files,
	system,
	auth,
	users,
	ask,
	assistant,
	skills,
	skillsets,
	analytics,
	notices,
	swarm
};
