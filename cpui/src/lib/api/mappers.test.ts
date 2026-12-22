import { describe, expect, it } from 'vitest';
import type * as Wire from './generated/types.gen';
import * as map from './mappers';

/** A wire value with only the fields a test is about: what a partial or older
 *  engine answer looks like to the mapper. */
const wire = <T>(v: object) => v as T;

const AT = '2026-10-31T12:00:00Z';

const aRunView = (over: object = {}) =>
	wire<Wire.RunView>({
		run_id: 'r1',
		state: 'running',
		ticket_title: 'Title',
		flow_name: 'builder',
		flow_hash: 'abc',
		created_at: AT,
		updated_at: AT,
		facts: aFacts(),
		...over
	});

const aFacts = (over: object = {}) =>
	wire<Wire.Facts>({
		last_ts: AT,
		queued_ms: 1,
		provisioning_ms: 2,
		active_ms: 30,
		waiting_human_ms: 400,
		held_ms: 5000,
		paused_ms: 60000,
		cost_usd: 0.5,
		turns: 7,
		attempts: 2,
		...over
	});

const aPingView = (over: object = {}) =>
	wire<Wire.PingView>({
		ping_id: 'p1',
		run_id: 'r1',
		type: 'gate',
		status: 'pending',
		question: 'Sure?',
		raised_at: AT,
		...over
	});

describe('runs', () => {
	it('gives every field the name this app thinks in', () => {
		const run = map.toRun(
			aRunView({
				current_stage: 'build',
				project_id: 'p',
				ticket_id: 't',
				ticket_key: 'K-1',
				ticket_url: 'https://t.test',
				run_goal: 'goal',
				branch: 'b',
				source_branch: 'main',
				mr_url: 'https://mr.test',
				env_id: 'e',
				env_status: 'running',
				env_dirty: true,
				pause_reason: 'budget',
				pause_note: 'budget exceeded: cost 1.20 USD > max 1.00',
				provision_failed: true,
				capacity_wait: '0/3 nodes are available: 3 Insufficient cpu.',
				capacity_wait_since: AT,
				env_destroy_error: 'delete pod: exit -1',
				archived_at: AT,
				idle: true,
				phase: 'w',
				phase_subject: 'sub',
				params: { a: '1' },
				started_by: 'me'
			})
		);
		expect(run).toMatchObject({
			id: 'r1',
			state: 'running',
			title: 'Title',
			flowName: 'builder',
			flowHash: 'abc',
			currentStage: 'build',
			projectId: 'p',
			ticketId: 't',
			ticketKey: 'K-1',
			ticketUrl: 'https://t.test',
			goal: 'goal',
			branch: 'b',
			sourceBranch: 'main',
			mrUrl: 'https://mr.test',
			envId: 'e',
			envStatus: 'running',
			envDirty: true,
			pause: { reason: 'budget', note: 'budget exceeded: cost 1.20 USD > max 1.00' },
			provisionFailed: true,
			capacityWait: { message: '0/3 nodes are available: 3 Insufficient cpu.', since: AT },
			envDestroyError: 'delete pod: exit -1',
			archivedAt: AT,
			idle: true,
			phase: 'w',
			phaseSubject: 'sub',
			params: { a: '1' },
			startedBy: 'me',
			createdAt: AT,
			updatedAt: AT
		});
	});

	it('turns absent into the empty value no component has to ask about', () => {
		expect(map.toRun(aRunView())).toMatchObject({
			mrs: [],
			checkouts: [],
			idle: false,
			envDirty: false,
			pause: undefined,
			provisionFailed: false,
			capacityWait: undefined,
			envDestroyError: undefined,
			archivedAt: undefined,
			phase: undefined,
			phaseSubject: undefined,
			params: undefined,
			startedBy: undefined,
			skillsets: undefined,
			hold: undefined,
			adopted: undefined
		});
	});

	it.each(['mrs', 'checkouts', 'skillsets'])('reads a null %s as empty', (key) => {
		const run = map.toRun(aRunView({ [key]: null }));
		expect(run[key as 'mrs'] ?? []).toEqual([]);
	});

	it('reads no skillsets for an empty list', () => {
		expect(map.toRun(aRunView({ skillsets: [] })).skillsets).toBeUndefined();
	});

	it.each([
		'pending',
		'provisioning',
		'running',
		'waiting_on_human',
		'in_review',
		'paused',
		'completed',
		'abandoned',
		'failed'
	])('keeps the state %s', (state) => {
		expect(map.toRun(aRunView({ state })).state).toBe(state);
	});

	it('no longer reads archived as a state: archiving is a flag beside the outcome', () => {
		expect(map.toRun(aRunView({ state: 'archived' })).state).toBe('pending');
	});

	it('sums the six time buckets into wall time and keeps the open attempts', () => {
		const run = map.toRun(
			aRunView({
				facts: aFacts({
					ended_at: AT,
					open: {
						build: { attempt: 3, started_at: AT, outcome: 'paused', stage_id: 'build' }
					}
				})
			})
		);
		expect(run.facts).toEqual({
			costUsd: 0.5,
			turns: 7,
			wallMs: 65433,
			attempts: 2,
			endedAt: AT,
			open: { build: { attempt: 3, startedAt: AT, outcome: 'paused' } }
		});
	});

	it('reads a run with no open attempt and no end', () => {
		expect(map.toRun(aRunView()).facts).toMatchObject({ endedAt: undefined, open: {} });
	});

	it('falls back visibly on a state it does not know', () => {
		expect(map.toRun(aRunView({ state: 'teleporting' })).state).toBe('pending');
	});

	it('reads the nested things a run carries', () => {
		const run = map.toRun(
			aRunView({
				mrs: [{ repo: 'a', branch: 'b', target: 'c', url: 'u', iid: 3 }],
				adopted: { repo: 'r', iid: 1, url: 'u', author: 'a', title: 't' },
				checkouts: [{ name: 'n', dir: 'd', url: 'u', branch: 'b', source: 's' }],
				skillsets: [{ id: 's', name: 'n', seq: 2, hash: 'h' }],
				hold: { stage_id: 'st', user_id: '', since: AT }
			})
		);
		expect(run.mrs).toEqual([{ repo: 'a', branch: 'b', target: 'c', url: 'u', iid: 3 }]);
		expect(run.adopted).toEqual({ repo: 'r', iid: 1, url: 'u', author: 'a', title: 't' });
		expect(run.checkouts[0].primary).toBe(false);
		expect(run.skillsets).toEqual([{ id: 's', name: 'n', seq: 2, hash: 'h' }]);
		expect(run.hold).toEqual({
			stageId: 'st',
			userId: undefined,
			since: AT,
			turns: 0,
			messages: 0,
			costUsd: 0
		});
	});

	it('reads a run’s detail, null events as none', () => {
		const d = map.toRunDetail(wire<Wire.RunDetail>({ run: aRunView(), events: null }));
		expect(d.run.id).toBe('r1');
		expect(d.events).toEqual([]);
	});

	it('reads an event, a null payload as empty', () => {
		const e = map.toRunEvent(
			wire<Wire.Event>({ run_id: 'r', seq: 2, ts: AT, type: 'x', payload: null })
		);
		expect(e).toEqual({ runId: 'r', seq: 2, ts: AT, type: 'x', payload: {} });
	});

	it('reads a phase, narrowing what it does not know', () => {
		const ph = map.toRunPhase(
			wire<Wire.PhaseInfo>({ id: 'w', signal: 's', kind: 'mystery', start: 'whenever' })
		);
		expect(ph).toMatchObject({
			kind: 'watcher',
			start: 'auto',
			runs: {},
			total: 0,
			holds: [],
			live: undefined
		});
	});

	it('reads a phase’s live run and what holds for it', () => {
		const ph = map.toRunPhase(
			wire<Wire.PhaseInfo>({
				id: 'o',
				signal: 's',
				kind: 'outcome',
				start: 'confirm',
				then: 'abort',
				quiet_for_s: 30,
				max: 2,
				runs: { a: 1 },
				total: 1,
				live: { subject: '', parked_at: 'gate' },
				holds: [{ subject: 's', key: 'k', why: 'w', observed_at: AT }]
			})
		);
		expect(ph).toMatchObject({
			kind: 'outcome',
			start: 'confirm',
			then: 'abort',
			quietForS: 30,
			max: 2,
			runs: { a: 1 },
			total: 1,
			live: { subject: undefined, parkedAt: 'gate' },
			holds: [{ subject: 's', key: 'k', why: 'w', seen: false, observedAt: AT }]
		});
	});

	it('reads a resource sample', () => {
		expect(
			map.toResourceSample({
				at: AT,
				cpu_perc: 1,
				cpus: 2,
				mem_used: 3,
				mem_limit: 4,
				net_rx: 5,
				net_tx: 6,
				pids: 7,
				oom_kills: 8
			})
		).toEqual({
			at: AT,
			cpuPerc: 1,
			cpus: 2,
			memUsed: 3,
			memLimit: 4,
			netRx: 5,
			netTx: 6,
			pids: 7,
			oomKills: 8
		});
	});

	it('reads a sample from an engine without OOM counts as none', () => {
		expect(
			map.toResourceSample(
				wire<Wire.ResourceSample>({ at: AT, cpu_perc: 0, cpus: 0, mem_used: 0, mem_limit: 0 })
			).oomKills
		).toBe(0);
	});

	it('reads a run’s ports', () => {
		expect(
			map.toRunPorts(
				wire<Wire.RunPorts>({
					ports: [
						{ port: 80, url: 'u' },
						{ port: 82, url: 'v', process: 'node', service: '' }
					],
					observed: [{ port: 81, process: 'p', service: 's' }],
					links: true
				})
			)
		).toEqual({
			exposed: [
				{ port: 80, url: 'u', process: undefined, service: undefined },
				{ port: 82, url: 'v', process: 'node', service: undefined }
			],
			observed: [{ port: 81, process: 'p', service: 's' }],
			links: true
		});
		expect(map.toRunPorts(wire<Wire.RunPorts>({}))).toEqual({
			exposed: [],
			observed: [],
			links: false
		});
	});

	it('reads what lets one in over SSH, blanks as absent', () => {
		const ssh = map.toRunSsh(
			wire<Wire.RunSsh>({
				enabled: false,
				reason: 'no key',
				host: '',
				extensions: [],
				host_key: 'k',
				vscode_url: 'v',
				setup: '',
				keys: 0
			})
		);
		expect(ssh).toMatchObject({
			enabled: false,
			reason: 'no key',
			host: undefined,
			extensions: undefined,
			hostKey: 'k',
			vscodeUrl: 'v',
			setup: undefined,
			keys: 0
		});
		expect(
			map.toRunSsh(wire<Wire.RunSsh>({ enabled: true, setup: 'apothecary ssh-config' })).setup
		).toBe('apothecary ssh-config');
		expect(
			map.toRunSsh(wire<Wire.RunSsh>({ enabled: true, extensions: ['a'] })).extensions
		).toEqual(['a']);
	});
});

describe('the Ask pane', () => {
	it.each([
		['answer', 'answer'],
		['question', 'question'],
		['anything', 'question']
	])('reads the role %s as %s', (role, out) => {
		expect(map.toAskMessage(wire<Wire.Message>({ role })).role).toBe(out);
	});

	it('reads a message, blanks as absent and costs as zero', () => {
		expect(
			map.toAskMessage(
				wire<Wire.Message>({
					seq: 1,
					thread_id: 's1',
					id: 'm',
					role: 'answer',
					text: 't',
					at: AT,
					user_id: ''
				})
			)
		).toEqual({
			seq: 1,
			sessionId: 's1',
			id: 'm',
			role: 'answer',
			text: 't',
			userId: undefined,
			model: undefined,
			costUsd: 0,
			turns: 0,
			error: undefined,
			attachmentIds: [],
			at: AT
		});
	});

	it('reads a question’s files, null as none', () => {
		expect(map.toAskMessage(wire<Wire.Message>({ attachment_ids: ['a1'] })).attachmentIds).toEqual([
			'a1'
		]);
		expect(
			map.toAskMessage(wire<Wire.Message>({ attachment_ids: null as unknown as string[] }))
				.attachmentIds
		).toEqual([]);
	});

	it('reads a message without its thread as of no session', () => {
		expect(map.toAskMessage(wire<Wire.Message>({ seq: 1 })).sessionId).toBe('');
	});

	it('reads the pane, null lists as none', () => {
		expect(
			map.toAskState(
				wire<Wire.AskState>({ enabled: true, models: null, threads: null, messages: null })
			)
		).toEqual({
			enabled: true,
			reason: undefined,
			harness: undefined,
			models: [],
			sessions: [],
			messages: []
		});
	});

	it('reads each thread as a session, blanks as absent', () => {
		expect(
			map.toAskState(
				wire<Wire.AskState>({
					enabled: true,
					threads: [
						{
							id: 's1',
							session_id: 'h1',
							model: 'acme/one',
							busy: true,
							created_at: AT,
							updated_at: AT
						},
						wire<Wire.ThreadState>({ id: 's2', session_id: '', model: '', created_at: AT })
					]
				})
			).sessions
		).toEqual([
			{ id: 's1', harnessSession: 'h1', model: 'acme/one', busy: true, createdAt: AT },
			{ id: 's2', harnessSession: undefined, model: undefined, busy: false, createdAt: AT }
		]);
	});
});

describe('merge requests', () => {
	const info = {
		ref: { IID: 5, URL: 'u' },
		title: 't',
		author: 'a',
		source: 's',
		target: 'main'
	};

	it('reads a merge request, its ref unwrapped', () => {
		expect(map.toOpenMergeRequest(wire<Wire.MrInfo>(info))).toEqual({
			iid: 5,
			url: 'u',
			title: 't',
			author: 'a',
			source: 's',
			target: 'main',
			draft: false,
			fork: false,
			body: '',
			state: 'open'
		});
	});

	it('reads what a merge request is no longer', () => {
		for (const state of ['merged', 'closed'] as const)
			expect(map.toOpenMergeRequest(wire<Wire.MrInfo>({ ...info, state })).state).toBe(state);
	});

	it('reads a row with nothing else known', () => {
		expect(map.toMergeRequestRow(wire<Wire.MrRow>({ mr: info }))).toMatchObject({
			mr: { body: '' },
			stackedOn: undefined,
			run: undefined,
			runs: 0
		});
	});

	it('reads a row’s run and what it stacks on', () => {
		const row = map.toMergeRequestRow(
			wire<Wire.MrRow>({
				mr: { ...info, body: 'why' },
				runs: 2,
				stacked_on: { iid: 1, url: 'u', title: 't', branch: 'b' },
				run: { id: 'r', state: 'failed', archived: true, flow: 'f', created_at: AT }
			})
		);
		expect(row).toMatchObject({
			mr: { body: 'why' },
			runs: 2,
			stackedOn: { iid: 1, branch: 'b' },
			run: { id: 'r', state: 'failed', archived: true, flow: 'f', createdAt: AT }
		});
	});

	it('reads a live status: the comment time as a date, checks narrowed', () => {
		const live = map.toMergeRequestLive(
			wire<Wire.MrLive>({
				repo: 'r',
				branch: 'b',
				url: 'u',
				state: 'open',
				mergeable: 'yes',
				pending_threads: 1,
				last_comment_at: AT,
				head_sha: 'sha',
				checks: {
					head: 'h',
					state: 'success',
					items: [
						{ name: 'a', state: 'failure', url: '' },
						{ name: 'b', state: 'weird', url: 'u' }
					]
				},
				approval: { approved: true }
			})
		);
		expect(live.lastCommentAt).toEqual(new Date(AT));
		expect(live.headSha).toBe('sha');
		expect(live.checks).toEqual({
			head: 'h',
			state: 'success',
			items: [
				{ name: 'a', state: 'failure', url: undefined },
				{ name: 'b', state: '', url: 'u' }
			]
		});
		expect(live.approval).toEqual({ approved: true, by: [] });
	});

	it('reads a bare live status', () => {
		expect(map.toMergeRequestLive(wire<Wire.MrLive>({ repo: 'r' }))).toMatchObject({
			target: undefined,
			lastCommentAt: undefined,
			mergeableNow: false,
			draft: false,
			checks: undefined,
			approval: undefined,
			stackedOn: undefined,
			error: undefined
		});
	});
});

describe('services', () => {
	it('reads a service, narrowing its state and who started it', () => {
		const s = map.toServiceStatus(
			wire<Wire.ServiceInfo>({
				name: 'web',
				state: 'melting',
				healthy: false,
				by: 'robot',
				exit_code: 0,
				ports: [
					{ port: 80, label: '', path: '/x', address: 'a', url: '' },
					{ port: 5432, protocol: 'tcp', address: 'localhost:5432' }
				]
			})
		);
		expect(s).toMatchObject({
			name: 'web',
			state: 'unknown',
			by: undefined,
			exitCode: 0,
			ports: [
				{ port: 80, label: undefined, path: '/x', protocol: 'http', address: 'a', url: undefined },
				{ port: 5432, protocol: 'tcp', address: 'localhost:5432' }
			]
		});
	});

	it.each(['stage', 'human'])('keeps who started it: %s', (by) => {
		expect(map.toServiceStatus(wire<Wire.ServiceInfo>({ by })).by).toBe(by);
	});

	it('reads the list, null as none', () => {
		expect(
			map.toRunServices(wire<Wire.RunServices>({ workspace: true, error: '', services: null }))
		).toEqual({ workspace: true, error: undefined, services: [] });
	});
});

describe('pings', () => {
	it('reads a ping, absent lists empty', () => {
		expect(map.toPing(aPingView())).toMatchObject({
			id: 'p1',
			runId: 'r1',
			type: 'gate',
			status: 'pending',
			question: 'Sure?',
			files: [],
			fileTypes: {},
			answerKind: 'yes_no',
			choices: [],
			endsPhase: false,
			answerAttachmentIds: [],
			review: [],
			form: undefined,
			content: undefined,
			curated: undefined,
			raisedAt: AT
		});
	});

	it.each<[object, object]>([
		[{ type: 'mystery' }, { type: 'clarification', answerKind: 'form' }],
		[{ status: 'mystery' }, { status: 'pending' }],
		[{ type: 'clarification', answer_kind: 'yes_no' }, { answerKind: 'yes_no' }],
		[{ ref: 'build#3/decision#1' }, { ref: 'build#3/decision#1' }],
		[{ ref: '' }, { ref: undefined }],
		[{ payload_ref: 'a.md' }, { primaryRef: 'a.md' }],
		[{ phase: '' }, { phase: undefined }],
		[{ ends_phase: true }, { endsPhase: true }],
		[
			{ type: 'impasse', answer_kind: 'choice', choices: [{ id: 'skip', note_required: true }] },
			{ type: 'impasse', answerKind: 'choice', choices: [{ id: 'skip', noteRequired: true }] }
		]
	])('narrows %j', (over, out) => {
		expect(map.toPing(aPingView(over))).toMatchObject(out);
	});

	it('reads what an answer carried', () => {
		const p = map.toPing(
			aPingView({
				answer: 'accept',
				feedback: 'f',
				content: { a: 1 },
				answer_attachment_ids: ['x'],
				review: [{ path: 'a.md', body: 'b', start_line: 2 }],
				curated: { 'r.yaml': { items: [{ item: 'notes/0', keep: false }] } },
				answered_at: AT
			})
		);
		expect(p).toMatchObject({
			answer: 'accept',
			feedback: 'f',
			content: { a: 1 },
			answerAttachmentIds: ['x'],
			review: [{ path: 'a.md', body: 'b', startLine: 2 }],
			answeredAt: AT
		});
		expect(p.curated?.['r.yaml'].items[0].keep).toBe(false);
	});

	it('sends a curation with only what the person decided', () => {
		expect(
			map.fromCuration({
				items: [
					{ item: 'a', keep: true },
					{ item: 'b', keep: false, body: 'new', resolve: false }
				]
			})
		).toEqual({
			items: [
				{ item: 'a', keep: true },
				{ item: 'b', keep: false, body: 'new', resolve: false }
			]
		});
		expect(map.fromCuration({ items: [] })).toEqual({ items: [] });
	});

	it.each<[string, Parameters<typeof map.fromReviewComment>[0], object]>([
		['a whole file', { path: 'a', body: 'b', attachmentIds: [] }, { path: 'a', body: 'b' }],
		[
			'one line',
			{ path: 'a', body: 'b', startLine: 3, attachmentIds: [] },
			{ path: 'a', body: 'b', start_line: 3, end_line: 3 }
		],
		[
			'a stretch, with all it can say',
			{
				path: 'a',
				body: 'b',
				startLine: 3,
				endLine: 7,
				heading: 'H',
				quote: 'q',
				attachmentIds: ['x']
			},
			{
				path: 'a',
				body: 'b',
				start_line: 3,
				end_line: 7,
				heading: 'H',
				quote: 'q',
				attachment_ids: ['x']
			}
		]
	])('sends a comment on %s', (_, comment, out) => {
		expect(map.fromReviewComment(comment)).toEqual(out);
	});

	it('reads a ping’s files', () => {
		expect(
			map.toPingPayload(
				wire<Wire.PingFiles>({
					link: 'l',
					files: [
						{ path: 'a', captured: true, snapshot_id: 's', mime: 'm', size: 1, type: '' },
						{ path: 'b', captured: false, type: 'review_threads' }
					]
				})
			)
		).toEqual({
			link: 'l',
			files: [
				{ path: 'a', captured: true, snapshotId: 's', mime: 'm', size: 1, type: undefined },
				{
					path: 'b',
					captured: false,
					snapshotId: undefined,
					mime: undefined,
					size: undefined,
					type: 'review_threads'
				}
			]
		});
		expect(map.toPingPayload(wire<Wire.PingFiles>({ files: null })).files).toEqual([]);
	});

	it('reads a review document', () => {
		const view = map.toCurationView(
			wire<Wire.CurationView>({
				documents: [
					{
						path: 'r.yaml',
						type: 'review_threads',
						captured: true,
						error: '',
						review: {
							summary: 'from an older server',
							notes: [{ path: 'a', line: 1, kind: 'nit', body: 'b', rationale: '', evidence: 'e' }],
							replies: [{ thread: 't', body: 'b' }]
						}
					}
				]
			})
		);
		expect(view.documents[0]).toEqual({
			path: 'r.yaml',
			type: 'review_threads',
			captured: true,
			error: undefined,
			replies: undefined,
			review: {
				notes: [
					{
						path: 'a',
						line: 1,
						kind: 'nit',
						body: 'b',
						rationale: undefined,
						evidence: 'e',
						example: undefined
					}
				],
				replies: [{ thread: 't', body: 'b', resolve: false, rationale: undefined }]
			}
		});
		expect(view.threads).toBeUndefined();
	});

	it('reads a round’s replies and the threads beside them', () => {
		const view = map.toCurationView(
			wire<Wire.CurationView>({
				documents: [
					{
						path: 'r.yaml',
						type: 'review_replies',
						captured: false,
						error: 'gone',
						replies: [{ thread: 't', did: 'fixed', reply: 'r', resolve: true, evidence: 'e' }]
					}
				],
				threads: {
					merge_request: 'mr',
					threads: [
						{
							id: 't',
							path: 'a',
							line: 2,
							resolved: false,
							ours: true,
							comments: [
								{ id: 'c', author: 'a', ours: true, new: false, body: 'b', did: 'fixed' },
								{ id: 'd', author: 'b', body: 'c' }
							]
						}
					],
					dropped: [{ path: 'a', line: 1, kind: 'nit', body: 'b' }]
				}
			})
		);
		expect(view.documents[0].error).toBe('gone');
		expect(view.documents[0].replies).toEqual([
			{
				thread: 't',
				did: 'fixed',
				reply: 'r',
				resolve: true,
				rationale: undefined,
				evidence: 'e'
			}
		]);
		expect(view.threads?.mergeRequest).toBe('mr');
		expect(view.threads?.threads[0].comments.map((c) => [c.ours, c.new])).toEqual([
			[true, false],
			[false, false]
		]);
		expect(view.threads?.dropped).toHaveLength(1);
	});

	it('reads no documents as none', () => {
		expect(map.toCurationView(wire<Wire.CurationView>({ documents: null })).documents).toEqual([]);
	});
});

describe('tickets', () => {
	const row: Wire.TicketRow = {
		key: 'PROJ-7',
		remote_id: '10007',
		title: 'Bad invoice',
		body: 'It rounds wrong.',
		url: 'https://jira.test/browse/PROJ-7',
		status: 'In Review',
		status_id: '3',
		done: false,
		type: 'Bug',
		type_id: '1',
		change_type: 'fix',
		labels: ['ui'],
		assignee: 'ann',
		updated_at: AT,
		ticket_id: 't1',
		base_branch: 'fix/invoice',
		active_run_id: 'r1'
	};
	const domainRow = {
		key: 'PROJ-7',
		remoteId: '10007',
		title: 'Bad invoice',
		body: 'It rounds wrong.',
		url: 'https://jira.test/browse/PROJ-7',
		status: 'In Review',
		statusId: '3',
		done: false,
		type: 'Bug',
		typeId: '1',
		changeType: 'fix',
		labels: ['ui'],
		assignee: 'ann',
		updatedAt: AT,
		ticketId: 't1',
		baseBranch: 'fix/invoice',
		activeRunId: 'r1'
	};

	it('reads a live row in this app’s words', () => {
		expect(map.toTicketRow(row)).toEqual(domainRow);
	});

	it('reads a sparse row, with no record, as empty fields', () => {
		expect(map.toTicketRow(wire<Wire.TicketRow>({ key: 'K', labels: null }))).toEqual({
			key: 'K',
			remoteId: '',
			title: '',
			body: '',
			url: '',
			status: '',
			statusId: '',
			done: false,
			type: '',
			typeId: '',
			changeType: 'feat',
			labels: [],
			assignee: '',
			updatedAt: undefined,
			ticketId: '',
			baseBranch: '',
			activeRunId: ''
		});
	});

	it('reads a page, the last one with no next, its warnings never null', () => {
		const warning = { filter: 'assignee', reason: 'the internal tracker has no assignee' };
		expect(map.toTicketPage({ tickets: [row], next: 'c2', warnings: [warning] })).toEqual({
			tickets: [domainRow],
			next: 'c2',
			warnings: [warning]
		});
		expect(map.toTicketPage(wire<Wire.TicketPage>({ tickets: null, warnings: null }))).toEqual({
			tickets: [],
			next: '',
			warnings: []
		});
	});

	it('reads a detail: its source, files and links', () => {
		expect(
			map.toTicketDetail({
				...row,
				source: { id: 'jira', kind: 'jira', name: 'Jira' },
				internal: false,
				attachment_ids: ['a'],
				links: [{ ticket_id: 't2', url: 'https://x', title: 'Spec' }]
			})
		).toEqual({
			...domainRow,
			source: { id: 'jira', kind: 'jira', name: 'Jira' },
			internal: false,
			attachmentIds: ['a'],
			links: [{ ticketId: 't2', url: 'https://x', title: 'Spec' }]
		});
	});

	it('reads a sparse detail without tripping', () => {
		expect(
			map.toTicketDetail(wire<Wire.TicketDetail>({ attachment_ids: null, links: null }))
		).toMatchObject({
			source: { id: '', kind: '', name: '' },
			internal: false,
			attachmentIds: [],
			links: []
		});
	});

	it('reads a record with its source and workshops', () => {
		expect(
			map.toTicketRecord({
				ticket: {
					id: 't1',
					user_id: 'u',
					source_id: 'jira',
					source_kind: 'jira',
					remote_id: '10007',
					source_key: 'PROJ-7',
					source_url: 'u',
					source_type: 'Bug',
					title: 'Bad invoice',
					goal: 'g',
					base_branch: 'fix/invoice',
					change_type: 'fix',
					status_id: '3',
					type_id: '1',
					labels: ['ui'],
					automation_id: 'a',
					status_changed_at: AT,
					status_changed_by: 'ann',
					created_at: AT,
					updated_at: AT
				},
				key: 'PROJ-7',
				source: { id: 'jira', kind: 'jira', name: 'Jira' },
				workshops: [{ id: 'p', name: 'shop' }]
			})
		).toEqual({
			ticket: {
				id: 't1',
				sourceId: 'jira',
				sourceKind: 'jira',
				remoteId: '10007',
				sourceKey: 'PROJ-7',
				sourceUrl: 'u',
				sourceType: 'Bug',
				title: 'Bad invoice',
				goal: 'g',
				baseBranch: 'fix/invoice',
				changeType: 'fix',
				statusId: '3',
				typeId: '1',
				labels: ['ui'],
				automationId: 'a',
				statusChangedAt: AT,
				statusChangedBy: 'ann',
				createdAt: AT,
				updatedAt: AT
			},
			key: 'PROJ-7',
			source: { id: 'jira', kind: 'jira', name: 'Jira' },
			workshops: [{ id: 'p', name: 'shop' }]
		});
	});

	it('reads a sparse record: no source, no workshops, empty fields', () => {
		expect(map.toTicketRecord(wire<Wire.TicketRecord>({ workshops: null }))).toEqual({
			ticket: {
				id: '',
				sourceId: '',
				sourceKind: '',
				remoteId: '',
				sourceKey: undefined,
				sourceUrl: undefined,
				sourceType: undefined,
				title: '',
				goal: '',
				baseBranch: '',
				changeType: 'feat',
				statusId: undefined,
				typeId: undefined,
				labels: [],
				automationId: undefined,
				statusChangedAt: undefined,
				statusChangedBy: undefined,
				createdAt: '',
				updatedAt: ''
			},
			key: '',
			source: undefined,
			workshops: []
		});
	});

	it('reads a comment; a remote one says no origin and reads as remote', () => {
		const c: Wire.TicketComment = {
			id: 'c',
			author: 'ann',
			body_md: 'hi',
			origin: 'apothecary',
			run_id: 'r1',
			created_at: 'a',
			updated_at: 'b'
		};
		expect(map.toTicketComment(c)).toEqual({
			id: 'c',
			author: 'ann',
			bodyMd: 'hi',
			origin: 'apothecary',
			runId: 'r1',
			createdAt: 'a',
			updatedAt: 'b'
		});
		expect(map.toTicketComment({ ...c, origin: '', run_id: '' })).toMatchObject({
			origin: 'remote',
			runId: undefined
		});
		expect(map.toTicketComment({ ...c, origin: 'bot' }).origin).toBe('remote');
	});

	it('reads a ticket version and its author; an unknown kind is a person’s edit', () => {
		expect(
			map.toTicketVersionSummary({
				seq: 3,
				title: 'T',
				author_kind: 'assistant',
				author_id: 'u',
				author_handle: 'ann',
				restored_from: 1,
				created_at: 'a',
				changed: ['title'],
				oldest: true
			})
		).toEqual({
			seq: 3,
			title: 'T',
			author: { kind: 'assistant', id: 'u', handle: 'ann' },
			restoredFrom: 1,
			createdAt: 'a',
			changed: ['title'],
			oldest: true
		});
		expect(map.toTicketVersionSummary({ seq: 1, title: 'T', created_at: 'a' })).toEqual({
			seq: 1,
			title: 'T',
			author: { kind: 'user', id: '' },
			createdAt: 'a',
			changed: [],
			oldest: false
		});
		expect(map.toVersionAuthor({ author_kind: 'robot', author_id: 'x' }).kind).toBe('user');
		expect(
			map.toTicketVersion({
				seq: 2,
				title: 'T',
				goal: 'G',
				base_branch: 'b',
				change_type: 'fix',
				type_id: 'y',
				labels: ['l'],
				author_kind: 'sync',
				author_id: 's',
				restored_from: 1,
				created_at: 'a'
			})
		).toEqual({
			seq: 2,
			title: 'T',
			goal: 'G',
			baseBranch: 'b',
			changeType: 'fix',
			typeId: 'y',
			labels: ['l'],
			author: { kind: 'sync', id: 's' },
			restoredFrom: 1,
			createdAt: 'a',
			changed: [],
			oldest: false
		});
		expect(map.toTicketVersion({})).toMatchObject({
			seq: 0,
			title: '',
			goal: '',
			baseBranch: '',
			changeType: 'feat',
			typeId: '',
			labels: [],
			createdAt: ''
		});
	});

	it('reads a ticket’s files: uploaded here and the remote issue’s own', () => {
		expect(
			map.toTicketAttachments(
				wire<Wire.TicketAttachments>({
					attachments: [{ id: 'a' }],
					remote: [{ filename: 'a.txt', mime: 'text/plain', size: 3 }, {}]
				})
			)
		).toMatchObject({
			attachments: [{ id: 'a' }],
			remote: [{ filename: 'a.txt', mime: 'text/plain', size: 3 }, { filename: '' }]
		});
		expect(
			map.toTicketAttachments(wire<Wire.TicketAttachments>({ attachments: null, remote: null }))
		).toEqual({ attachments: [], remote: [] });
	});

	it('round-trips a tracker status', () => {
		const w: Wire.TrackerStatus = {
			id: 's',
			integration_id: 'i',
			remote_id: '3',
			name: 'Done',
			position: 2,
			is_done: true
		};
		expect(map.fromTrackerStatus(map.toTrackerStatus(w))).toEqual(w);
	});

	it('reads a status list, a remote one read-only', () => {
		const s: Wire.TrackerStatus = {
			id: 's',
			integration_id: 'i',
			remote_id: '3',
			name: 'Done',
			position: 2,
			is_done: true
		};
		expect(map.toTrackerStatusList({ statuses: [s], read_only: true })).toEqual({
			statuses: [map.toTrackerStatus(s)],
			readOnly: true
		});
		expect(map.toTrackerStatusList(wire<Wire.TrackerStatusList>({ statuses: null }))).toEqual({
			statuses: [],
			readOnly: false
		});
	});

	it('round-trips a tracker type, an unknown change type as feat', () => {
		const w: Wire.TrackerType = {
			id: 'y',
			integration_id: 'i',
			remote_id: '1',
			name: 'Bug',
			change_type: 'fix',
			position: 0
		};
		expect(map.fromTrackerType(map.toTrackerType(w))).toEqual(w);
		expect(map.toTrackerType({ ...w, change_type: '' }).changeType).toBe('feat');
	});
});

describe('projects', () => {
	it('reads a bare project without tripping on what is absent', () => {
		expect(map.toProject(wire<Wire.ProjectView>({}))).toEqual({
			id: '',
			name: '',
			repoAccountId: '',
			provisionerId: '',
			harnessIds: [],
			repo: { url: '', locator: '', defaultBranch: '', agentsMdPath: '', branchFormat: '' },
			repos: [],
			commands: {},
			workspace: {
				extraDomains: [],
				egressMode: undefined,
				deniedDomains: [],
				blockedDomains: [],
				allowedCidrs: [],
				allowedPorts: [],
				codeServerExtensions: [],
				services: [],
				browserEnabled: false,
				docker: false,
				size: { cpus: null, memoryGiB: null },
				runtime: '',
				definition: '',
				custom: '',
				idleMinutes: 0,
				env: {},
				caches: [],
				editor: undefined
			},
			ticketSourceId: '',
			ownerId: '',
			ownerHandle: undefined,
			access: { role: 'viewer', actions: [] },
			createdAt: '',
			updatedAt: ''
		});
	});

	it('reads who owns a workshop and what the caller may do in it', () => {
		const p = map.toProject(
			wire<Wire.ProjectView>({
				user_id: 'u1',
				owner_handle: 'ada',
				access: { role: 'operator', actions: ['run:read', 'run:operate'] }
			})
		);
		expect(p).toMatchObject({
			ownerId: 'u1',
			ownerHandle: 'ada',
			access: { role: 'operator', actions: ['run:read', 'run:operate'] }
		});
		expect(
			map.toProject(wire<Wire.ProjectView>({ access: { role: 'owner', actions: null } })).access
		).toEqual({ role: 'owner', actions: [] });
		expect(
			map.toProject(wire<Wire.ProjectView>({ access: { role: 'warden', actions: [] } })).access.role
		).toBe('viewer');
	});

	it("reads the workshop's ticket source, its address absent on the internal tracker", () => {
		expect(
			map.toProject(
				wire<Wire.ProjectView>({
					ticket_source: { kind: 'jira', name: 'Jira', home: 'https://acme.atlassian.net' }
				})
			).ticketSource
		).toEqual({ kind: 'jira', name: 'Jira', home: 'https://acme.atlassian.net' });
		expect(
			map.toProject(
				wire<Wire.ProjectView>({ ticket_source: { kind: 'internal', name: 'Internal' } })
			).ticketSource
		).toEqual({ kind: 'internal', name: 'Internal', home: '' });
		expect(map.toProject(wire<Wire.ProjectView>({})).ticketSource).toBeUndefined();
	});

	it.each<[string, string]>([
		['maintainer', 'maintainer'],
		['operator', 'operator'],
		['viewer', 'viewer'],
		['owner', 'viewer']
	])('reads a member whose role is %s', (role, want) => {
		expect(map.toMember({ user_id: 'u', handle: 'h', name: 'n', role, created_at: AT })).toEqual({
			userId: 'u',
			handle: 'h',
			name: 'n',
			role: want,
			createdAt: AT
		});
	});

	it('reads a workspace’s policy, services and editor', () => {
		const p = map.toProject(
			wire<Wire.ProjectView>({
				workspace: {
					extra_domains: ['a'],
					egress_mode: 'deny',
					denied_domains: ['b'],
					blocked_domains: ['c'],
					egress_allowed_cidrs: ['10.0.0.0/8'],
					egress_allowed_ports: [22],
					code_server_extensions: ['e'],
					browser: { enabled: true },
					docker: true,
					env: { JEST_MAX_WORKERS: '2' },
					caches: [
						{ name: 'npm', path: '~/.npm', max_size: '2GiB' },
						{ name: 'turbo', path: '.turbo' }
					],
					editor: {
						theme: 't',
						font_size: 12,
						tab_size: 2,
						format_on_save: true,
						word_wrap: false,
						trust_workspace: true
					},
					services: [
						{
							name: 's',
							start: 'run',
							stop: '',
							description: 'd',
							health: { http: '/h', timeout: '5s' },
							ports: [
								{ port: 80, label: 'l', path: '' },
								{ port: 5432, protocol: 'tcp' },
								{ port: 81, protocol: 'http' }
							]
						},
						{ name: 'quiet', start: 'run', health: {} }
					]
				}
			})
		);
		expect(p.workspace).toMatchObject({
			extraDomains: ['a'],
			egressMode: 'deny',
			deniedDomains: ['b'],
			blockedDomains: ['c'],
			allowedCidrs: ['10.0.0.0/8'],
			allowedPorts: [22],
			codeServerExtensions: ['e'],
			browserEnabled: true,
			docker: true,
			env: { JEST_MAX_WORKERS: '2' },
			caches: [
				{ name: 'npm', path: '~/.npm', maxSize: '2GiB' },
				{ name: 'turbo', path: '.turbo', maxSize: '' }
			],
			editor: {
				theme: 't',
				fontSize: 12,
				tabSize: 2,
				formatOnSave: true,
				wordWrap: false,
				trustWorkspace: true
			}
		});
		expect(p.workspace.services[0]).toEqual({
			name: 's',
			description: 'd',
			start: 'run',
			stop: undefined,
			health: {
				http: '/h',
				tcp: undefined,
				command: undefined,
				timeout: '5s',
				interval: undefined
			},
			ports: [
				{ port: 80, label: 'l', path: undefined, protocol: undefined },
				{ port: 5432, protocol: 'tcp' },
				{ port: 81, protocol: undefined }
			]
		});
		expect(p.workspace.services[1].health).toBeUndefined();
	});

	it('reads the extra repositories', () => {
		const p = map.toProject(
			wire<Wire.ProjectView>({
				repos: [{ name: 'n', url: 'u', locator: '', default_branch: 'main' }]
			})
		);
		expect(p.repos).toEqual([{ name: 'n', url: 'u', locator: undefined, defaultBranch: 'main' }]);
	});

	it('reads the small things around a project', () => {
		expect(map.toBranch({ name: 'main', default: true })).toEqual({
			name: 'main',
			isDefault: true
		});
		expect(map.toBranch(wire<Wire.BranchInfo>({ name: 'x' })).isDefault).toBe(false);
		expect(map.toRepo(wire<Wire.RepoInfo>({ default_branch: 'm' })).defaultBranch).toBe('m');
		expect(map.toModel(wire<Wire.ModelInfo>({}))).toEqual({ id: '', name: '' });
		expect(map.toPreflight(wire<Wire.PreflightResult>({ ok: true, steps: null }))).toEqual({
			ok: true,
			steps: []
		});
		expect(
			map.toPreflight(
				wire<Wire.PreflightResult>({
					ok: false,
					steps: [{ id: 's', ok: false, error: 'e' }]
				})
			).steps
		).toEqual([{ id: 's', ok: false, error: 'e' }]);
		expect(map.toProjectSecret({ name: 'n', updated_at: AT })).toEqual({
			name: 'n',
			updatedAt: AT
		});
		expect(map.toBuildCache({ available: true, bytes: 3 })).toEqual({ available: true, bytes: 3 });
		expect(
			map.toFolderCaches({
				available: true,
				bytes: 9,
				misses: { turbo: 2 },
				caches: [
					{
						name: 'npm',
						arch: 'amd64',
						version: 'v',
						bytes: 9,
						unpacked: 90,
						files: 3,
						hits: 1,
						commit: 'c',
						run: 'r',
						saved_at: 's',
						used_at: 'u'
					},
					{
						name: 'go',
						arch: 'arm64',
						version: 'w',
						bytes: 1,
						unpacked: 1,
						files: 1,
						hits: 0,
						saved_at: 's'
					}
				]
			})
		).toEqual({
			available: true,
			bytes: 9,
			misses: { turbo: 2 },
			caches: [
				{
					name: 'npm',
					arch: 'amd64',
					version: 'v',
					bytes: 9,
					unpacked: 90,
					files: 3,
					hits: 1,
					commit: 'c',
					run: 'r',
					savedAt: 's',
					usedAt: 'u'
				},
				{
					name: 'go',
					arch: 'arm64',
					version: 'w',
					bytes: 1,
					unpacked: 1,
					files: 1,
					hits: 0,
					commit: undefined,
					run: undefined,
					savedAt: 's',
					usedAt: undefined
				}
			]
		});
		expect(map.toFolderCaches({ available: false, bytes: 0, caches: null, misses: null })).toEqual({
			available: false,
			bytes: 0,
			misses: {},
			caches: []
		});
	});

	it.each<[string | undefined, string]>([
		['running', 'running'],
		['stopped', 'stopped'],
		['', 'absent'],
		['paused', 'absent'],
		[undefined, 'absent']
	])('reads the browser’s state %j as %s', (state, out) => {
		const b = map.toBrowserStatus(
			wire<Wire.BrowserInfo>({ enabled: true, available: true, sessions: 1, state })
		);
		expect(b).toMatchObject({ enabled: true, available: true, sessions: 1, state: out });
	});

	it('reads an environment check, starting as running and steps as skipped', () => {
		expect(map.toEnvCheck(wire<Wire.EnvCheck>({ steps: [{}] }))).toEqual({
			id: '',
			projectId: '',
			status: 'running',
			keep: false,
			tearingDown: false,
			steps: [{ id: '', status: 'skip', detail: undefined }],
			startedAt: '',
			finishedAt: undefined
		});
	});
});

describe('files', () => {
	it('reads an attachment and a snapshot, defaults filled', () => {
		expect(map.toAttachment(wire<Wire.Attachment>({ id: 'a', size: 2 }))).toMatchObject({
			id: 'a',
			filename: '',
			mime: '',
			size: 2,
			sha256: '',
			createdAt: ''
		});
		expect(map.toAttachment(wire<Wire.Attachment>({ chat: 'ask' })).chat).toBe('ask');
		expect(map.toAttachment(wire<Wire.Attachment>({ chat: 'takeover' })).chat).toBe('takeover');
		expect(map.toAttachment(wire<Wire.Attachment>({ chat: '' })).chat).toBeUndefined();
		expect(map.toAttachment(wire<Wire.Attachment>({ chat: 'odd' }))).not.toHaveProperty('chat');
		expect(map.toSnapshot(wire<Wire.Snapshot>({ kind: 'mystery' }))).toMatchObject({
			kind: 'output',
			truncated: false,
			size: 0
		});
	});

	it.each(['output', 'log', 'ping_file', 'session'])('keeps the snapshot kind %s', (kind) => {
		expect(map.toSnapshot(wire<Wire.Snapshot>({ kind })).kind).toBe(kind);
	});

	it('reads a run’s files, null lists as none', () => {
		expect(map.toRunFiles(wire<Wire.RunFiles>({ attachments: null, snapshots: null }))).toEqual({
			attachments: [],
			snapshots: []
		});
	});

	it('reads a snapshot’s port type, none when unknown', () => {
		expect(map.toSnapshot(wire<Wire.Snapshot>({ type: 'verdict' })).type).toBe('verdict');
		expect(map.toSnapshot(wire<Wire.Snapshot>({}))).not.toHaveProperty('type');
	});

	it('reads a library page, null rows as none and defaults filled', () => {
		expect(map.toSnapshotPage(wire<Wire.SnapshotPage>({ snapshots: null }))).toEqual({
			snapshots: [],
			next: ''
		});
		const page = map.toSnapshotPage(
			wire<Wire.SnapshotPage>({
				next: 'c2',
				snapshots: [
					wire<Wire.SnapshotRow>({
						id: 's1',
						run_id: 'r1',
						kind: 'ping_file',
						ping_id: 'p1',
						type: 'verdict',
						ext: 'json',
						stored: true,
						ticket_key: 'T-1',
						flow_name: 'build'
					}),
					wire<Wire.SnapshotRow>({ kind: 'mystery' })
				]
			})
		);
		expect(page.next).toBe('c2');
		expect(page.snapshots[0]).toMatchObject({
			id: 's1',
			runId: 'r1',
			kind: 'ping_file',
			pingId: 'p1',
			type: 'verdict',
			ext: 'json',
			stored: true,
			ticketKey: 'T-1',
			flowName: 'build'
		});
		expect(page.snapshots[1]).toEqual({
			id: '',
			runId: '',
			kind: 'output',
			stageId: '',
			attempt: 0,
			name: '',
			type: '',
			path: '',
			filename: '',
			ext: '',
			mime: '',
			size: 0,
			truncated: false,
			createdAt: '',
			stored: false,
			projectId: '',
			ticketId: '',
			ticketKey: '',
			ticketTitle: '',
			flowName: ''
		});
	});

	it('reads the upload limits', () => {
		expect(
			map.toUploadLimits(wire<Wire.UploadLimits>({ max_bytes: 1, max_files: 2, mime_allow: ['x'] }))
		).toEqual({ maxBytes: 1, maxFiles: 2, mimeAllow: ['x'] });
		expect(map.toUploadLimits(wire<Wire.UploadLimits>({}))).toEqual({
			maxBytes: 0,
			maxFiles: 0,
			mimeAllow: []
		});
	});
});

describe('flows', () => {
	it('reads a flow with nothing known about it', () => {
		expect(map.toFlow(wire<Wire.LibraryFlow>({}))).toEqual({
			name: '',
			yaml: '',
			hash: '',
			layout: undefined,
			updatedAt: undefined,
			builtin: false,
			shadowsBuiltin: false,
			operatesOn: undefined,
			parameters: [],
			phases: [],
			configuredIn: []
		});
	});

	it('reads where a library flow is configured', () => {
		const f = map.toFlow(
			wire<Wire.LibraryFlow>({
				name: 'builder',
				updated_at: 'u',
				configured_in: [
					{ project_id: 'p', project_name: 'dev', configurations: ['Build', 'Fast'] },
					{ project_id: 'q', project_name: 'ops', configurations: null }
				]
			})
		);
		expect(f.updatedAt).toBe('u');
		expect(f.configuredIn).toEqual([
			{ projectId: 'p', projectName: 'dev', configurations: ['Build', 'Fast'] },
			{ projectId: 'q', projectName: 'ops', configurations: [] }
		]);
	});

	it('reads a save with the configurations it broke', () => {
		expect(
			map.toFlowSaved(
				wire<Wire.FlowSaved>({
					flow: { name: 'f' },
					problems: [
						{
							project_id: 'p',
							project_name: 'dev',
							configuration_id: 'c',
							name: 'Build',
							problem: 'gone'
						}
					]
				})
			)
		).toMatchObject({
			flow: { name: 'f', configuredIn: [] },
			problems: [
				{
					projectId: 'p',
					projectName: 'dev',
					configurationId: 'c',
					name: 'Build',
					problem: 'gone'
				}
			]
		});
		expect(map.toFlowSaved(wire<Wire.FlowSaved>({ flow: {}, problems: null })).problems).toEqual(
			[]
		);
	});

	it.each<[string | undefined, string | undefined]>([
		[undefined, undefined],
		['', undefined],
		['ticket', 'ticket'],
		['merge_request', 'merge_request'],
		['nothing', 'nothing'],
		['mystery', 'ticket']
	])('reads operates_on %j as %j', (operates_on, out) => {
		expect(map.toFlow(wire<Wire.LibraryFlow>({ operates_on })).operatesOn).toBe(out);
		expect(
			map.toFlowValidation(wire<Wire.FlowValidation>({ ok: true, operates_on })).operatesOn
		).toBe(out);
	});

	it('reads a declared parameter', () => {
		const [p] = map.toFlow(
			wire<Wire.LibraryFlow>({
				parameters: [
					{
						name: 'm',
						type: 'mystery',
						list: false,
						default: 'x',
						description: '',
						enum: null,
						required: true,
						default_ref: 'other',
						role: 'model',
						harness: 'h'
					}
				]
			})
		).parameters;
		expect(p).toEqual({
			name: 'm',
			type: 'string',
			list: undefined,
			default: 'x',
			description: undefined,
			enum: undefined,
			known: false,
			required: true,
			defaultRef: 'other',
			role: 'model',
			harness: 'h'
		});
	});

	it.each<[string | undefined, string | undefined]>([
		['model', 'model'],
		['harness', 'harness'],
		['other', undefined],
		[undefined, undefined]
	])('reads the parameter role %j', (role, out) => {
		const flow = map.toFlow(wire<Wire.LibraryFlow>({ parameters: [{ name: 'p', role }] }));
		expect(flow.parameters[0].role).toBe(out);
	});

	it('reads a phase summary, narrowing what it does not know', () => {
		const [a, b] = map.toFlow(
			wire<Wire.LibraryFlow>({
				phases: [
					{ id: 'a', kind: 'mystery', signal: 's', start: 'never', then: 'later', stages: 2 },
					{
						id: 'b',
						kind: 'outcome',
						signal: 's',
						start: 'confirm',
						then: 'abort',
						quiet_for: '5m',
						subject: true
					}
				]
			})
		).phases;
		expect(a).toMatchObject({ kind: 'watcher', start: 'auto', then: undefined, subject: false });
		expect(b).toMatchObject({
			kind: 'outcome',
			start: 'confirm',
			then: 'abort',
			quietFor: '5m',
			subject: true
		});
	});

	it('hands a validation’s document to the editor normalised', () => {
		const v = map.toFlowValidation(
			wire<Wire.FlowValidation>({
				ok: true,
				doc: {
					name: 'f',
					version: 5,
					parameters: { harness: 'h' },
					main: [{ id: 'a', type: 'command', run: 'r' }]
				}
			})
		);
		expect(v.doc?.stages).toMatchObject([{ id: 'a', phase: 'main', on_success: 'done' }]);
		expect(v.doc?.parameters.harness).toEqual({ default: 'h' });
	});

	it('reads a refused validation', () => {
		const v = map.toFlowValidation(
			wire<Wire.FlowValidation>({ ok: false, errors: ['e'], warnings: null })
		);
		expect(v).toMatchObject({
			ok: false,
			errors: ['e'],
			warnings: [],
			doc: undefined,
			parameters: [],
			refs: [],
			phases: []
		});
	});

	it('reads where parameters are read', () => {
		const v = map.toFlowValidation(
			wire<Wire.FlowValidation>({
				ok: true,
				refs: [{ param: 'p', field: 'with', phase: '', stage: 's', input: 'i' }]
			})
		);
		expect(v.refs).toEqual([
			{ param: 'p', phase: undefined, stage: 's', field: 'with', input: 'i' }
		]);
	});

	it('reads a version', () => {
		expect(map.toFlowVersion(wire<Wire.FlowVersion>({ hash: 'h' }))).toEqual({
			hash: 'h',
			name: '',
			yaml: '',
			createdAt: ''
		});
	});

	it('reads an automation and the configuration it starts', () => {
		expect(
			map.toAutomation(
				wire<Wire.Automation>({
					kind: 'cron',
					schedule: '@daily',
					enabled: true,
					configuration_id: 'c'
				})
			)
		).toMatchObject({ kind: 'cron', schedule: '@daily', enabled: true, configurationId: 'c' });
		expect(map.toAutomation(wire<Wire.Automation>({ kind: 'mystery' }))).toMatchObject({
			kind: 'tracker_query',
			query: undefined,
			enabled: false,
			configurationId: ''
		});
	});
});

describe('configurations', () => {
	it('reads a configuration', () => {
		const params = { model: 'x' };
		const c = map.toConfiguration(
			wire<Wire.ConfigurationView>({
				id: 'c',
				project_id: 'p',
				name: 'Build',
				description: 'd',
				flow_name: 'builder',
				params,
				skillsets: ['s1'],
				skillset_names: ['Go'],
				operates_on: 'merge_request',
				flow_builtin: true,
				secrets: ['TOKEN'],
				problem: 'p!',
				created_at: 'a',
				updated_at: 'b'
			})
		);
		expect(c).toEqual({
			id: 'c',
			projectId: 'p',
			name: 'Build',
			description: 'd',
			flowName: 'builder',
			params,
			skillsets: ['s1'],
			skillsetNames: ['Go'],
			operatesOn: 'merge_request',
			flowBuiltin: true,
			secrets: ['TOKEN'],
			problem: 'p!',
			createdAt: 'a',
			updatedAt: 'b'
		});
		expect(c.params).not.toBe(params);
	});

	it('reads one whose flow no longer parses as starting on nothing known', () => {
		expect(
			map.toConfiguration(
				wire<Wire.ConfigurationView>({
					operates_on: '',
					skillsets: null,
					skillset_names: null,
					secrets: null
				})
			)
		).toMatchObject({
			operatesOn: '',
			params: {},
			skillsets: [],
			skillsetNames: [],
			secrets: [],
			problem: ''
		});
	});

	it.each<[string | undefined, string]>([
		['merge_request', 'merge_request'],
		['nothing', 'nothing'],
		['mystery', 'ticket'],
		[undefined, 'ticket']
	])('reads a default of kind %j as %j', (kind, out) => {
		expect(
			map.toConfigurationDefault(
				wire<Wire.ConfigurationDefaultView>({
					kind,
					type: 'fix',
					configuration_id: 'c',
					configuration_name: 'Fast',
					problem: 'skipped'
				})
			)
		).toEqual({
			kind: out,
			type: 'fix',
			configurationId: 'c',
			configurationName: 'Fast',
			problem: 'skipped'
		});
	});

	it('reads the configuration a run started on', () => {
		expect(
			map.toRun(aRunView({ configuration: { id: 'c', name: 'Build', customized: true } }))
				.configuration
		).toEqual({ id: 'c', name: 'Build', customized: true, rerun: false });
		expect(map.toRun(aRunView()).configuration).toBeUndefined();
	});

	it('reads a preflight step that checked or skipped a configuration', () => {
		expect(
			map.toPreflight(
				wire<Wire.PreflightResult>({
					ok: true,
					steps: [
						{ id: 'configuration', ok: true, configuration: 'Build' },
						{ id: 'skillsets', ok: true, skipped: true },
						{ id: 'repo', ok: false, error: 'e' }
					]
				})
			).steps
		).toEqual([
			{ id: 'configuration', ok: true, error: undefined, configuration: 'Build' },
			{ id: 'skillsets', ok: true, error: undefined, skipped: true },
			{ id: 'repo', ok: false, error: 'e' }
		]);
	});

	it('reads the configuration a check ran with', () => {
		expect(map.toEnvCheck(wire<Wire.EnvCheck>({ id: 'x', configuration: 'c' })).configuration).toBe(
			'c'
		);
		expect('configuration' in map.toEnvCheck(wire<Wire.EnvCheck>({ id: 'x' }))).toBe(false);
	});

	it('reads the harnesses and skillsets a workshop offers', () => {
		expect(
			map.toProjectHarness(wire<Wire.ProjectHarness>({ id: 'h', kind: 'claude', name: 'C' }))
		).toEqual({ id: 'h', kind: 'claude', name: 'C' });
		expect(map.toProjectSkillset(wire<Wire.ProjectSkillset>({ id: 's', name: 'S' }))).toEqual({
			id: 's',
			name: 'S',
			description: ''
		});
	});
});

describe('flow registries', () => {
	it('reads an action, its ports and settings', () => {
		const a = map.toActionSpec(
			wire<Wire.Action>({
				slug: 'push',
				title: 'Push',
				exactly_one: ['a', 'b'],
				inputs: [{ name: 'i', default_path: 'p' }],
				outputs: null,
				settings: [
					{ name: 's', kind: 'mystery', default: '' },
					{ name: 't', kind: 'enum', values: ['a'], default: 'a', required: true },
					{ name: 'to', kind: 'text', required: true, unbound: true }
				]
			})
		);
		expect(a).toMatchObject({
			slug: 'push',
			single: false,
			remote: false,
			exactlyOne: ['a', 'b'],
			inputs: [{ name: 'i', required: false, defaultPath: 'p' }],
			outputs: [],
			settings: [
				{ name: 's', kind: 'text', required: false, defaultValue: undefined, unbound: undefined },
				{ name: 't', kind: 'enum', required: true, values: ['a'], defaultValue: 'a' },
				{ name: 'to', kind: 'text', required: true, unbound: true }
			]
		});
		expect(map.toActionSpec(wire<Wire.Action>({ exactly_one: [] })).exactlyOne).toBeUndefined();
	});

	it.each<[string | undefined, string]>([
		['hand', 'hand'],
		['observed', 'observed'],
		['mystery', 'observed'],
		[undefined, 'observed']
	])('reads the signal kind %j', (kind, out) => {
		expect(map.toSignalSpec(wire<Wire.Signal>({ kind }))).toMatchObject({
			kind: out,
			debounced: false,
			all: false
		});
	});
});

describe('integrations', () => {
	it('reads an integration', () => {
		expect(map.toIntegration(wire<Wire.Integration>({ port: 'mystery' }))).toEqual({
			id: '',
			port: 'repository',
			kind: '',
			name: '',
			config: {},
			secrets: {},
			createdAt: '',
			updatedAt: ''
		});
	});

	it.each(['repository', 'provisioner', 'harness', 'ticketsource'])('keeps the port %s', (port) => {
		expect(map.toIntegration(wire<Wire.Integration>({ port })).port).toBe(port);
	});

	it('reads what a kind asks for', () => {
		const k = map.toKindDescriptor(
			wire<Wire.KindDescriptor>({
				port: 'harness',
				kind: 'k',
				label: 'L',
				fields: [{ name: 'a', type: 'credentials', secret: true }, { type: 'text' }]
			})
		);
		expect(k).toMatchObject({
			port: 'harness',
			kind: 'k',
			label: 'L',
			fields: [
				{ name: 'a', type: 'credentials', secret: true, required: false },
				{ name: '', type: undefined, secret: false }
			]
		});
	});

	it('reads a channel', () => {
		expect(map.toChannelEntry(wire<Wire.ChannelEntry>({}))).toEqual({
			id: '',
			kind: '',
			config: {}
		});
	});
});

describe('notices', () => {
	it('reads a notice, defaulting what the engine left out', () => {
		expect(
			map.toNotice(
				wire<Wire.Notice>({ id: 'n', kind: 'k', title: 'T', created_at: 'c', last_seen_at: 'l' })
			)
		).toEqual({
			id: 'n',
			kind: 'k',
			title: 'T',
			body: '',
			link: '',
			count: 1,
			createdAt: 'c',
			lastSeenAt: 'l'
		});
	});

	it('keeps its body, link and count', () => {
		expect(
			map.toNotice(wire<Wire.Notice>({ body: 'b', link: '/system/channels', count: 3 }))
		).toMatchObject({ body: 'b', link: '/system/channels', count: 3 });
	});
});

describe('egress', () => {
	it.each<[string | undefined, string]>([
		['allowed', 'allowed'],
		['blocked', 'blocked'],
		['held', 'held'],
		['mystery', 'held'],
		[undefined, 'held']
	])('reads a denial of status %j as %s: unknown stays held', (status, out) => {
		expect(map.toEgressDenial(wire<Wire.EgressDenial>({ status })).status).toBe(out);
	});

	it('reads an audit row', () => {
		expect(
			map.toEgressAuditRow(wire<Wire.EgressAuditRow>({ verdict: 'deny', dst_ip: '1.1.1.1' }))
		).toMatchObject({ verdict: 'deny', dstIp: '1.1.1.1', port: 0, bytesOut: 0 });
		expect(map.toEgressAuditRow(wire<Wire.EgressAuditRow>({})).verdict).toBe('allow');
	});

	it('reads the rule in force', () => {
		expect(
			map.toEgressPolicy(
				wire<Wire.EgressPolicy>({ mode: 'deny', domains: ['a'], blocked_domains: null })
			)
		).toEqual({ mode: 'deny', domains: ['a'], blockedDomains: [] });
		expect(map.toEgressPolicy(wire<Wire.EgressPolicy>({})).mode).toBe('allow');
	});
});

describe('settings and limits', () => {
	it('reads settings and sends them back unchanged', () => {
		const w = {
			destroy_completed_after: '48h',
			destroy_abandoned: 'never',
			orphan_uploads_after: '1h',
			snapshots_after: '30d'
		};
		expect(map.fromSettings(map.toSettings(w))).toEqual(w);
		expect(map.toSettings(wire<Wire.Settings>({})).destroyAbandoned).toBe('');
	});

	const unsetWire = { milli_cpu: 0, memory_mib: 0 };
	const unset = { cpus: null, memoryGiB: null };
	it.each<[Wire.LimitsInfo, object]>([
		[
			{
				max_concurrent_runs: 3,
				max_environments: 0,
				sandbox: {
					default: unsetWire,
					ceiling: unsetWire,
					idle_minutes: 0,
					cpu_reservation: 'strict'
				}
			},
			{
				maxConcurrentRuns: 3,
				maxEnvironments: 0,
				sandbox: { default: unset, ceiling: unset, idleMinutes: 0, cpuReservation: 'strict' }
			}
		],
		[
			{
				max_concurrent_runs: -1,
				max_environments: -1,
				sandbox: {
					default: { milli_cpu: 1500, memory_mib: 4096 },
					ceiling: { milli_cpu: 8000, memory_mib: 512 },
					idle_minutes: 30,
					cpu_reservation: 'shared'
				}
			},
			{
				maxConcurrentRuns: null,
				maxEnvironments: null,
				sandbox: {
					default: { cpus: 1.5, memoryGiB: 4 },
					ceiling: { cpus: 8, memoryGiB: 0.5 },
					idleMinutes: 30,
					cpuReservation: 'shared'
				}
			}
		]
	])('turns %j into %j and back', (w, domain) => {
		expect(map.toLimits(w)).toEqual(domain);
		expect(map.fromLimits(map.toLimits(w))).toEqual(w);
	});

	it('reads limits from an engine without sizes as none set and strict, and sends unset as 0', () => {
		const l = map.toLimits(wire<Wire.LimitsInfo>({ max_concurrent_runs: 1, max_environments: 1 }));
		expect(l.sandbox).toEqual({
			default: unset,
			ceiling: unset,
			idleMinutes: 0,
			cpuReservation: 'strict'
		});
		expect(map.fromLimits({ maxConcurrentRuns: 1, maxEnvironments: 1 }).sandbox).toEqual({
			default: unsetWire,
			ceiling: unsetWire,
			idle_minutes: 0,
			cpu_reservation: 'strict'
		});
	});

	it('reads a run’s sandbox usage', () => {
		expect(
			map.toSandboxRunUsage({ run_id: 'r', peak_mem: 1, mem_limit: 2, oom_kills: 3, at: AT })
		).toEqual({ runId: 'r', peakMem: 1, memLimit: 2, oomKills: 3, at: AT });
	});
});

describe('accounts', () => {
	const user = {
		id: 'u',
		handle: 'h',
		email: 'e',
		name: 'n',
		role: 'admin',
		created_at: AT
	};

	it.each<[string, string]>([
		['admin', 'admin'],
		['member', 'member'],
		['guest', 'guest'],
		['root', 'guest']
	])('reads an account whose role is %s', (role, want) => {
		expect(map.toUser(wire<Wire.User>({ ...user, role })).role).toBe(want);
	});

	it.each<[object, boolean]>([
		[{}, false],
		[{ disabled_at: AT }, true],
		[{ disabled_at: '' }, false]
	])('reads a user whose account is %j', (over, disabled) => {
		expect(map.toUser(wire<Wire.User>({ ...user, ...over })).disabled).toBe(disabled);
	});

	it('reads who is signed in, and how one may', () => {
		expect(map.toMe(wire<Wire.Me>({ user, methods: null }))).toMatchObject({
			user: { id: 'u', handle: 'h', role: 'admin', createdAt: AT },
			methods: []
		});
		expect(
			map.toAuthStatus(wire<Wire.AuthStatus>({ setup_required: true, methods: ['password'] }))
		).toEqual({
			setupRequired: true,
			methods: ['password'],
			version: ''
		});
		expect(
			map.toAuthStatus(
				wire<Wire.AuthStatus>({ setup_required: false, methods: [], version: 'v3.4.0' })
			).version
		).toBe('v3.4.0');
	});

	it('reads a token and an SSH key, blanks as absent', () => {
		expect(
			map.toToken(
				wire<Wire.Token>({ id: 't', name: 'n', prefix: 'p', created_at: AT, last_used_at: '' })
			)
		).toEqual({
			id: 't',
			name: 'n',
			prefix: 'p',
			createdAt: AT,
			lastUsedAt: undefined,
			expiresAt: undefined,
			idleSeconds: undefined,
			actions: undefined,
			projectIds: undefined
		});
		expect(
			map.toToken(
				wire<Wire.Token>({
					id: 't',
					name: 'n',
					prefix: 'p',
					created_at: AT,
					actions: ['run:read'],
					project_ids: ['p1']
				})
			)
		).toMatchObject({ actions: ['run:read'], projectIds: ['p1'] });
		expect(
			map.toPermission({
				action: 'run:read',
				kind: 'run',
				doc: 'See runs.',
				grantable: true,
				purposes: ['read']
			})
		).toEqual({
			action: 'run:read',
			kind: 'run',
			doc: 'See runs.',
			grantable: true,
			purposes: ['read']
		});
		expect(
			map.toPermission({ action: 'x:y', kind: 'x', doc: '', grantable: false, purposes: null })
				.purposes
		).toEqual([]);
		expect(map.toAssistantRequest({ why: 'w', state: 'running', acts: null }).state).toBe(
			'running'
		);
		expect(map.toAssistantRequest({ why: 'w', state: 'odd', acts: null }).state).toBe('pending');
		expect(
			map.toTokenCall({ at: AT, method: 'POST', route: 'r', path: '/p', status: 201, tool: '' })
		).toEqual({ at: AT, method: 'POST', route: 'r', path: '/p', status: 201, tool: undefined });
		expect(
			map.toToken(
				wire<Wire.Token>({ id: 't', name: 'n', prefix: 'p', created_at: AT, idle_seconds: 604800 })
			).idleSeconds
		).toBe(604800);
		expect(
			map.toCliLogin(
				wire<Wire.CliLoginInfo>({ user_code: 'ABCD-EFGH', name: 'cli', expires_at: AT })
			)
		).toEqual({ userCode: 'ABCD-EFGH', name: 'cli', expiresAt: AT });
		expect(
			map.toSshKey(
				wire<Wire.SshKey>({
					id: 'k',
					name: 'n',
					type: 'ed25519',
					public_key: 'pk',
					fingerprint: 'f',
					created_at: AT
				})
			)
		).toMatchObject({ publicKey: 'pk', lastUsedAt: undefined });
		expect(
			map.toPasskey(wire<Wire.Passkey>({ id: 'p', label: 'l', created_at: AT, last_used_at: '' }))
		).toEqual({ id: 'p', label: 'l', createdAt: AT, lastUsedAt: undefined });
		expect(
			map.toPasskey(wire<Wire.Passkey>({ id: 'p', label: 'l', created_at: AT, last_used_at: AT }))
		).toMatchObject({ lastUsedAt: AT });
	});
});

describe('the workspace', () => {
	it('reads an entry and a file, an absent mtime as unknown', () => {
		expect(
			map.toWorkspaceEntry(wire<Wire.WorkspaceEntry>({ name: 'a', path: 'a', dir: true }))
		).toEqual({
			name: 'a',
			path: 'a',
			dir: true,
			size: undefined,
			ignored: false,
			mtime: ''
		});
		expect(
			map.toWorkspaceEntry(
				wire<Wire.WorkspaceEntry>({
					name: 'hosts',
					path: '/etc/hosts',
					dir: false,
					size: 9,
					mtime: '1700000000123456789'
				})
			)
		).toMatchObject({ path: '/etc/hosts', size: 9, mtime: '1700000000123456789' });
		const file = {
			path: 'a',
			size: 1,
			binary: false,
			truncated: true,
			content: 'c',
			mtime: '42'
		};
		expect(map.toWorkspaceFile(file)).toEqual(file);
		expect(map.toWorkspaceFile(wire<Wire.WorkspaceFile>({ ...file, mtime: undefined }))).toEqual({
			...file,
			mtime: ''
		});
	});

	it('reads a path stat, its error only when there is one', () => {
		expect(map.toPathStat({ exists: true, dir: false, size: 3, mtime: '9', error: '' })).toEqual({
			exists: true,
			dir: false,
			size: 3,
			mtime: '9'
		});
		expect(
			map.toPathStat(
				wire<Wire.WorkspacePathStat>({
					exists: false,
					dir: false,
					size: 0,
					mtime: undefined,
					error: 'permission denied'
				})
			)
		).toEqual({ exists: false, dir: false, size: 0, mtime: '', error: 'permission denied' });
	});

	it('reads a resolved path as a checkout location or an absolute one', () => {
		expect(map.toResolvedPath({ repo: 'lib', path: 'a/b.go', dir: false })).toEqual({
			loc: { repo: 'lib', path: 'a/b.go' },
			dir: false
		});
		// The primary is repo '' (omitted on the wire), its root path ''.
		expect(map.toResolvedPath({ dir: true })).toEqual({
			loc: { repo: '', path: '' },
			dir: true
		});
		expect(map.toResolvedPath({ abs: '/etc/hosts', dir: false })).toEqual({
			loc: { abs: '/etc/hosts' },
			dir: false
		});
	});

	it.each([
		['A', 'A'],
		['M', 'M'],
		['D', 'D'],
		['R', 'R'],
		['C', 'C'],
		['?', '?'],
		['X', 'M']
	])('reads the change status %s as %s', (status, out) => {
		expect(map.toChangedFile(wire<Wire.WorkspaceChangedFile>({ status })).status).toBe(out);
	});

	it('reads the changes, null lists as none', () => {
		expect(
			map.toWorkspaceChanges(
				wire<Wire.WorkspaceChanges>({
					branch: 'b',
					head: 'h',
					base: 'b0',
					merge_base: 'm',
					commits: null,
					files: null
				})
			)
		).toEqual({ branch: 'b', head: 'h', base: 'b0', mergeBase: 'm', commits: [], files: [] });
	});

	it('reads a renamed file and a commit', () => {
		const c = map.toWorkspaceChanges(
			wire<Wire.WorkspaceChanges>({
				commits: [{ sha: 's', subject: 'x', extra: 1 }],
				files: [
					{ path: 'b', status: 'R', old_path: 'a', additions: 1, deletions: 2, committed: true }
				]
			})
		);
		expect(c.commits).toEqual([{ sha: 's', subject: 'x' }]);
		expect(c.files[0]).toEqual({
			path: 'b',
			status: 'R',
			oldPath: 'a',
			additions: 1,
			deletions: 2,
			binary: false,
			committed: true
		});
	});

	it('reads a diff', () => {
		expect(map.toFileDiff({ path: 'a', diff: 'd', truncated: false })).toEqual({
			path: 'a',
			diff: 'd',
			truncated: false
		});
	});

	it('reads a terminal session, busy or at its prompt', () => {
		const w = {
			id: 'abc',
			n: 2,
			repo: 'lib',
			dir: '/home/dev/lib',
			started_at: '2026-11-24T10:00:00Z',
			attached: 1,
			busy: true,
			command: 'opencode'
		};
		expect(map.toTerminalSession(w)).toEqual({
			id: 'abc',
			n: 2,
			repo: 'lib',
			dir: '/home/dev/lib',
			startedAt: '2026-11-24T10:00:00Z',
			attached: 1,
			busy: true,
			command: 'opencode'
		});
		expect(
			map.toTerminalSession({ ...w, busy: false, command: undefined, attached: 0 })
		).toMatchObject({ busy: false, command: '', attached: 0 });
	});
});

describe('the live agent stream', () => {
	it('reads a tool call defensively: it is open JSON', () => {
		expect(map.toAgentToolCall({})).toEqual({
			toolCallId: '',
			title: '',
			kind: 'other',
			status: '',
			input: undefined,
			output: undefined,
			locations: [],
			diffs: [],
			turn: undefined
		});
		expect(map.toAgentToolCall({ locations: 'x', diffs: 'y' })).toMatchObject({
			locations: [],
			diffs: []
		});
	});

	it('reads a tool call in full', () => {
		expect(
			map.toAgentToolCall({
				tool_call_id: 't',
				title: 'edit',
				kind: 'edit',
				status: 'done',
				input: 'i',
				output: 'o',
				locations: ['a'],
				diffs: [{ path: 'a', old_text: 'x', new_text: 'y' }, {}],
				turn: 'u'
			})
		).toEqual({
			toolCallId: 't',
			title: 'edit',
			kind: 'edit',
			status: 'done',
			input: 'i',
			output: 'o',
			locations: ['a'],
			diffs: [
				{ path: 'a', oldText: 'x', newText: 'y' },
				{ path: '', oldText: undefined, newText: '' }
			],
			turn: 'u'
		});
	});

	it.each(['message', 'thought', 'tool', 'turn_start', 'turn_end'])('keeps a %s delta', (kind) => {
		expect(map.toLiveDelta({ kind })?.kind).toBe(kind);
	});

	it.each([[{}], [{ kind: 'mystery' }]])('drops the delta %j', (raw) => {
		expect(map.toLiveDelta(raw)).toBeNull();
	});

	it('reads a delta, keeping an empty text: the agent wrote nothing yet', () => {
		expect(
			map.toLiveDelta({
				kind: 'tool',
				stage_id: 's',
				attempt: '2',
				text: '',
				tool: { title: 't' }
			})
		).toMatchObject({
			stageId: 's',
			attempt: 2,
			text: '',
			tool: { title: 't' },
			turn: undefined,
			segment: undefined
		});
		expect(map.toLiveDelta({ kind: 'message' })).toMatchObject({
			stageId: '',
			attempt: 0,
			text: undefined,
			tool: undefined
		});
	});
});

describe('model credentials', () => {
	it('reads a provider', () => {
		expect(
			map.toProviderInfo(
				wire<Wire.ProviderInfo>({
					id: 'p',
					name: 'n',
					key: true,
					login: false,
					sign_in: true,
					harnesses: null
				})
			)
		).toEqual({
			id: 'p',
			name: 'n',
			key: true,
			login: false,
			signIn: true,
			harnesses: [],
			custom: false,
			keyOptional: false
		});
		expect(
			map.toProviderInfo(
				wire<Wire.ProviderInfo>({
					id: 'custom-gpu',
					custom: true,
					key_optional: true,
					harnesses: []
				})
			)
		).toMatchObject({ custom: true, keyOptional: true });
	});

	it('reads a custom provider and its test', () => {
		expect(
			map.toCustomProvider(
				wire<Wire.CustomProvider>({
					id: 'custom-gpu',
					name: 'GPU',
					base_url: 'http://h/v1',
					key_required: true
				})
			)
		).toEqual({ id: 'custom-gpu', name: 'GPU', baseUrl: 'http://h/v1', keyRequired: true });
		expect(
			map.toCustomProviderTest(
				wire<Wire.CustomProviderTest>({ ok: false, error: 'down', models: null })
			)
		).toEqual({
			ok: false,
			error: 'down',
			models: [],
			warning: undefined
		});
		expect(
			map.toCustomProviderTest(
				wire<Wire.CustomProviderTest>({
					ok: true,
					error: '',
					warning: 'asks for a key',
					models: []
				})
			)
		).toEqual({ ok: true, error: undefined, models: [], warning: 'asks for a key' });
	});

	it('reads a credential, narrowing its kind and status', () => {
		expect(
			map.toCredential(wire<Wire.ProviderCredential>({ id: 'c', kind: 'mystery', created_at: AT }))
		).toMatchObject({
			kind: 'api_key',
			status: 'ok',
			account: undefined,
			error: undefined,
			createdAt: AT
		});
		expect(
			map.toCredential(
				wire<Wire.ProviderCredential>({
					kind: 'oauth',
					meta: {
						account: 'a',
						expires_at: 'e',
						last_refresh: 'r',
						status: 'disabled',
						error: 'x'
					}
				})
			)
		).toMatchObject({
			kind: 'oauth',
			account: 'a',
			expiresAt: 'e',
			lastRefresh: 'r',
			status: 'disabled',
			error: 'x'
		});
	});

	it('polls a pending sign-in every five seconds unless told otherwise', () => {
		expect(map.toSignInPending(wire<Wire.Pending>({ id: 'p' })).intervalSeconds).toBe(5);
		expect(
			map.toSignInPending(wire<Wire.Pending>({ interval_seconds: 2, user_code: 'c' }))
		).toMatchObject({ intervalSeconds: 2, userCode: 'c' });
	});
});

describe('skills', () => {
	const MAN = Uint8Array.of(77, 97, 110);

	it.each<[string, Uint8Array]>([
		['nothing', new Uint8Array()],
		['text', Uint8Array.of(104, 195, 169, 108)],
		['every byte', Uint8Array.from({ length: 256 }, (_, i) => i)],
		['more than one chunk', new Uint8Array(0x8000 * 2 + 3).fill(0xab)]
	])('carries %s through base64 unchanged', (_, bytes) => {
		expect(map.bytesFromBase64(map.base64FromBytes(bytes))).toEqual(bytes);
	});

	it('speaks standard base64', () => {
		expect(map.base64FromBytes(MAN)).toBe('TWFu');
		expect(map.bytesFromBase64('TWFu')).toEqual(MAN);
	});

	const skill = {
		id: 's',
		name: 'n',
		description: 'd',
		files: [{ path: 'a', sha256: 'h', size: 1, mode: 420 }],
		hash: 'h',
		created_at: AT,
		updated_at: AT
	};
	const source = {
		kind: 'github',
		url: 'u',
		host: '',
		owner: 'o',
		repo: 'r',
		ref: 'main',
		path: '',
		commit: 'c',
		fetched_at: AT
	};

	it('reads a skill and where it came from', () => {
		expect(map.toSkill(wire<Wire.Skill>({ ...skill, source }))).toEqual({
			id: 's',
			name: 'n',
			description: 'd',
			files: [{ path: 'a', sha256: 'h', size: 1, mode: 420 }],
			hash: 'h',
			source: {
				kind: 'github',
				url: 'u',
				host: undefined,
				owner: 'o',
				repo: 'r',
				ref: 'main',
				path: undefined,
				commit: 'c',
				fetchedAt: AT
			},
			createdAt: AT,
			updatedAt: AT
		});
		expect(map.toSkill(wire<Wire.Skill>({ files: null })).files).toEqual([]);
	});

	it('decodes a skill’s contents into bytes', () => {
		const d = map.toSkillDetail(
			wire<Wire.SkillDetail>({
				skill,
				contents: [{ path: 'a', content_b64: 'TWFu', mode: 420 }]
			})
		);
		expect(d.contents).toEqual([{ path: 'a', bytes: MAN, mode: 420 }]);
		expect(map.toSkillDetail(wire<Wire.SkillDetail>({ skill, contents: null })).contents).toEqual(
			[]
		);
	});

	it('reads a skillset, a version and a pin', () => {
		expect(
			map.toSkillset(wire<Wire.Skillset>({ id: 'x', head_seq: 3, skill_ids: null }))
		).toMatchObject({ id: 'x', headSeq: 3, skillIds: [], source: undefined });
		expect(
			map.toSkillsetVersion(
				wire<Wire.Version>({
					skillset_id: 'x',
					seq: 2,
					members: [{ skill_id: 's', name: 'n', files: null }]
				})
			)
		).toMatchObject({ skillsetId: 'x', seq: 2, members: [{ skillId: 's', files: [] }] });
		expect(map.toSkillsetPin({ id: 'x', name: 'n', seq: 1, hash: 'h' })).toEqual({
			id: 'x',
			name: 'n',
			seq: 1,
			hash: 'h'
		});
	});

	it('reads an import’s result and a refresh', () => {
		expect(map.toSkillImportResult(wire<Wire.ImportResult>({ skills: null }))).toEqual({
			skill: undefined,
			skillset: undefined,
			skills: [],
			warnings: []
		});
		expect(
			map.toSkillImportResult(
				wire<Wire.ImportResult>({ skill, skillset: { id: 'x' }, skills: [skill], warnings: ['w'] })
			)
		).toMatchObject({ skill: { id: 's' }, skillset: { id: 'x' }, warnings: ['w'] });
		expect(
			map.toSkillsetRefresh(wire<Wire.SkillsetRefreshResult>({ skillset: { id: 'x' } }))
		).toMatchObject({ skillset: { id: 'x' }, warnings: [] });
	});
});

describe('analytics', () => {
	it('reads the catalog, dropping aggs it does not know and narrowing types', () => {
		const c = map.toCatalog(
			wire<Wire.AnalyticsCatalog>({
				grains: [
					{
						id: 'attempts',
						label: 'Stage attempts',
						time_field: 'started_at',
						dimensions: [{ id: 'model', label: 'Model', type: 'text' }],
						measures: [
							{ id: 'cost_usd', label: 'Cost', type: 'usd', aggs: ['sum', 'p99', 'median'] }
						],
						derived: null
					},
					{ id: 'galaxies', label: '?', time_field: 'x', dimensions: null, measures: null }
				]
			})
		);
		expect(c.grains[0]).toEqual({
			id: 'attempts',
			label: 'Stage attempts',
			timeField: 'started_at',
			dimensions: [{ id: 'model', label: 'Model', type: 'text', aggs: [] }],
			measures: [{ id: 'cost_usd', label: 'Cost', type: 'usd', aggs: ['sum', 'median'] }],
			derived: []
		});
		expect(c.grains[1]).toMatchObject({ id: 'runs', dimensions: [], measures: [], derived: [] });
		expect(
			map.toCatalogField(wire<Wire.CatalogField>({ id: 'x', label: 'X', type: 'furlongs' })).type
		).toBe('text');
	});

	it('reads a result: null values stay null, null label maps become empty', () => {
		const r = map.toAnalyticsResult(
			wire<Wire.AnalyticsResult>({
				dims: [{ id: 'bucket', label: 'Week', type: 'time' }],
				measures: [{ id: 'cost_usd', label: 'Cost (p90)', type: 'usd' }],
				rows: [
					{ dims: ['2026-10-26'], values: [1.5], n: 7, small: false, score: 80 },
					{ dims: null, values: [null], n: 2, small: true, score: null }
				],
				labels: { project_id: { p1: 'Shop' }, flow_hash: null },
				truncated: true
			})
		);
		expect(r.rows).toEqual([
			{ dims: ['2026-10-26'], values: [1.5], n: 7, small: false, score: 80 },
			{ dims: [], values: [null], n: 2, small: true }
		]);
		expect(r.labels).toEqual({ project_id: { p1: 'Shop' }, flow_hash: {} });
		expect(r.truncated).toBe(true);
		expect(
			map.toAnalyticsResult(
				wire<Wire.AnalyticsResult>({ dims: null, measures: null, rows: null, labels: null })
			)
		).toMatchObject({ dims: [], measures: [], rows: [], labels: {} });
	});

	it('reads a dashboard’s panels, falling back visibly on an unknown viz, width or grain', () => {
		const d = map.toDashboard(
			wire<Wire.Dashboard>({
				id: 'builtin-overview',
				user_id: '',
				name: 'Overview',
				builtin: true,
				filters: ['flow_name'],
				created_at: AT,
				updated_at: AT,
				panels: [
					{
						id: 'p1',
						title: 'Weekly cost',
						viz: 'line',
						width: 6,
						query: {
							grain: 'runs',
							measures: [{ field: 'cost_usd', agg: 'sum' }],
							group_by: ['flow_name'],
							filters: [{ field: 'state', op: 'in', values: ['completed'] }],
							time: { bucket: 'week', from: AT, to: AT },
							order: { by: 'm0' },
							limit: 20,
							score: { scorecard: 'builtin-cheapest', baseline: ['a'] }
						}
					},
					{
						id: 'p2',
						title: 'Odd',
						viz: 'pie',
						width: 5,
						query: {
							grain: 'galaxies',
							measures: null,
							filters: [{ field: 'f', op: 'like', values: null }],
							time: { bucket: 'fortnight' },
							score: { scorecard: 's', baseline: [] }
						}
					}
				]
			})
		);
		expect(d).toMatchObject({ userId: undefined, builtin: true, filters: ['flow_name'] });
		expect(d.panels[0]).toEqual({
			id: 'p1',
			title: 'Weekly cost',
			viz: 'line',
			width: 6,
			query: {
				grain: 'runs',
				measures: [{ field: 'cost_usd', agg: 'sum' }],
				groupBy: ['flow_name'],
				filters: [{ field: 'state', op: 'in', values: ['completed'] }],
				time: { bucket: 'week', from: AT, to: AT },
				order: { by: 'm0', desc: false },
				limit: 20,
				score: { scorecard: 'builtin-cheapest', baseline: ['a'] }
			}
		});
		expect(d.panels[1]).toEqual({
			id: 'p2',
			title: 'Odd',
			viz: 'table',
			width: 12,
			query: {
				grain: 'runs',
				measures: [],
				groupBy: [],
				filters: [{ field: 'f', op: 'eq', values: [] }],
				time: {},
				score: { scorecard: 's' }
			}
		});
		expect(
			map.toDashboard(wire<Wire.Dashboard>({ id: 'd', user_id: 'u', filters: null, panels: null }))
		).toMatchObject({ userId: 'u', filters: [], panels: [] });
	});

	it('reads a dashboard’s version summary and a version, absent parts as none', () => {
		expect(
			map.toDashboardVersionSummary(
				wire<Wire.DashboardVersionSummary>({
					seq: 3,
					name: 'Mine',
					author_kind: 'assistant',
					author_id: 'u',
					author_handle: 'lu',
					restored_from: 1,
					created_at: AT,
					changed: ['panels'],
					panel_changes: { added: 1, removed: 2, changed: 3, reordered: true },
					oldest: true
				})
			)
		).toEqual({
			seq: 3,
			name: 'Mine',
			author: { kind: 'assistant', id: 'u', handle: 'lu' },
			restoredFrom: 1,
			createdAt: AT,
			changed: ['panels'],
			panelChanges: { added: 1, removed: 2, changed: 3, reordered: true },
			oldest: true
		});
		expect(
			map.toDashboardVersionSummary(
				wire<Wire.DashboardVersionSummary>({ seq: 1, name: 'M', created_at: AT })
			)
		).toMatchObject({ changed: [], oldest: false });
		const v = map.toDashboardVersion(
			wire<Wire.DashboardVersionView>({
				seq: 2,
				name: 'Old',
				filters: ['flow_name'],
				panels: [{ id: 'p', title: 'T', viz: 'bar', width: 3, query: { grain: 'runs' } }],
				author_kind: 'user',
				author_id: 'u',
				restored_from: 1,
				created_at: AT
			})
		);
		expect(v).toMatchObject({
			seq: 2,
			name: 'Old',
			filters: ['flow_name'],
			restoredFrom: 1,
			createdAt: AT,
			author: { kind: 'user', id: 'u' }
		});
		expect(v.panels[0]).toMatchObject({ id: 'p', viz: 'bar', width: 3 });
		expect(map.toDashboardVersion(wire<Wire.DashboardVersionView>({}))).toMatchObject({
			seq: 0,
			name: '',
			filters: [],
			panels: [],
			createdAt: ''
		});
	});

	it('reads a scorecard, an unknown direction as lower', () => {
		expect(
			map.toScorecard(
				wire<Wire.Scorecard>({
					id: 's',
					user_id: 'u',
					name: 'Cheap',
					builtin: false,
					created_at: AT,
					updated_at: AT,
					terms: [
						{ measure: { field: 'cost_usd', agg: 'median' }, direction: 'higher', weight: 1 },
						{ measure: { field: 'wall_ms', agg: 'fastest' }, direction: 'sideways', weight: 2 }
					]
				})
			)
		).toEqual({
			id: 's',
			userId: 'u',
			name: 'Cheap',
			builtin: false,
			createdAt: AT,
			updatedAt: AT,
			terms: [
				{ measure: { field: 'cost_usd', agg: 'median' }, direction: 'higher', weight: 1 },
				{ measure: { field: 'wall_ms' }, direction: 'lower', weight: 2 }
			]
		});
	});

	it('reads a drilled run and a dimension value, a missing label as the value', () => {
		expect(
			map.toDrillRun(
				wire<Wire.DrillRun>({
					run_id: 'r',
					title: 'T',
					flow_name: 'f',
					flow_hash: 'h',
					state: 'completed',
					archived: true,
					created_at: AT,
					wall_ms: 60000,
					cost_usd: 0.25
				})
			)
		).toEqual({
			runId: 'r',
			title: 'T',
			flowName: 'f',
			flowHash: 'h',
			state: 'completed',
			archived: true,
			createdAt: AT,
			wallMs: 60000,
			costUsd: 0.25
		});
		expect(map.toAnalyticsValue({ value: 'v', label: '' })).toEqual({ value: 'v', label: 'v' });
	});
});

describe('war room', () => {
	const aUnit = (over: object = {}) =>
		wire<Wire.SwarmUnit>({
			run_id: 'r1',
			project_id: 'p1',
			ticket_title: 'T',
			flow_name: 'f',
			state: 'running',
			created_at: AT,
			updated_at: AT,
			open_pings: 0,
			held: false,
			...over
		});

	it('reads a unit with its sample, its crew and the subagents in flight', () => {
		const sw = map.toSwarm(
			wire<Wire.Swarm>({
				at: AT,
				units: [
					aUnit({
						current_stage: 'build',
						phase: 'main',
						env_status: 'running',
						open_pings: 2,
						held: true,
						resources: {
							at: AT,
							cpu_perc: 150,
							cpus: 4,
							mem_used: 1,
							mem_limit: 2,
							net_rx: 0,
							net_tx: 0,
							pids: 9
						},
						crew: {
							stage_id: 'build',
							attempt: 2,
							harness: 'omp',
							agent: 'builder',
							since: AT,
							turn_active: true,
							tool: 'Read go.mod',
							subagents: [{ tool_call_id: 'c1', title: 'Scouts', count: 2, since: AT }]
						}
					})
				]
			})
		);
		expect(sw.at).toBe(AT);
		expect(sw.units[0]).toMatchObject({
			runId: 'r1',
			projectId: 'p1',
			title: 'T',
			state: 'running',
			currentStage: 'build',
			phase: 'main',
			envStatus: 'running',
			openPings: 2,
			held: true,
			resources: { cpuPerc: 150, cpus: 4, pids: 9 },
			crew: {
				stageId: 'build',
				attempt: 2,
				harness: 'omp',
				agent: 'builder',
				turnActive: true,
				tool: 'Read go.mod',
				subagents: [{ toolCallId: 'c1', title: 'Scouts', count: 2, since: AT }]
			}
		});
	});

	it('reads absent samples, crews and lists as absent, and an unknown state as pending', () => {
		const sw = map.toSwarm(
			wire<Wire.Swarm>({
				at: AT,
				units: [
					aUnit({ state: 'warping' }),
					aUnit({
						crew: {
							stage_id: 's',
							attempt: 1,
							harness: 'h',
							agent: 'a',
							since: AT,
							turn_active: false,
							subagents: null
						}
					})
				]
			})
		);
		expect(sw.units[0]).toMatchObject({ state: 'pending' });
		expect(sw.units[0].resources).toBeUndefined();
		expect(sw.units[0].crew).toBeUndefined();
		expect(sw.units[0].envStatus).toBeUndefined();
		expect(sw.units[1].crew).toMatchObject({ subagents: [], tool: undefined });
		expect(map.toSwarm(wire<Wire.Swarm>({ at: AT, units: null })).units).toEqual([]);
	});
});

describe('the runtime offer', () => {
	it('reads the default and each approved runtime with what it gives', () => {
		expect(
			map.toRuntimeOffer({
				offered: true,
				default: 'sysbox',
				approved: [
					{
						name: 'sysbox',
						capabilities: {
							nested_containers: true,
							nested_kubernetes: true,
							user_namespaces: false,
							contained: true
						}
					},
					{
						name: 'kata',
						capabilities: {
							nested_containers: true,
							nested_kubernetes: true,
							user_namespaces: true,
							contained: true
						},
						noSleep: 'a VM'
					}
				]
			})
		).toEqual({
			offered: true,
			default: 'sysbox',
			approved: [
				{
					name: 'sysbox',
					capabilities: {
						nestedContainers: true,
						nestedKubernetes: true,
						userNamespaces: false,
						contained: true
					},
					noSleep: undefined
				},
				{
					name: 'kata',
					capabilities: {
						nestedContainers: true,
						nestedKubernetes: true,
						userNamespaces: true,
						contained: true
					},
					noSleep: 'a VM'
				}
			],
			error: undefined
		});
	});

	it('reads none approved and an error', () => {
		expect(
			map.toRuntimeOffer({ offered: false, default: '', approved: null, error: 'bad' })
		).toEqual({ offered: false, default: '', approved: [], error: 'bad' });
	});
});

describe('views', () => {
	const at = { created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z' };

	it('reads a tickets view, its filters as set', () => {
		expect(
			map.toView({
				...at,
				id: 'v1',
				user_id: 'u1',
				kind: 'tickets',
				name: 'My TODO',
				position: 2,
				filters: {
					workshop: 'w1',
					text: 'login',
					done: 'open',
					tickets: {
						assignee: { me: true },
						project: 'ABC',
						statuses: ['To Do'],
						types: ['Bug'],
						labels: ['ui']
					}
				}
			})
		).toEqual({
			id: 'v1',
			kind: 'tickets',
			name: 'My TODO',
			position: 2,
			filters: {
				workshop: 'w1',
				text: 'login',
				done: 'open',
				tickets: {
					assignee: { me: true },
					project: 'ABC',
					statuses: ['To Do'],
					types: ['Bug'],
					labels: ['ui']
				}
			}
		});
	});

	it('reads a merge requests view, every person match and tri-state', () => {
		const v = map.toView({
			...at,
			id: 'v2',
			user_id: 'u1',
			kind: 'merge_requests',
			name: 'To review',
			position: 0,
			filters: {
				repo: 'docs',
				mrs: {
					state: 'merged',
					assignee: { name: 'ada' },
					author: { none: true },
					reviewer: { me: true },
					draft: 'no',
					approved: 'yes',
					target: 'main',
					labels: ['bug']
				}
			}
		});
		expect(v.kind).toBe('merge_requests');
		expect(v.filters).toEqual({
			repo: 'docs',
			done: '',
			mrs: {
				state: 'merged',
				assignee: { name: 'ada' },
				author: { none: true },
				reviewer: { me: true },
				draft: 'no',
				approved: 'yes',
				target: 'main',
				labels: ['bug']
			}
		});
	});

	it('reads empty and unknown values as unset', () => {
		const v = map.toView(
			wire<Wire.View>({
				id: 'v3',
				kind: 'tickets',
				name: 'x',
				position: 0,
				filters: {
					done: 'later',
					tickets: { assignee: {}, statuses: [], labels: null },
					mrs: { state: 'sideways', draft: 'maybe', approved: '' }
				}
			})
		);
		expect(v.filters).toEqual({
			done: '',
			tickets: {},
			mrs: { state: '', draft: '', approved: '' }
		});
		expect(map.toViewFilters(undefined)).toEqual({ done: '' });
	});

	it('reads the filters the host could not apply', () => {
		expect(map.toUnapplied({ filter: 'draft', reason: 'no draft filter' })).toEqual({
			filter: 'draft',
			reason: 'no draft filter'
		});
	});
});
