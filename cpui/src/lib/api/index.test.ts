import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type {
	AnalyticsQuery,
	DashboardDraft,
	ProjectDraft,
	RunInput,
	ScorecardDraft,
	TicketDraft
} from '$lib/domain';
import * as gen from './generated/sdk.gen';
import { client } from './generated/client.gen';
import { onUnauthorized } from './client';
import {
	busyRunOf,
	isInUse,
	isNotFound,
	api,
	analytics,
	ask,
	auth,
	automations,
	credentials,
	customProviders,
	egress,
	files,
	configurations,
	flows,
	integrations,
	notices,
	pings,
	projects,
	runs,
	assistant,
	skills,
	skillsets,
	system,
	tickets,
	users,
	views,
	workspace
} from './index';

vi.mock('./generated/sdk.gen');

type Sdk = typeof gen;
type SdkName = keyof Sdk;

const answer = (data: unknown) => ({
	data,
	error: undefined,
	response: { ok: true, status: 200, statusText: 'OK' }
});
const refused = (error: unknown, status = 409, statusText = 'Conflict') => ({
	data: undefined,
	error,
	response: { ok: false, status, statusText }
});

/** What the engine answers this SDK call with, for this test. */
const reply = (name: SdkName, value: unknown = answer(undefined)) => {
	const fn = vi.mocked(gen[name]) as unknown as ReturnType<typeof vi.fn>;
	fn.mockResolvedValue(value);
	return fn;
};

describe('a call that fails', () => {
	it('throws the engine’s own message', async () => {
		reply('getRun', refused({ error: 'run is gone' }));
		await expect(runs.get('r')).rejects.toThrow('run is gone');
	});

	it('throws a plain-text answer as it is', async () => {
		reply('getRun', refused('flat out no'));
		await expect(runs.get('r')).rejects.toThrow('flat out no');
	});

	it('falls back on the status for an answer with no message', async () => {
		reply('getRun', refused({}, 500, 'Internal Server Error'));
		await expect(runs.get('r')).rejects.toThrow('500 Internal Server Error');
	});

	it('says the engine is unreachable when there was no answer at all', async () => {
		reply('getRun', { data: undefined, error: {}, response: undefined });
		await expect(runs.get('r')).rejects.toThrow('the engine could not be reached');
	});

	it('treats a non-2xx with no error body as a failure', async () => {
		reply('abortRun', {
			data: undefined,
			error: undefined,
			response: { ok: false, status: 502, statusText: 'Bad Gateway' }
		});
		await expect(runs.abort('r')).rejects.toThrow('502 Bad Gateway');
	});

	it('throws for a call that returns nothing too', async () => {
		reply('abortRun', refused({ error: 'already over' }));
		await expect(runs.abort('r')).rejects.toThrow('already over');
	});
});

describe('a list the engine answers null', () => {
	it.each<[string, () => Promise<unknown[]>, SdkName]>([
		['runs', () => runs.list(), 'listRuns'],
		['phases', () => runs.phases('r'), 'getRunPhases'],
		['merge request status', () => runs.mrStatus('r'), 'getRunMrStatus'],
		['repos', () => workspace.repos('r'), 'getWorkspaceRepos'],
		['tree', () => workspace.tree('r'), 'getWorkspaceTree'],
		['path tree', () => workspace.pathTree('r', '/'), 'getWorkspacePathTree'],
		['terminal sessions', () => workspace.terminals('r'), 'listRunTerminals'],
		['denials', () => egress.denials('r'), 'listEgressDenials'],
		['run audit', () => egress.runAudit('r'), 'getRunEgressAudit'],
		['project audit', () => egress.projectAudit('p'), 'getProjectEgressAudit'],
		['pings', () => pings.list(), 'listPings'],
		['pending pings', () => pings.pending(), 'listPings'],
		['notices', () => notices.list(), 'listNotices'],
		['ticket comments', () => tickets.comments('p', 'K-1'), 'listWorkshopTicketComments'],
		[
			'an added comment’s thread',
			() => tickets.addComment('p', 'K-1', 'hi'),
			'addWorkshopTicketComment'
		],
		['projects', () => projects.list(), 'listProjects'],
		['branches', () => projects.branches('p'), 'listProjectBranches'],
		['ticket labels', () => projects.ticketLabels('p'), 'listWorkshopTicketLabels'],
		['merge request labels', () => projects.mrLabels('p'), 'listProjectMrLabels'],
		['views', () => views.list('tickets'), 'listMyViews'],
		['a new view order', () => views.reorder('tickets', []), 'reorderMyViews'],
		['secrets', () => projects.secrets('p'), 'listProjectSecrets'],
		['members', () => projects.members('p'), 'listMembers'],
		['permissions', () => auth.permissions(), 'listPermissions'],
		['providers', () => credentials.providers(), 'listProviders'],
		['credentials', () => credentials.list(), 'listCredentials'],
		['integrations', () => integrations.list(), 'listIntegrations'],
		['repos of one', () => integrations.repos('i'), 'listIntegrationRepos'],
		['models', () => integrations.models('i'), 'listIntegrationModels'],
		['library flows', () => flows.list(), 'listAllFlows'],
		['workshop flows', () => flows.inWorkshop('p'), 'listWorkshopFlows'],
		['templates', () => flows.templates(), 'listFlowTemplates'],
		['versions', () => flows.versions('f'), 'listFlowVersions'],
		['workshop versions', () => flows.workshopVersions('p', 'f'), 'listWorkshopFlowVersions'],
		['configurations', () => configurations.list('p'), 'listConfigurations'],
		['defaults', () => configurations.defaults('p'), 'listConfigurationDefaults'],
		['workshop harnesses', () => projects.harnesses('p'), 'listProjectHarnesses'],
		['harness models', () => projects.harnessModels('p', 'h'), 'listProjectHarnessModels'],
		['workshop skillsets', () => projects.skillsets('p'), 'listProjectSkillsets'],
		['kinds', () => system.kinds(), 'listKinds'],
		['actions', () => system.actions(), 'listActions'],
		['signals', () => system.signals(), 'listSignals'],
		['channels', () => system.channels(), 'listChannels'],
		['automations', () => automations.list('p'), 'listAutomations'],
		['tokens', () => auth.tokens(), 'listMyTokens'],
		['ssh keys', () => auth.sshKeys(), 'listMySshKeys'],
		['passkeys', () => auth.passkeys(), 'listMyPasskeys'],
		['assistant messages', () => assistant.messages('s'), 'listAssistantMessages'],
		['assistant repos', () => assistant.refresh('w'), 'refreshAssistantRepos'],
		['users', () => users.list(), 'listUsers'],
		['skills', () => skills.list(), 'listSkills'],
		['skillsets', () => skillsets.list(), 'listSkillsets'],
		['skillset versions', () => skillsets.versions('s'), 'listSkillsetVersions'],
		['dashboards', () => analytics.dashboards.list(), 'listDashboards'],
		['scorecards', () => analytics.scorecards.list(), 'listScorecards'],
		['dimension values', () => analytics.values('runs', 'flow_name'), 'analyticsValues'],
		['drilled runs', () => analytics.drill('runs', []), 'drillAnalytics']
	])('reads %s as none', async (_, call, name) => {
		reply(name, answer(null));
		await expect(call()).resolves.toEqual([]);
	});

	it.each<[string, () => Promise<unknown[]>, SdkName, unknown]>([
		['resources', () => runs.resources('r'), 'getRunResources', { samples: null }],
		[
			'a page of tickets',
			() => projects.tickets('p').then((p) => p.tickets),
			'listWorkshopTickets',
			{ tickets: null }
		],
		[
			'a page of tickets’ warnings',
			() => projects.tickets('p').then((p) => p.warnings),
			'listWorkshopTickets',
			{ tickets: null, warnings: null }
		],
		['merge requests', () => projects.mergeRequests('p'), 'listProjectMrs', { mrs: null }],
		[
			'merge requests’ warnings',
			() => projects.mergeRequestList('p').then((p) => p.warnings),
			'listProjectMrs',
			{ mrs: null, warnings: null }
		],
		[
			'a tracker’s statuses',
			() => integrations.statuses('i').then((l) => l.statuses),
			'listTrackerStatuses',
			{ statuses: null }
		],
		[
			'a workshop’s ticket statuses',
			() => projects.ticketStatuses('p').then((l) => l.statuses),
			'listWorkshopTicketStatuses',
			{ statuses: null }
		],
		[
			'a workshop’s ticket types',
			() => projects.ticketTypes('p'),
			'listWorkshopTicketTypes',
			{ types: null }
		],
		['uploads', () => files.upload([]), 'uploadAttachments', { attachments: null }],
		[
			'attachments made of snapshots',
			() => files.fromSnapshots(['s']),
			'attachSnapshots',
			{ attachments: null }
		],
		[
			'the artifacts library',
			() => files.snapshots().then((p) => p.snapshots),
			'listSnapshots',
			{ snapshots: null }
		],
		['egress defaults', () => egress.defaults(), 'getEgressDefaults', { domains: null }]
	])('reads %s nested in an object as none', async (_, call, name, body) => {
		reply(name, answer(body));
		await expect(call()).resolves.toEqual([]);
	});
});

describe('a call that may have nothing to say', () => {
	it.each<[string, () => Promise<unknown>, SdkName]>([
		['the workspace log', () => runs.workspaceLog('r'), 'getWorkspaceLog'],
		['the egress policy', () => egress.policy('r'), 'getRunEgressPolicy'],
		['the latest check', () => projects.latestEnvCheck('p'), 'getLatestEnvCheck'],
		['the build cache', () => projects.buildCache('p'), 'getBuildCache'],
		['the cached folders', () => projects.folderCaches('p'), 'getFolderCaches']
	])('answers null for %s when the engine refuses', async (_, call, name) => {
		reply(name, refused({ error: 'not here' }, 404));
		await expect(call()).resolves.toBeNull();
	});

	it.each<[string, () => Promise<unknown>, SdkName]>([
		['the egress policy', () => egress.policy('r'), 'getRunEgressPolicy'],
		['the latest check', () => projects.latestEnvCheck('p'), 'getLatestEnvCheck'],
		['the build cache', () => projects.buildCache('p'), 'getBuildCache'],
		['the cached folders', () => projects.folderCaches('p'), 'getFolderCaches']
	])('answers null for %s when the answer is empty', async (_, call, name) => {
		reply(name, answer(undefined));
		await expect(call()).resolves.toBeNull();
	});

	it('maps what it does get', async () => {
		reply('getRunEgressPolicy', answer({ mode: 'deny', domains: ['a'] }));
		await expect(egress.policy('r')).resolves.toEqual({
			mode: 'deny',
			domains: ['a'],
			blockedDomains: []
		});
		reply('getBuildCache', answer({ available: true, bytes: 2 }));
		await expect(projects.buildCache('p')).resolves.toEqual({ available: true, bytes: 2 });
		reply('getFolderCaches', answer({ available: true, bytes: 2, caches: [], misses: {} }));
		await expect(projects.folderCaches('p')).resolves.toEqual({
			available: true,
			bytes: 2,
			caches: [],
			misses: {}
		});
		reply('getLatestEnvCheck', answer({ id: 'c', status: 'pass' }));
		await expect(projects.latestEnvCheck('p')).resolves.toMatchObject({ id: 'c', status: 'pass' });
		reply('getWorkspaceLog', answer({ data: 'log text', start: 2, end: 10, size: 12 }));
		await expect(runs.workspaceLog('r', { from: 2, n: 10 })).resolves.toEqual({
			text: 'log text',
			start: 2,
			end: 10,
			size: 12
		});
	});
});

describe('what each call sends', () => {
	it.each<[string, () => Promise<unknown>, SdkName, unknown]>([
		['abort', () => runs.abort('r'), 'abortRun', { path: { id: 'r' }, body: { archive: false } }],
		[
			'an abort that archives',
			() => runs.abort('r', { archive: true }),
			'abortRun',
			{ path: { id: 'r' }, body: { archive: true } }
		],
		['pause', () => runs.pause('r'), 'pauseRun', { path: { id: 'r' } }],
		['play', () => runs.play('r'), 'playRun', { path: { id: 'r' } }],
		['archive', () => runs.archive('r'), 'archiveRun', { path: { id: 'r' } }],
		['retry', () => runs.retry('r'), 'retryRun', { path: { id: 'r' } }],
		[
			'a take-over',
			() => runs.takeOver('r', true),
			'takeOverRun',
			{ path: { id: 'r' }, body: { force: true } }
		],
		[
			'a passive take-over',
			() => runs.takeOver('r', false),
			'takeOverRun',
			{ path: { id: 'r' }, body: { force: false } }
		],
		['release', () => runs.release('r'), 'releaseRun', { path: { id: 'r' } }],
		[
			'a rebuild',
			() => runs.rebuild('r'),
			'rebuildWorkspace',
			{ path: { id: 'r' }, body: { no_cache: false } }
		],
		[
			'a rebuild from scratch',
			() => runs.rebuild('r', true),
			'rebuildWorkspace',
			{ path: { id: 'r' }, body: { no_cache: true } }
		],
		[
			'a phase start, on no subject',
			() => runs.startPhase('r', 'w'),
			'startPhase',
			{ path: { id: 'r', phase: 'w' }, body: {} }
		],
		[
			'a phase start, on a subject',
			() => runs.startPhase('r', 'w', 'repo'),
			'startPhase',
			{ path: { id: 'r', phase: 'w' }, body: { subject: 'repo' } }
		],
		[
			'the Ask model',
			() => api.ask.setModel('r', 'm'),
			'setAskModel',
			{ path: { id: 'r' }, body: { model: 'm' } }
		],
		[
			'the Ask model of a session',
			() => api.ask.setModel('r', 'm', 's1'),
			'setAskModel',
			{ path: { id: 'r' }, body: { model: 'm', thread_id: 's1' } }
		],
		[
			'a ticket removal, its key one escaped segment',
			() => tickets.remove('p', 'grp/app#12'),
			'deleteWorkshopTicket',
			{ path: { id: 'p', key: 'grp/app#12' } }
		],
		[
			'an integration removal',
			() => integrations.remove('i'),
			'deleteIntegration',
			{ path: { id: 'i' } }
		],
		['a project removal', () => projects.remove('p'), 'deleteProject', { path: { id: 'p' } }],
		[
			'a member’s removal',
			() => projects.removeMember('p', 'u'),
			'removeMember',
			{ path: { id: 'p', uid: 'u' } }
		],
		['leaving a workshop', () => projects.leave('p'), 'leaveProject', { path: { id: 'p' } }],
		[
			'a check’s cancel',
			() => projects.cancelEnvCheck('c'),
			'cancelEnvCheck',
			{ path: { id: 'c' } }
		],
		[
			'the cache’s clearing',
			() => projects.clearBuildCache('p'),
			'clearBuildCache',
			{ path: { id: 'p' } }
		],
		[
			'a cached folder’s clearing',
			() => projects.clearFolderCache('p', 'npm'),
			'clearFolderCache',
			{ path: { id: 'p', name: 'npm' } }
		],
		[
			'every cached folder’s clearing',
			() => projects.clearFolderCache('p'),
			'clearFolderCaches',
			{ path: { id: 'p' } }
		],
		[
			'a secret’s removal',
			() => projects.deleteSecret('p', 's'),
			'deleteProjectSecret',
			{ path: { id: 'p', name: 's' } }
		],
		[
			'a credential’s removal',
			() => credentials.remove('c'),
			'deleteCredential',
			{ path: { id: 'c' } }
		],
		[
			'an integration’s removal',
			() => integrations.remove('i'),
			'deleteIntegration',
			{ path: { id: 'i' } }
		],
		[
			'a configuration’s removal',
			() => configurations.remove('p', 'c'),
			'deleteConfiguration',
			{ path: { id: 'p', cid: 'c' } }
		],
		[
			'a default’s removal',
			() => configurations.removeDefault('p', 'ticket', 'fix'),
			'deleteConfigurationDefault',
			{ path: { id: 'p' }, query: { kind: 'ticket', type: 'fix' } }
		],
		[
			'a channel’s removal',
			() => system.removeChannel('c'),
			'deleteChannel',
			{ path: { id: 'c' } }
		],
		[
			'an automation’s removal',
			() => automations.remove('p', 'a'),
			'deleteAutomation',
			{ path: { id: 'p', aid: 'a' } }
		],
		[
			'a password change',
			() => auth.changePassword('old', 'new'),
			'changeMyPassword',
			{ body: { current: 'old', password: 'new' } }
		],
		['a token’s revoking', () => auth.revokeToken('t'), 'deleteMyToken', { path: { id: 't' } }],
		['an SSH key’s removal', () => auth.removeSshKey('k'), 'deleteMySshKey', { path: { id: 'k' } }],
		[
			'a passkey’s removal',
			() => auth.removePasskey('k'),
			'deleteMyPasskey',
			{ path: { id: 'k' } }
		],
		[
			'a terminal sign-in’s approval',
			() => auth.approveCliLogin('ABCD-EFGH'),
			'approveCliLogin',
			{ path: { code: 'ABCD-EFGH' } }
		],
		[
			'a terminal sign-in’s denial',
			() => auth.denyCliLogin('ABCD-EFGH'),
			'denyCliLogin',
			{ path: { code: 'ABCD-EFGH' } }
		],
		[
			'a password reset',
			() => users.resetPassword('u', 'p'),
			'resetUserPassword',
			{ path: { id: 'u' }, body: { password: 'p' } }
		],
		['a skill’s removal', () => skills.remove('s'), 'deleteSkill', { path: { id: 's' } }],
		['a skillset’s removal', () => skillsets.remove('s'), 'deleteSkillset', { path: { id: 's' } }],
		[
			'a dashboard’s removal',
			() => analytics.dashboards.remove('d'),
			'deleteDashboard',
			{ path: { id: 'd' } }
		],
		[
			'a scorecard’s removal',
			() => analytics.scorecards.remove('s'),
			'deleteScorecard',
			{ path: { id: 's' } }
		],
		[
			'a terminal session’s closing',
			() => workspace.closeTerminal('r', 's1'),
			'closeRunTerminal',
			{ path: { id: 'r', session: 's1' } }
		]
	])('sends %s', async (_, call, name, args) => {
		const fn = reply(name);
		await expect(call()).resolves.toBeUndefined();
		expect(fn).toHaveBeenCalledWith(args);
	});

	it('logs out with nothing to say', async () => {
		const fn = reply('logout');
		await auth.logout();
		expect(fn).toHaveBeenCalledWith();
	});

	it.each<[string, RunInput | undefined, unknown]>([
		['nothing', undefined, {}],
		[
			'blanks, left out',
			{ flow: '', goal: '', sourceBranch: '', attachmentIds: [], params: {} },
			{}
		],
		[
			'everything',
			{
				flow: 'f',
				goal: 'g',
				sourceBranch: 'main',
				attachmentIds: ['a'],
				params: { p: '1' },
				mr: { iid: 3, repo: 'r' },
				skillsets: [{ id: 's', seq: 2 }, { id: 't' }]
			},
			{
				flow: 'f',
				goal: 'g',
				source_branch: 'main',
				attachment_ids: ['a'],
				params: { p: '1' },
				mr: { iid: 3, repo: 'r' },
				skillsets: [{ id: 's', seq: 2 }, { id: 't' }]
			}
		],
		['a merge request of the one repository', { mr: { iid: 3 } }, { mr: { iid: 3 } }],
		// A rerun's [] clears the original's skillsets; absent keeps them.
		['no skillsets, on purpose', { skillsets: [] }, { skillsets: [] }]
	])('starts a run with %s', async (_, input, body) => {
		const start = reply('startWorkshopTicketRun', answer({ run_id: 'new' }));
		await expect(tickets.startRun('p', 'K-1', input)).resolves.toBe('new');
		expect(start).toHaveBeenCalledWith({ path: { id: 'p', key: 'K-1' }, body });
		const again = reply('rerunRun', answer({ run_id: 'newer' }));
		await expect(runs.rerun('r', input)).resolves.toBe('newer');
		expect(again).toHaveBeenCalledWith({ path: { id: 'r' }, body });
	});

	// The plan's rule: a start sends skillsets iff the person touched the picker.
	// Absent means the configuration's; [] means none — and the four paths alike.
	describe('every start', () => {
		const paths: [string, SdkName, (o: RunInput) => Promise<unknown>][] = [
			['a ticket', 'startWorkshopTicketRun', (o) => tickets.startRun('p', 'K-1', o)],
			['a rerun', 'rerunRun', (o) => runs.rerun('r', o)],
			['a merge request', 'startMrRun', (o) => projects.startRunOnMR('p', 1, o)],
			['nothing', 'startNothingRun', (o) => projects.startRunOnNothing('p', o)]
		];
		it.each(paths)('on %s omits skillsets left untouched', async (_, name, start) => {
			const fn = reply(name, answer({ run_id: 'x' }));
			await start({ configuration: 'c1' });
			// Strict: a skillsets key holding undefined would fail too.
			expect(fn.mock.lastCall?.[0].body).toStrictEqual({ configuration: 'c1' });
		});

		it.each(paths)('on %s sends an emptied list as []', async (_, name, start) => {
			const fn = reply(name, answer({ run_id: 'x' }));
			await start({ skillsets: [] });
			expect(fn.mock.lastCall?.[0].body).toStrictEqual({ skillsets: [] });
		});

		it.each(paths)('on %s sends a picked list with its pins', async (_, name, start) => {
			const fn = reply(name, answer({ run_id: 'x' }));
			await start({ configuration: 'c1', skillsets: [{ id: 's', seq: 2 }, { id: 't' }] });
			expect(fn.mock.lastCall?.[0].body).toStrictEqual({
				configuration: 'c1',
				skillsets: [{ id: 's', seq: 2 }, { id: 't' }]
			});
		});
	});

	it('filters runs', async () => {
		const fn = reply('listRuns', answer([]));
		await runs.list({ project: 'p', ticket: 't' });
		expect(fn).toHaveBeenCalledWith({ query: { project: 'p', ticket: 't' } });
	});

	it('asks for a log’s tail, 200 lines or the 64k of a stage unless told', async () => {
		const service = reply('getRunServiceLogs', answer('out'));
		await expect(runs.serviceLog('r', 's')).resolves.toBe('out');
		expect(service).toHaveBeenCalledWith({ path: { id: 'r', name: 's' }, query: { tail: 200 } });
		const stage = reply('getStageLog', answer('out'));
		await expect(runs.stageLog('r', 's')).resolves.toBe('out');
		expect(stage).toHaveBeenCalledWith({ path: { id: 'r', stage: 's' }, query: { n: 65536 } });
	});

	it('answers a port’s URL, and a message’s id', async () => {
		reply('exposeRunPort', answer({ port: 80, url: 'u', extra: 1 }));
		await expect(runs.exposePort('r', 80)).resolves.toEqual({ port: 80, url: 'u' });
		reply('sendRunMessage', answer({ message_id: 'm' }));
		await expect(runs.sendMessage('r', 'hi')).resolves.toBe('m');
		const send = reply('sendRunMessage', answer({ message_id: 'm' }));
		await runs.sendMessage('r', 'hi', []);
		expect(send).toHaveBeenLastCalledWith({ path: { id: 'r' }, body: { text: 'hi' } });
		await runs.sendMessage('r', '', ['a1']);
		expect(send).toHaveBeenLastCalledWith({
			path: { id: 'r' },
			body: { text: '', attachment_ids: ['a1'] }
		});
		reply('openEditor', answer({ url: 'e' }));
		await expect(runs.openEditor('r')).resolves.toBe('e');
	});

	it.each<[string, (id: string, name: string) => Promise<unknown>, SdkName]>([
		['start', runs.startService, 'startRunService'],
		['restart', runs.restartService, 'restartRunService'],
		['stop', runs.stopService, 'stopRunService']
	])('answers a service’s %s with its status', async (_, call, name) => {
		const fn = reply(name, answer({ name: 's', state: 'healthy' }));
		await expect(call('r', 's')).resolves.toMatchObject({ name: 's', state: 'healthy' });
		expect(fn).toHaveBeenCalledWith({ path: { id: 'r', name: 's' } });
	});

	describe('a ping’s answer', () => {
		it('sends a bare answer with nothing else', async () => {
			const fn = reply('answerPing');
			await pings.answer('p', {
				answer: 'approve',
				feedback: '',
				attachmentIds: [],
				review: [],
				curated: {}
			});
			expect(fn).toHaveBeenCalledWith({ path: { pid: 'p' }, body: { answer: 'approve' } });
		});

		it('sends what the person said, in the wire’s words', async () => {
			const fn = reply('answerPing');
			await pings.answer('p', {
				answer: 'accept',
				feedback: 'note',
				content: { a: 1 },
				attachmentIds: ['x'],
				review: [{ path: 'a', body: 'b', startLine: 2, attachmentIds: [] }],
				curated: { 'r.yaml': { items: [{ item: 'notes/0', keep: false }] } }
			});
			expect(fn).toHaveBeenCalledWith({
				path: { pid: 'p' },
				body: {
					answer: 'accept',
					feedback: 'note',
					content: { a: 1 },
					attachment_ids: ['x'],
					review: [{ path: 'a', body: 'b', start_line: 2, end_line: 2 }],
					curated: { 'r.yaml': { items: [{ item: 'notes/0', keep: false }] } }
				}
			});
		});

		it('lists the pending by default', async () => {
			const fn = reply('listPings', answer([]));
			await pings.list();
			expect(fn).toHaveBeenCalledWith({ query: { status: 'pending', limit: 100 } });
		});
	});

	describe('a ticket', () => {
		const detail = { key: 'K-1', source: { id: 'i', kind: 'internal', name: 'Mine' } };

		it('creates one on the workshop, every edited field on the wire', async () => {
			const fn = reply('createWorkshopTicket', answer(detail));
			const draft: TicketDraft = { title: 'T', goal: 'G' };
			await expect(tickets.create('p', draft)).resolves.toMatchObject({
				key: 'K-1',
				source: { id: 'i', kind: 'internal', name: 'Mine' }
			});
			expect(fn).toHaveBeenCalledWith({
				path: { id: 'p' },
				body: { title: 'T', goal: 'G', base_branch: '', change_type: '', attachment_ids: [] }
			});
		});

		it('sends a status, type and labels only when it has them', async () => {
			const fn = reply('createWorkshopTicket', answer(detail));
			await tickets.create('p', {
				title: 'T',
				goal: 'G',
				statusId: 's',
				typeId: 'y',
				labels: ['ui']
			});
			expect(fn.mock.lastCall?.[0].body).toMatchObject({
				status_id: 's',
				type_id: 'y',
				labels: ['ui']
			});
			await tickets.create('p', { title: 'T', goal: 'G', statusId: '', typeId: '', labels: [] });
			expect(fn.mock.lastCall?.[0].body).toEqual({
				title: 'T',
				goal: 'G',
				base_branch: '',
				change_type: '',
				attachment_ids: []
			});
		});

		it('edits one by its workshop and key', async () => {
			const fn = reply('updateWorkshopTicket', answer(detail));
			await tickets.update('p', 'K-1', {
				title: 'T',
				goal: 'G',
				baseBranch: 'b',
				changeType: 'fix',
				attachmentIds: ['a']
			});
			expect(fn).toHaveBeenCalledWith({
				path: { id: 'p', key: 'K-1' },
				body: {
					title: 'T',
					goal: 'G',
					base_branch: 'b',
					change_type: 'fix',
					attachment_ids: ['a']
				}
			});
		});

		it('moves it by a status name, labels it and comments on it through its tracker', async () => {
			const status = reply('setWorkshopTicketStatus', answer(detail));
			await expect(tickets.setStatus('p', 'K-1', 'In Review')).resolves.toMatchObject({
				key: 'K-1'
			});
			expect(status).toHaveBeenCalledWith({
				path: { id: 'p', key: 'K-1' },
				body: { status: 'In Review' }
			});
			const labels = reply('setWorkshopTicketLabels', answer(detail));
			await tickets.setLabels('p', 'K-1', ['a', 'b']);
			expect(labels).toHaveBeenCalledWith({
				path: { id: 'p', key: 'K-1' },
				body: { labels: ['a', 'b'] }
			});
			const add = reply(
				'addWorkshopTicketComment',
				answer([{ id: 'c', author: 'me', body_md: 'hi', created_at: 'a', updated_at: 'a' }])
			);
			await expect(tickets.addComment('p', 'K-1', 'hi')).resolves.toMatchObject([
				{ id: 'c', bodyMd: 'hi', origin: 'remote' }
			]);
			expect(add).toHaveBeenCalledWith({ path: { id: 'p', key: 'K-1' }, body: { body: 'hi' } });
		});

		it('sends an assistant’s fill as assisted, and nothing otherwise', async () => {
			const fn = reply('updateWorkshopTicket', answer(detail));
			await tickets.update('p', 'K-1', { title: 'T', goal: 'G', assisted: true });
			expect(fn.mock.lastCall?.[0].body).toMatchObject({ assisted: true });
			await tickets.update('p', 'K-1', { title: 'T', goal: 'G', assisted: false });
			expect(fn.mock.lastCall?.[0].body).not.toHaveProperty('assisted');
		});

		it('lists, reads and restores its versions by seq', async () => {
			const list = reply(
				'listWorkshopTicketVersions',
				answer([{ seq: 2, title: 'T', author_kind: 'run', author_id: 'r', created_at: 'a' }])
			);
			await expect(tickets.versions('p', 'K-1')).resolves.toMatchObject([
				{ seq: 2, author: { kind: 'run', id: 'r' } }
			]);
			expect(list).toHaveBeenCalledWith({ path: { id: 'p', key: 'K-1' } });
			const one = reply('getWorkshopTicketVersion', answer({ seq: 1, goal: 'g' }));
			await expect(tickets.version('p', 'K-1', 1)).resolves.toMatchObject({ seq: 1, goal: 'g' });
			expect(one).toHaveBeenCalledWith({ path: { id: 'p', key: 'K-1', seq: '1' } });
			const restore = reply('restoreWorkshopTicketVersion', answer(detail));
			await expect(tickets.restore('p', 'K-1', 1)).resolves.toMatchObject({ key: 'K-1' });
			expect(restore).toHaveBeenCalledWith({ path: { id: 'p', key: 'K-1', seq: '1' } });
		});

		it('reads its comments, from the tracker now only when asked', async () => {
			const fn = reply('listWorkshopTicketComments', answer([]));
			await tickets.comments('p', 'K-1');
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p', key: 'K-1' }, query: undefined });
			await tickets.comments('p', 'K-1', { refresh: true });
			expect(fn).toHaveBeenLastCalledWith({
				path: { id: 'p', key: 'K-1' },
				query: { refresh: '1' }
			});
		});

		it('reads its files, ours and the remote issue’s', async () => {
			const fn = reply(
				'getWorkshopTicketAttachments',
				answer({ attachments: [{ id: 'a' }], remote: [{ filename: 'r.png' }] })
			);
			await expect(tickets.attachments('p', 'K-1')).resolves.toMatchObject({
				attachments: [{ id: 'a' }],
				remote: [{ filename: 'r.png' }]
			});
			expect(fn).toHaveBeenCalledWith({ path: { id: 'p', key: 'K-1' } });
		});

		it('reads a record by its id, with the workshops it shows in', async () => {
			const fn = reply(
				'getTicketRecord',
				answer({ ticket: { id: 't' }, key: 'K-1', workshops: [{ id: 'p', name: 'shop' }] })
			);
			await expect(tickets.get('t')).resolves.toMatchObject({
				ticket: { id: 't' },
				key: 'K-1',
				workshops: [{ id: 'p', name: 'shop' }]
			});
			expect(fn).toHaveBeenCalledWith({ path: { id: 't' } });
		});
	});

	describe('a workshop’s tickets', () => {
		it('asks for the first open page by default, nothing else on the wire', async () => {
			const fn = reply('listWorkshopTickets', answer({ tickets: [{ key: 'K-1' }], next: 'c2' }));
			await expect(projects.tickets('p')).resolves.toMatchObject({
				tickets: [{ key: 'K-1' }],
				next: 'c2'
			});
			expect(fn).toHaveBeenCalledWith({ path: { id: 'p' }, query: {} });
		});

		it('passes the query, done filter, cursor, page size and refresh on', async () => {
			const fn = reply('listWorkshopTickets', answer({ tickets: null, next: '' }));
			await projects.tickets('p', {
				q: 'invoice',
				done: 'any',
				cursor: 'c2',
				limit: 50,
				refresh: true
			});
			expect(fn).toHaveBeenCalledWith({
				path: { id: 'p' },
				query: { q: 'invoice', done: 'any', cursor: 'c2', limit: 50, refresh: '1' }
			});
		});

		it('passes a view and its filters on, lists repeated, and reads the warnings', async () => {
			const warning = { filter: 'assignee', reason: 'the internal tracker has no assignee' };
			const fn = reply(
				'listWorkshopTickets',
				answer({ tickets: null, next: '', warnings: [warning] })
			);
			await expect(
				projects.tickets('p', {
					view: 'v1',
					done: 'open',
					assignee: '@me',
					project: 'ABC',
					status: ['To Do', 'Doing'],
					type: ['Bug'],
					label: ['ui']
				})
			).resolves.toMatchObject({ warnings: [warning] });
			expect(fn).toHaveBeenCalledWith({
				path: { id: 'p' },
				query: {
					view: 'v1',
					done: 'open',
					assignee: '@me',
					project: 'ABC',
					status: ['To Do', 'Doing'],
					type: ['Bug'],
					label: ['ui']
				}
			});
		});

		it('says a filter cleared over a view’s, and leaves one not given off', async () => {
			const fn = reply('listWorkshopTickets', answer({ tickets: null, next: '' }));
			await projects.tickets('p', { view: 'v1', q: '', label: [], assignee: '' });
			// An empty list goes as one empty value: the serializer drops [].
			expect(fn).toHaveBeenCalledWith({
				path: { id: 'p' },
				query: { view: 'v1', q: '', label: [''], assignee: '' }
			});
			await projects.tickets('p', { view: 'v1' });
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p' }, query: { view: 'v1' } });
		});

		it('reads the source’s labels', async () => {
			const fn = reply('listWorkshopTicketLabels', answer(['bug', 'ui']));
			await expect(projects.ticketLabels('p')).resolves.toEqual(['bug', 'ui']);
			expect(fn).toHaveBeenCalledWith({ path: { id: 'p' } });
		});

		it('reads one ticket by its key, from the tracker now only when asked', async () => {
			const fn = reply(
				'getWorkshopTicket',
				answer({ key: 'K-1', internal: true, source: { id: 'i', kind: 'internal', name: 'M' } })
			);
			await expect(projects.ticket('p', 'K-1')).resolves.toMatchObject({
				key: 'K-1',
				internal: true
			});
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p', key: 'K-1' }, query: undefined });
			await projects.ticket('p', 'K-1', { refresh: true });
			expect(fn).toHaveBeenLastCalledWith({
				path: { id: 'p', key: 'K-1' },
				query: { refresh: '1' }
			});
		});
	});

	describe('a project', () => {
		const wireProject = {
			id: 'p',
			name: 'dev',
			repo_account_id: 'acc',
			provisioner_id: 'prov',
			harness_ids: ['h'],
			repo: {
				url: 'u',
				locator: 'l',
				default_branch: 'main',
				agents_md_path: 'AGENTS.md',
				branch_format: '{ticket_number}/{ticket_title}'
			},
			repos: [{ name: 'n', url: 'v', locator: 'm', default_branch: 'dev' }],
			commands: { test: 'make test' },
			workspace: {
				extra_domains: ['a'],
				denied_domains: ['b'],
				blocked_domains: ['c'],
				egress_allowed_cidrs: ['10.0.0.0/8'],
				egress_allowed_ports: [22],
				code_server_extensions: ['e'],
				services: [
					{
						name: 's',
						start: 'run',
						description: 'd',
						stop: 'halt',
						health: { http: '/h', tcp: 80, command: 'c', timeout: '1s', interval: '2s' },
						ports: [
							{ port: 80, label: 'l', path: '/p' },
							{ port: 5432, protocol: 'tcp' }
						]
					}
				],
				browser: { enabled: true },
				docker: true,
				size: { milli_cpu: 2500, memory_mib: 6144 },
				runtime: 'sysbox',
				definition: 'custom',
				custom: 'version: 1\n# kept\n',
				egress_mode: 'deny',
				env: { NX_PARALLEL: '${APO_CPUS}' },
				caches: [{ name: 'npm', path: '~/.npm', max_size: '2GiB' }],
				editor: {
					theme: 't',
					font_size: 12,
					tab_size: 2,
					format_on_save: true,
					word_wrap: false,
					trust_workspace: true
				}
			},
			ticket_source_id: 'jira',
			created_at: 'c',
			updated_at: 'u'
		};

		it('sends back everything it read: a save replaces the whole project', async () => {
			reply('getProject', answer(wireProject));
			const fn = reply('updateProject', answer(wireProject));
			const draft = await projects.get('p');
			await projects.update('p', draft as ProjectDraft);
			const { id: _id, created_at: _c, updated_at: _u, ...request } = wireProject;
			expect(fn).toHaveBeenCalledWith({ path: { id: 'p' }, body: request });
		});

		it('leaves a service’s empty optionals off the wire', async () => {
			const fn = reply('createProject', answer({ id: 'p' }));
			const draft = await (async () => {
				reply('getProject', answer(wireProject));
				return projects.get('p');
			})();
			draft.workspace.services = [{ name: 's', start: 'run', ports: [] }];
			await projects.create(draft as ProjectDraft);
			const body = fn.mock.calls[0][0].body;
			expect(body.workspace.services).toEqual([{ name: 's', start: 'run' }]);
		});

		it('sends the provisioner’s default as no runtime', async () => {
			const fn = reply('createProject', answer({ id: 'p' }));
			reply('getProject', answer({ ...wireProject, workspace: { runtime: '' } }));
			const draft = await projects.get('p');
			await projects.create(draft as ProjectDraft);
			expect(fn.mock.calls[0][0].body.workspace.runtime).toBeUndefined();
		});

		it('leaves an unset egress mode out', async () => {
			const fn = reply('createProject', answer({ id: 'p' }));
			const draft = await (async () => {
				reply('getProject', answer({ ...wireProject, workspace: {} }));
				return projects.get('p');
			})();
			await projects.create(draft as ProjectDraft);
			expect(fn.mock.calls[0][0].body.workspace).not.toHaveProperty('egress_mode');
		});

		it('starts a run on a merge request, its number a path segment', async () => {
			const fn = reply('startMrRun', answer({ run_id: 'r' }));
			await expect(
				projects.startRunOnMR('p', 12, {
					flow: 'f',
					repo: 'x',
					params: { a: '1' },
					skillsets: [{ id: 's1', seq: 2 }, { id: 's2' }]
				})
			).resolves.toEqual({ runId: 'r' });
			expect(fn).toHaveBeenCalledWith({
				path: { id: 'p', iid: '12' },
				body: {
					flow: 'f',
					repo: 'x',
					params: { a: '1' },
					skillsets: [{ id: 's1', seq: 2 }, { id: 's2' }]
				}
			});
			await projects.startRunOnMR('p', 12, { params: {} });
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p', iid: '12' }, body: {} });
		});

		it('starts a run on nothing, sending only what was said', async () => {
			const fn = reply('startNothingRun', answer({ run_id: 'r' }));
			await expect(
				projects.startRunOnNothing('p', {
					flow: 'sandbox',
					title: '  Poke at it ',
					branch: 'dev',
					onBranch: true,
					params: { a: '1' },
					skillsets: [{ id: 's1', seq: 2 }, { id: 's2' }]
				})
			).resolves.toEqual({ runId: 'r' });
			expect(fn).toHaveBeenCalledWith({
				path: { id: 'p' },
				body: {
					flow: 'sandbox',
					title: 'Poke at it',
					branch: 'dev',
					on_branch: true,
					params: { a: '1' },
					skillsets: [{ id: 's1', seq: 2 }, { id: 's2' }]
				}
			});
			await projects.startRunOnNothing('p', { title: '  ', params: {}, onBranch: false });
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p' }, body: {} });
			await projects.startRunOnNothing('p', { newBranch: ' spike/cache ' });
			expect(fn).toHaveBeenLastCalledWith({
				path: { id: 'p' },
				body: { new_branch: 'spike/cache' }
			});
			await projects.startRunOnNothing('p', { newBranch: '  ' });
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p' }, body: {} });
			await projects.startRunOnNothing('p');
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p' }, body: {} });
		});

		it('reads one merge request, by repository only when told', async () => {
			const info = { ref: { IID: 3, URL: 'u' }, title: 't', author: 'a', source: 's', target: 'm' };
			const fn = reply('getProjectMr', answer({ mr: { ...info, body: 'why' }, runs: 1 }));
			await expect(projects.mergeRequest('p', 3)).resolves.toMatchObject({
				mr: { iid: 3, body: 'why' },
				runs: 1
			});
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p', iid: '3' }, query: undefined });
			await projects.mergeRequest('p', 3, 'x');
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p', iid: '3' }, query: { repo: 'x' } });
		});

		it('filters merge requests by repository only when told', async () => {
			const fn = reply('listProjectMrs', answer({ mrs: [], warnings: [] }));
			await projects.mergeRequests('p');
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p' }, query: undefined });
			await projects.mergeRequests('p', 'r');
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p' }, query: { repo: 'r' } });
		});

		it('reads the rows of the merge requests list', async () => {
			const info = { ref: { IID: 7, URL: 'u' }, title: 't', author: 'a', source: 's', target: 'm' };
			reply('listProjectMrs', answer({ mrs: [{ mr: info, runs: 0 }], warnings: [] }));
			await expect(projects.mergeRequests('p')).resolves.toMatchObject([{ mr: { iid: 7 } }]);
		});

		it('lists merge requests through a view and filters, with the warnings', async () => {
			const warning = { filter: 'approved', reason: 'the host does not say' };
			const fn = reply('listProjectMrs', answer({ mrs: null, warnings: [warning] }));
			await expect(
				projects.mergeRequestList('p', 'docs', {
					view: 'v1',
					state: 'merged',
					author: '@me',
					draft: 'no',
					label: ['bug']
				})
			).resolves.toEqual({ mrs: [], warnings: [warning] });
			expect(fn).toHaveBeenLastCalledWith({
				path: { id: 'p' },
				query: {
					repo: 'docs',
					view: 'v1',
					state: 'merged',
					author: '@me',
					draft: 'no',
					label: ['bug']
				}
			});
			await projects.mergeRequestList('p', undefined, { q: 'retry' });
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p' }, query: { q: 'retry' } });
			// Cleared over the view's: an empty list is still said.
			await projects.mergeRequestList('p', undefined, { view: 'v1', q: '', label: [] });
			expect(fn).toHaveBeenLastCalledWith({
				path: { id: 'p' },
				query: { view: 'v1', q: '', label: [''] }
			});
		});

		it('reads the repository host’s labels, by repository only when told', async () => {
			const fn = reply('listProjectMrLabels', answer(['bug']));
			await expect(projects.mrLabels('p')).resolves.toEqual(['bug']);
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p' }, query: undefined });
			await projects.mrLabels('p', 'docs');
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'p' }, query: { repo: 'docs' } });
		});

		it('sets a secret and starts a check', async () => {
			const secret = reply('setProjectSecret', answer({ name: 's', updated_at: 'u' }));
			await expect(projects.setSecret('p', 's', 'v')).resolves.toEqual({
				name: 's',
				updatedAt: 'u'
			});
			expect(secret).toHaveBeenCalledWith({ path: { id: 'p', name: 's' }, body: { value: 'v' } });
			const check = reply('startEnvCheck', answer({ check_id: 'c' }));
			await expect(projects.startEnvCheck('p', true)).resolves.toBe('c');
			expect(check).toHaveBeenLastCalledWith({ path: { id: 'p' }, body: { keep: true } });
			await projects.startEnvCheck('p', false, 'c1');
			expect(check).toHaveBeenLastCalledWith({
				path: { id: 'p' },
				body: { keep: false, configuration: 'c1' }
			});
		});

		it('preflights the workshop, or as a start on one configuration would be', async () => {
			const pre = reply(
				'preflightProject',
				answer({
					ok: true,
					steps: [
						{ id: 'configuration', ok: true, configuration: 'Build' },
						{ id: 'secrets', ok: true, skipped: true }
					]
				})
			);
			await projects.preflight('p');
			expect(pre).toHaveBeenLastCalledWith({ path: { id: 'p' }, query: undefined });
			await expect(projects.preflight('p', 'c1')).resolves.toEqual({
				ok: true,
				steps: [
					{ id: 'configuration', ok: true, error: undefined, configuration: 'Build' },
					{ id: 'secrets', ok: true, error: undefined, skipped: true }
				]
			});
			expect(pre).toHaveBeenLastCalledWith({ path: { id: 'p' }, query: { configuration: 'c1' } });
		});

		it('lists the harnesses, a harness’s models and the skillsets a configuration may use', async () => {
			reply('listProjectHarnesses', answer([{ id: 'h', kind: 'claude', name: 'Claude' }]));
			await expect(projects.harnesses('p')).resolves.toEqual([
				{ id: 'h', kind: 'claude', name: 'Claude' }
			]);
			const models = reply('listProjectHarnessModels', answer([{ id: 'm', name: 'M' }]));
			await expect(projects.harnessModels('p', 'h')).resolves.toMatchObject([{ id: 'm' }]);
			expect(models).toHaveBeenCalledWith({ path: { id: 'p', hid: 'h' } });
			reply('listProjectSkillsets', answer([{ id: 's', name: 'S', description: 'd' }]));
			await expect(projects.skillsets('p')).resolves.toEqual([
				{ id: 's', name: 'S', description: 'd' }
			]);
		});
	});

	describe('a configuration', () => {
		const input = {
			name: 'Build',
			description: 'd',
			flowName: 'builder',
			params: { model: 'x' },
			skillsets: ['s1']
		};
		const body = {
			name: 'Build',
			description: 'd',
			flow_name: 'builder',
			params: { model: 'x' },
			skillsets: ['s1']
		};

		it('is created and updated with its flow, values and skillsets', async () => {
			const create = reply('createConfiguration', answer({ id: 'c', name: 'Build' }));
			await expect(configurations.create('p', input)).resolves.toMatchObject({
				id: 'c',
				name: 'Build'
			});
			expect(create).toHaveBeenCalledWith({ path: { id: 'p' }, body });
			const update = reply('updateConfiguration', answer({ id: 'c' }));
			await configurations.update('p', 'c', { ...input, skillsets: [] });
			expect(update).toHaveBeenCalledWith({
				path: { id: 'p', cid: 'c' },
				body: { ...body, skillsets: [] }
			});
			const get = reply('getConfiguration', answer({ id: 'c' }));
			await configurations.get('p', 'c');
			expect(get).toHaveBeenCalledWith({ path: { id: 'p', cid: 'c' } });
		});

		it('sets a default per kind and type', async () => {
			const set = reply(
				'setConfigurationDefault',
				answer({ kind: 'ticket', type: 'fix', configuration_id: 'c', configuration_name: 'B' })
			);
			await expect(configurations.setDefault('p', 'ticket', 'fix', 'c')).resolves.toEqual({
				kind: 'ticket',
				type: 'fix',
				configurationId: 'c',
				configurationName: 'B',
				problem: ''
			});
			expect(set).toHaveBeenCalledWith({
				path: { id: 'p' },
				body: { kind: 'ticket', type: 'fix', configuration_id: 'c' }
			});
		});
	});

	describe('a flow', () => {
		const saved = { flow: { name: 'f' }, problems: null };

		it('sends a layout only when there is one, and answers the configurations it broke', async () => {
			const save = reply(
				'updateFlow',
				answer({
					flow: { name: 'f' },
					problems: [
						{
							project_id: 'p',
							project_name: 'dev',
							configuration_id: 'c',
							name: 'Build',
							problem: 'no parameter x'
						}
					]
				})
			);
			await expect(flows.save('f', 'y')).resolves.toMatchObject({
				flow: { name: 'f' },
				problems: [
					{
						projectId: 'p',
						projectName: 'dev',
						configurationId: 'c',
						name: 'Build',
						problem: 'no parameter x'
					}
				]
			});
			expect(save).toHaveBeenLastCalledWith({ path: { name: 'f' }, body: { yaml: 'y' } });
			await flows.save('f', 'y', { nodes: {} });
			expect(save).toHaveBeenLastCalledWith({
				path: { name: 'f' },
				body: { yaml: 'y', layout: { nodes: {} } }
			});
			const create = reply('createFlow', answer(saved));
			await expect(flows.create('f', 'y')).resolves.toMatchObject({
				flow: { name: 'f' },
				problems: []
			});
			expect(create).toHaveBeenLastCalledWith({ body: { name: 'f', yaml: 'y' } });
			await flows.create('f', 'y', { nodes: {} });
			expect(create).toHaveBeenLastCalledWith({
				body: { name: 'f', yaml: 'y', layout: { nodes: {} } }
			});
		});

		it('removes one and answers what it left without a flow', async () => {
			const remove = reply('deleteFlow', answer({ problems: null }));
			await expect(flows.remove('f')).resolves.toEqual([]);
			expect(remove).toHaveBeenCalledWith({ path: { name: 'f' } });
		});

		it('copies a flow, under its own name unless told', async () => {
			const copy = reply('copyFlow', answer({ name: 'f' }));
			await flows.copy('f');
			expect(copy).toHaveBeenLastCalledWith({ path: { name: 'f' }, body: { name: '' } });
			await flows.copy('f', 'g');
			expect(copy).toHaveBeenLastCalledWith({ path: { name: 'f' }, body: { name: 'g' } });
		});

		it('validates text', async () => {
			const validate = reply('validateFlow', answer({ ok: true }));
			await expect(flows.validate('y')).resolves.toMatchObject({ ok: true });
			expect(validate).toHaveBeenCalledWith({ body: { yaml: 'y' } });
		});

		it('fetches the schema, a version by its hash, a flow by its name', async () => {
			reply('getFlowSchema', answer({ type: 'object' }));
			await expect(flows.schema()).resolves.toEqual({ type: 'object' });
			const version = reply('getFlowVersion', answer({ hash: 'h' }));
			await flows.version('h');
			expect(version).toHaveBeenCalledWith({ path: { hash: 'h' } });
			const get = reply('getFlow', answer({ name: 'f' }));
			await flows.get('f');
			expect(get).toHaveBeenCalledWith({ path: { name: 'f' } });
		});

		it('reads a workshop owner’s flows through the workshop', async () => {
			const get = reply('getWorkshopFlow', answer({ name: 'f' }));
			await flows.getInWorkshop('p', 'f');
			expect(get).toHaveBeenCalledWith({ path: { id: 'p', name: 'f' } });
			const version = reply('getWorkshopFlowVersion', answer({ hash: 'h' }));
			await flows.workshopVersion('p', 'h');
			expect(version).toHaveBeenCalledWith({ path: { id: 'p', hash: 'h' } });
			const versions = reply('listWorkshopFlowVersions', answer([]));
			await flows.workshopVersions('p', 'f');
			expect(versions).toHaveBeenCalledWith({ path: { id: 'p', name: 'f' } });
		});

		it('reads a run’s pinned version through the run', async () => {
			const version = reply('getRunFlowVersion', answer({ hash: 'h' }));
			await flows.runVersion('r');
			expect(version).toHaveBeenCalledWith({ path: { id: 'r' } });
		});
	});

	describe('integrations and credentials', () => {
		it('patches an integration: a name left out stays blank for the engine to keep', async () => {
			const fn = reply('updateIntegration', answer({ id: 'i' }));
			await integrations.update('i', { secrets: { a: 'b' } });
			expect(fn).toHaveBeenLastCalledWith({
				path: { id: 'i' },
				body: { name: '', secrets: { a: 'b' } }
			});
			await integrations.update('i', { name: 'n', config: { x: 1 } });
			expect(fn).toHaveBeenLastCalledWith({
				path: { id: 'i' },
				body: { name: 'n', config: { x: 1 } }
			});
		});

		it.each<[string, (id: string) => Promise<unknown>, SdkName]>([
			['an integration', integrations.test, 'testIntegration'],
			['a credential', credentials.test, 'testCredential']
		])('tests %s, warnings defaulting to none', async (_, call, name) => {
			reply(name, answer({ ok: false, error: 'bad' }));
			await expect(call('x')).resolves.toEqual({ ok: false, error: 'bad', warnings: [] });
		});

		it('narrows providers to a harness only when told', async () => {
			const fn = reply('listProviders', answer([]));
			await credentials.providers();
			expect(fn).toHaveBeenLastCalledWith({ query: {} });
			await credentials.providers('codex');
			expect(fn).toHaveBeenLastCalledWith({ query: { harness: 'codex' } });
		});

		it('imports a credential file, reading what it refused', async () => {
			reply('importCredentials', answer({ created: null, rejected: null }));
			await expect(credentials.importFile('t')).resolves.toEqual({ created: [], rejected: [] });
		});

		it.each<[string, object, boolean]>([
			['still pending', { pending: true, credential: { id: 'c' } }, true],
			['no credential yet', {}, true],
			['done', { credential: { id: 'c', kind: 'oauth' } }, false]
		])('finishes a sign-in: %s', async (_, body, waits) => {
			reply('completeSignIn', answer(body));
			const out = await credentials.completeSignIn('s', 'code', 'name');
			expect(out === null).toBe(waits);
		});

		it('finishes a sign-in into an existing login', async () => {
			const fn = reply('completeSignIn', answer({ credential: { id: 'c1', kind: 'oauth' } }));
			await credentials.completeSignIn('s', undefined, undefined, 'c1');
			expect(fn).toHaveBeenCalledWith({
				path: { sid: 's' },
				body: { pasted: undefined, name: undefined, credential_id: 'c1' }
			});
		});
	});

	describe('accounts', () => {
		it('signs in by password', async () => {
			const fn = reply('login', answer({ user: { id: 'u' }, methods: [] }));
			await auth.login('me', 'pw');
			expect(fn).toHaveBeenCalledWith({
				body: { method: 'password', login: 'me', proof: 'pw' }
			});
		});

		it('hands a new token’s secret back once', async () => {
			const fn = reply('createMyToken', answer({ token: { id: 't' }, secret: 's3' }));
			await expect(auth.createToken('n', { full: true })).resolves.toMatchObject({
				token: { id: 't' },
				secret: 's3'
			});
			expect(fn).toHaveBeenCalledWith({ body: { name: 'n', full_access: true } });
		});

		it.each<[string, string[], object]>([
			['every workshop', [], { name: 'n', actions: ['run:read'] }],
			['chosen workshops', ['p1'], { name: 'n', actions: ['run:read'], project_ids: ['p1'] }]
		])('limits a token to its actions in %s', async (_, projectIds, body) => {
			const fn = reply('createMyToken', answer({ token: { id: 't' }, secret: 's3' }));
			await auth.createToken('n', { full: false, actions: ['run:read'], projectIds });
			expect(fn).toHaveBeenCalledWith({ body });
		});

		it('leaves a blank key name for the engine to fill', async () => {
			const fn = reply('addMySshKey', answer({ id: 'k' }));
			await auth.addSshKey('ssh-ed25519 AAA', '');
			expect(fn).toHaveBeenCalledWith({
				body: { public_key: 'ssh-ed25519 AAA', name: undefined }
			});
		});

		it('begins and finishes a passkey sign-in', async () => {
			const begin = reply(
				'passkeyChallenge',
				answer({ ceremony: 'c', options: { publicKey: {} } })
			);
			await expect(auth.passkeyChallenge()).resolves.toEqual({
				ceremony: 'c',
				options: { publicKey: {} }
			});
			expect(begin).toHaveBeenCalled();
			const fn = reply('passkeyLogin', answer({ user: { id: 'u' }, methods: ['passkey'] }));
			await expect(auth.passkeyLogin('c', { id: 'x' })).resolves.toMatchObject({
				user: { id: 'u' },
				methods: ['passkey']
			});
			expect(fn).toHaveBeenCalledWith({ body: { ceremony: 'c', credential: { id: 'x' } } });
		});

		it('registers, renames a passkey', async () => {
			const begin = reply('passkeyRegistration', answer({ ceremony: 'r', options: {} }));
			await expect(auth.passkeyRegistration()).resolves.toEqual({ ceremony: 'r', options: {} });
			expect(begin).toHaveBeenCalled();
			const add = reply('addMyPasskey', answer({ id: 'k', label: 'l', created_at: 'a' }));
			await expect(auth.addPasskey('r', 'l', { id: 'x' })).resolves.toMatchObject({
				id: 'k',
				label: 'l',
				createdAt: 'a'
			});
			expect(add).toHaveBeenCalledWith({
				body: { ceremony: 'r', label: 'l', credential: { id: 'x' } }
			});
			const ren = reply('renameMyPasskey', answer({ id: 'k', label: 'm', created_at: 'a' }));
			await expect(auth.renamePasskey('k', 'm')).resolves.toMatchObject({ label: 'm' });
			expect(ren).toHaveBeenCalledWith({ path: { id: 'k' }, body: { label: 'm' } });
		});

		it('creates a user with exactly what it was given', async () => {
			const fn = reply('createUser', answer({ id: 'u' }));
			const d = { handle: 'h', email: 'e', name: 'n', password: 'p', role: 'guest' as const };
			await users.create(d);
			expect(fn).toHaveBeenCalledWith({ body: d });
		});
	});

	describe('skills', () => {
		it('sends a skill’s folder as base64, modes only when set', async () => {
			const fn = reply('createSkill', answer({ id: 's' }));
			await skills.create({
				name: 'n',
				files: [
					{ path: 'a', bytes: Uint8Array.of(77, 97, 110) },
					{ path: 'b', bytes: new Uint8Array(), mode: 493 }
				]
			});
			expect(fn).toHaveBeenCalledWith({
				body: {
					name: 'n',
					files: [
						{ path: 'a', content_b64: 'TWFu' },
						{ path: 'b', content_b64: '', mode: 493 }
					]
				}
			});
		});

		it('sends a skillset’s description only when it has one', async () => {
			const fn = reply('createSkillset', answer({ id: 's' }));
			await skillsets.create({ name: 'n', skillIds: ['a'] });
			expect(fn).toHaveBeenLastCalledWith({ body: { name: 'n', skill_ids: ['a'] } });
			await skillsets.create({ name: 'n', description: 'd', skillIds: [] });
			expect(fn).toHaveBeenLastCalledWith({
				body: { name: 'n', description: 'd', skill_ids: [] }
			});
		});

		it('imports from a URL, a path only when given', async () => {
			const fn = reply('importSkills', answer({}));
			await skills.import('u');
			expect(fn).toHaveBeenLastCalledWith({ body: { url: 'u' } });
			await skills.import('u', 'p');
			expect(fn).toHaveBeenLastCalledWith({ body: { url: 'u', path: 'p' } });
		});

		it('asks for a version by its number as a path segment', async () => {
			const fn = reply('getSkillsetVersion', answer({ skillset_id: 's' }));
			await skillsets.version('s', 0);
			expect(fn).toHaveBeenCalledWith({ path: { id: 's', seq: '0' } });
		});
	});

	describe('analytics', () => {
		const query: AnalyticsQuery = {
			grain: 'runs',
			measures: [{ field: 'cost_usd', agg: 'median' }, { field: 'success_rate' }],
			groupBy: ['flow_hash'],
			filters: [{ field: 'state', op: 'in', values: ['completed'] }],
			time: { from: '2026-01-01T00:00:00Z', bucket: 'week' }
		};
		const wireQuery = {
			grain: 'runs',
			measures: [{ field: 'cost_usd', agg: 'median' }, { field: 'success_rate' }],
			group_by: ['flow_hash'],
			filters: [{ field: 'state', op: 'in', values: ['completed'] }],
			time: { from: '2026-01-01T00:00:00Z', bucket: 'week' }
		};

		it('sends a query with only the parts it sets', async () => {
			const fn = reply('queryAnalytics', answer({ rows: null }));
			await analytics.query(query);
			expect(fn).toHaveBeenLastCalledWith({ body: wireQuery });
			await analytics.query({
				...query,
				measures: [],
				groupBy: [],
				filters: [],
				time: { to: '2026-02-01T00:00:00Z' },
				order: { by: 'score', desc: true },
				limit: 10,
				score: { scorecard: 'builtin-cheapest', baseline: ['a'] }
			});
			expect(fn).toHaveBeenLastCalledWith({
				body: {
					grain: 'runs',
					measures: [],
					group_by: [],
					filters: [],
					time: { to: '2026-02-01T00:00:00Z' },
					order: { by: 'score', desc: true },
					limit: 10,
					score: { scorecard: 'builtin-cheapest', baseline: ['a'] }
				}
			});
		});

		it('leaves an empty baseline off: min-max scoring', async () => {
			const fn = reply('queryAnalytics', answer({}));
			await analytics.query({ ...query, time: {}, score: { scorecard: 's', baseline: [] } });
			expect(fn.mock.lastCall?.[0].body.score).toEqual({ scorecard: 's' });
		});

		it('asks for a dimension’s values and the runs behind a row in one window', async () => {
			const values = reply('analyticsValues', answer([{ value: 'p1', label: 'Shop' }]));
			await expect(
				analytics.values('runs', 'project_id', { from: '2026-01-01T00:00:00Z' })
			).resolves.toEqual([{ value: 'p1', label: 'Shop' }]);
			expect(values).toHaveBeenCalledWith({
				body: { grain: 'runs', field: 'project_id', time: { from: '2026-01-01T00:00:00Z' } }
			});
			const drill = reply('drillAnalytics', answer([]));
			await analytics.drill('attempts', [{ field: 'model', op: 'eq', values: ['m'] }]);
			expect(drill).toHaveBeenCalledWith({
				body: {
					grain: 'attempts',
					filters: [{ field: 'model', op: 'eq', values: ['m'] }],
					time: {}
				}
			});
		});

		it('saves a dashboard with its panels’ queries on the wire', async () => {
			const draft: DashboardDraft = {
				name: 'Mine',
				filters: ['flow_name'],
				panels: [{ id: 'p', title: 'Cost', query, viz: 'bar', width: 6 }]
			};
			const wired = {
				name: 'Mine',
				filters: ['flow_name'],
				panels: [{ id: 'p', title: 'Cost', query: wireQuery, viz: 'bar', width: 6 }]
			};
			const create = reply('createDashboard', answer({ id: 'd', name: 'Mine' }));
			await expect(analytics.dashboards.create(draft)).resolves.toMatchObject({ id: 'd' });
			expect(create).toHaveBeenCalledWith({ body: wired });
			const update = reply('updateDashboard', answer({ id: 'd' }));
			await analytics.dashboards.update('d', draft);
			expect(update).toHaveBeenCalledWith({ path: { id: 'd' }, body: wired });
			const get = reply('getDashboard', answer({ id: 'd', panels: null }));
			await expect(analytics.dashboards.get('d')).resolves.toMatchObject({ panels: [] });
			expect(get).toHaveBeenCalledWith({ path: { id: 'd' } });
		});

		it('marks a save holding the assistant’s fill as assisted', async () => {
			const draft: DashboardDraft = { name: 'Mine', filters: [], panels: [] };
			const create = reply('createDashboard', answer({ id: 'd' }));
			await analytics.dashboards.create(draft, true);
			expect(create).toHaveBeenCalledWith({ body: { assisted: true, ...draft } });
			const update = reply('updateDashboard', answer({ id: 'd' }));
			await analytics.dashboards.update('d', draft, false);
			expect(update).toHaveBeenCalledWith({ path: { id: 'd' }, body: draft });
		});

		it('reads a dashboard’s versions and one version, and restores one', async () => {
			const list = reply(
				'listDashboardVersions',
				answer([{ seq: 2, name: 'Mine', author_kind: 'user', author_id: 'u', created_at: 'T' }])
			);
			await expect(analytics.dashboards.versions('d')).resolves.toMatchObject([{ seq: 2 }]);
			expect(list).toHaveBeenCalledWith({ path: { id: 'd' } });
			reply('listDashboardVersions', answer(null));
			await expect(analytics.dashboards.versions('d')).resolves.toEqual([]);
			const one = reply('getDashboardVersion', answer({ seq: 1, name: 'Old', panels: null }));
			await expect(analytics.dashboards.version('d', 1)).resolves.toMatchObject({
				seq: 1,
				name: 'Old',
				panels: []
			});
			expect(one).toHaveBeenCalledWith({ path: { id: 'd', seq: '1' } });
			const restore = reply('restoreDashboardVersion', answer({ id: 'd', name: 'Old' }));
			await expect(analytics.dashboards.restore('d', 1)).resolves.toMatchObject({ name: 'Old' });
			expect(restore).toHaveBeenCalledWith({ path: { id: 'd', seq: '1' } });
		});

		it('saves a scorecard’s terms', async () => {
			const draft: ScorecardDraft = {
				name: 'Cheap',
				terms: [
					{ measure: { field: 'cost_usd', agg: 'median' }, direction: 'lower', weight: 0.8 },
					{ measure: { field: 'success_rate' }, direction: 'higher', weight: 0.2 }
				]
			};
			const wired = {
				name: 'Cheap',
				terms: [
					{ measure: { field: 'cost_usd', agg: 'median' }, direction: 'lower', weight: 0.8 },
					{ measure: { field: 'success_rate' }, direction: 'higher', weight: 0.2 }
				]
			};
			const create = reply('createScorecard', answer({ id: 's', terms: wired.terms }));
			await expect(analytics.scorecards.create(draft)).resolves.toMatchObject({
				terms: draft.terms
			});
			expect(create).toHaveBeenCalledWith({ body: wired });
			const update = reply('updateScorecard', answer({ id: 's' }));
			await analytics.scorecards.update('s', draft);
			expect(update).toHaveBeenCalledWith({ path: { id: 's' }, body: wired });
			const get = reply('getScorecard', answer({ id: 's' }));
			await expect(analytics.scorecards.get('s')).resolves.toMatchObject({ id: 's', terms: [] });
			expect(get).toHaveBeenCalledWith({ path: { id: 's' } });
		});

		it('reads the catalog through the api aggregate', async () => {
			reply('getAnalyticsCatalog', answer({ grains: null }));
			await expect(api.analytics.catalog()).resolves.toEqual({ grains: [] });
		});
	});

	describe('automations', () => {
		const draft = { name: 'n', kind: 'cron', configurationId: 'c', enabled: true } as const;
		const wire = { name: 'n', kind: 'cron', configuration_id: 'c', enabled: true };

		it('leaves what it does not say off the wire', async () => {
			const fn = reply('createAutomation', answer({ id: 'a' }));
			await automations.create('p', { ...draft, query: '' });
			expect(fn).toHaveBeenCalledWith({ path: { id: 'p' }, body: wire });
		});

		it('sends the rule it says', async () => {
			const fn = reply('updateAutomation', answer({ id: 'a' }));
			await automations.update('p', 'a', {
				...draft,
				query: 'q',
				schedule: '@daily',
				ticketId: 't',
				repo: 'r'
			});
			expect(fn).toHaveBeenCalledWith({
				path: { id: 'p', aid: 'a' },
				body: {
					...wire,
					query: 'q',
					schedule: '@daily',
					ticket_id: 't',
					repo: 'r'
				}
			});
		});

		it('sends a picked ticket key rather than the record it replaces', async () => {
			const fn = reply('createAutomation', answer({ id: 'a' }));
			await automations.create('p', { ...draft, ticketId: 't', ticketKey: 'g/p#12' });
			expect(fn).toHaveBeenCalledWith({
				path: { id: 'p' },
				body: { ...wire, ticket_key: 'g/p#12' }
			});
		});
	});

	describe('the system', () => {
		it('saves settings in the wire’s words and reads them back', async () => {
			const fn = reply('updateSettings', answer({ snapshots_after: '30d' }));
			const out = await system.saveSettings({
				destroyCompletedAfter: 'a',
				destroyAbandoned: 'b',
				orphanUploadsAfter: 'c',
				snapshotsAfter: 'd'
			});
			expect(fn).toHaveBeenCalledWith({
				body: {
					destroy_completed_after: 'a',
					destroy_abandoned: 'b',
					orphan_uploads_after: 'c',
					snapshots_after: 'd'
				}
			});
			expect(out.snapshotsAfter).toBe('30d');
		});

		it('reads, patches and tests the instance’s provisioner', async () => {
			reply('getProvisioner', answer({ id: 'p', port: 'provisioner', name: 'Kubernetes' }));
			await expect(system.provisioner()).resolves.toMatchObject({ id: 'p', name: 'Kubernetes' });
			const fn = reply('updateProvisioner', answer({ id: 'p' }));
			await system.saveProvisioner({ config: { namespace: 'ws' } });
			expect(fn).toHaveBeenLastCalledWith({ body: { name: '', config: { namespace: 'ws' } } });
			reply('testProvisioner', answer({ ok: true }));
			await expect(system.testProvisioner()).resolves.toEqual({
				ok: true,
				error: undefined,
				warnings: []
			});
		});

		it('saves no cap as -1', async () => {
			const fn = reply('setLimits', answer({ max_concurrent_runs: -1, max_environments: 2 }));
			await expect(
				system.setLimits({ maxConcurrentRuns: null, maxEnvironments: 2 })
			).resolves.toMatchObject({ maxConcurrentRuns: null, maxEnvironments: 2 });
			const unset = { milli_cpu: 0, memory_mib: 0 };
			expect(fn).toHaveBeenCalledWith({
				body: {
					max_concurrent_runs: -1,
					max_environments: 2,
					sandbox: {
						default: unset,
						ceiling: unset,
						idle_minutes: 0,
						cpu_reservation: 'strict'
					}
				}
			});
		});

		it('adds a channel, its config flat', async () => {
			const fn = reply('addChannel', answer({ id: 'c' }));
			await system.addChannel('slack', { url: 'u' });
			expect(fn).toHaveBeenCalledWith({ body: { kind: 'slack', url: 'u' } });
		});

		it('reads the Grafana link, empty when unset', async () => {
			reply('getObservability', answer({ grafana_url: 'https://g.example' }));
			await expect(system.observability()).resolves.toBe('https://g.example');
			reply('getObservability', answer({ grafana_url: '' }));
			await expect(system.observability()).resolves.toBe('');
		});
	});

	describe('egress', () => {
		it('says whether a rule stuck', async () => {
			reply('allowEgressHost', answer({ persisted: true }));
			await expect(egress.allow('r', 'h')).resolves.toBe(true);
			const fn = reply('setEgressRule', answer({ persisted: false }));
			await expect(egress.setRule('r', 'h', false)).resolves.toBe(false);
			expect(fn).toHaveBeenCalledWith({ path: { id: 'r' }, body: { host: 'h', allow: false } });
		});

		it('passes the audit’s filter on', async () => {
			const fn = reply('getRunEgressAudit', answer([]));
			await egress.runAudit('r', { verdict: 'deny', host: 'x', limit: 5 });
			expect(fn).toHaveBeenCalledWith({
				path: { id: 'r' },
				query: { verdict: 'deny', host: 'x', limit: 5 }
			});
		});
	});

	describe('the workspace', () => {
		it('addresses the primary checkout unless told otherwise', async () => {
			const tree = reply('getWorkspaceTree', answer([]));
			await workspace.tree('r');
			expect(tree).toHaveBeenLastCalledWith({ path: { id: 'r' }, query: { path: '', repo: '' } });
			await workspace.tree('r', 'src', 'other');
			expect(tree).toHaveBeenLastCalledWith({
				path: { id: 'r' },
				query: { path: 'src', repo: 'other' }
			});
		});

		it('reads a checkout, primary or not', async () => {
			reply('getWorkspaceRepos', answer([{ name: 'n', primary: true }, { name: 'm' }]));
			const repos = await workspace.repos('r');
			expect(repos.map((c) => c.primary)).toEqual([true, false]);
		});

		it('lists a directory by absolute path, entries absolute', async () => {
			const fn = reply(
				'getWorkspacePathTree',
				answer([{ name: 'hosts', path: '/etc/hosts', dir: false, mtime: '7' }])
			);
			await expect(workspace.pathTree('r', '~/x')).resolves.toEqual([
				{
					name: 'hosts',
					path: '/etc/hosts',
					dir: false,
					size: undefined,
					ignored: false,
					mtime: '7'
				}
			]);
			expect(fn).toHaveBeenLastCalledWith({ path: { id: 'r' }, query: { path: '~/x' } });
		});

		it('stats checkout and absolute locations in one batch, in order', async () => {
			const fn = reply(
				'statWorkspacePaths',
				answer({
					items: [
						{ exists: true, dir: false, size: 3, mtime: '9' },
						{ exists: false, dir: false, size: 0, mtime: '', error: 'permission denied' }
					]
				})
			);
			await expect(
				workspace.stat('r', [{ repo: '', path: 'a.go' }, { abs: '/root/x' }])
			).resolves.toEqual([
				{ exists: true, dir: false, size: 3, mtime: '9' },
				{ exists: false, dir: false, size: 0, mtime: '', error: 'permission denied' }
			]);
			expect(fn).toHaveBeenLastCalledWith({
				path: { id: 'r' },
				body: { items: [{ repo: '', path: 'a.go' }, { abs: '/root/x' }] }
			});
			reply('statWorkspacePaths', answer({ items: null }));
			await expect(workspace.stat('r', [])).resolves.toEqual([]);
		});

		it('resolves a mentioned path to a checkout or an absolute location', async () => {
			reply('resolveWorkspacePath', answer({ path: 'a.go', dir: false }));
			await expect(workspace.resolve('r', './a.go')).resolves.toEqual({
				loc: { repo: '', path: 'a.go' },
				dir: false
			});
			reply('resolveWorkspacePath', answer({ abs: '/etc/hosts', dir: false }));
			await expect(workspace.resolve('r', '/etc/hosts')).resolves.toEqual({
				loc: { abs: '/etc/hosts' },
				dir: false
			});
		});

		it('says when the workspace predates the path routes', async () => {
			reply('resolveWorkspacePath', refused({ error: 'restart or rebuild the workspace' }, 501));
			await expect(workspace.resolve('r', 'a.go')).rejects.toMatchObject({ status: 501 });
		});

		it('builds the terminal’s socket from the page’s origin', () => {
			expect(workspace.terminalUrl('r', 80, 24)).toBe(
				'ws://localhost:3000/api/runs/r/terminal?cols=80&rows=24&repo='
			);
			expect(workspace.terminalUrl('r', 80, 24, 'a b')).toContain('repo=a+b');
		});

		it('asks for a session only when it re-attaches one', () => {
			expect(workspace.terminalUrl('r', 80, 24, 'lib', 'ab12')).toBe(
				'ws://localhost:3000/api/runs/r/terminal?cols=80&rows=24&repo=lib&session=ab12'
			);
			expect(workspace.terminalUrl('r', 80, 24, 'lib', '')).not.toContain('session');
		});

		it('speaks wss on a secure page', () => {
			const page = { protocol: 'https:', host: 'apo.test' };
			expect(workspace.terminalUrl('r', 1, 1, '', '', page)).toMatch(/^wss:\/\/apo\.test\//);
		});

		it('lists the terminal sessions, and says when the workspace predates them', async () => {
			const fn = reply(
				'listRunTerminals',
				answer([
					{
						id: 's1',
						n: 1,
						repo: '',
						dir: '/w',
						started_at: 't',
						attached: 0,
						busy: true,
						command: 'top'
					}
				])
			);
			await expect(workspace.terminals('r')).resolves.toEqual([
				expect.objectContaining({ id: 's1', busy: true, command: 'top', startedAt: 't' })
			]);
			expect(fn).toHaveBeenCalledWith({ path: { id: 'r' } });
			reply('listRunTerminals', refused({ error: 'predates' }, 501));
			await expect(workspace.terminals('r')).rejects.toMatchObject({ status: 501 });
		});
	});

	describe('files', () => {
		it('uploads a form of files, under one name', async () => {
			const fn = reply('uploadAttachments', answer({ attachments: [{ id: 'a' }] }));
			const list = [new File(['x'], 'a.txt'), new File(['y'], 'b.txt')];
			await expect(files.upload(list)).resolves.toMatchObject([{ id: 'a' }]);
			const body = fn.mock.calls[0][0].body as FormData;
			expect(body.getAll('files')).toHaveLength(2);
		});

		it('lists the library: lists comma-joined, empties left out', async () => {
			const fn = reply('listSnapshots', answer({ snapshots: [{ id: 's1' }], next: 'c2' }));
			await expect(
				files.snapshots({
					project: 'p1',
					kind: ['output', 'log'],
					type: [],
					ext: ['md'],
					q: '',
					sort: 'size',
					order: 'asc',
					limit: 20
				})
			).resolves.toMatchObject({ snapshots: [{ id: 's1' }], next: 'c2' });
			expect(fn).toHaveBeenCalledWith({
				query: {
					project: 'p1',
					kind: 'output,log',
					ext: 'md',
					sort: 'size',
					order: 'asc',
					limit: 20
				}
			});
			await files.snapshots();
			expect(fn).toHaveBeenLastCalledWith({ query: {} });
		});

		it('makes attachments of snapshots, in the order given', async () => {
			const fn = reply('attachSnapshots', answer({ attachments: [{ id: 'a2' }, { id: 'a1' }] }));
			await expect(files.fromSnapshots(['s2', 's1'])).resolves.toMatchObject([
				{ id: 'a2' },
				{ id: 'a1' }
			]);
			expect(fn).toHaveBeenCalledWith({ body: { snapshot_ids: ['s2', 's1'] } });
		});

		it.each([
			[files.attachmentUrl('a'), '/api/attachments/a'],
			[files.attachmentUrl('a', true), '/api/attachments/a?download=1'],
			[files.snapshotUrl('s'), '/api/snapshots/s'],
			[files.runZipUrl('r1'), '/api/runs/r1/files.zip'],
			[files.snapshotUrl('s', true), '/api/snapshots/s?download=1']
		])('links %s', (url, out) => {
			expect(url).toBe(out);
		});
	});
});

describe('the streams', () => {
	class FakeEventSource {
		static last: FakeEventSource;
		onmessage: ((m: { data: string }) => void) | null = null;
		onopen: (() => void) | null = null;
		onerror: (() => void) | null = null;
		listeners: Record<string, (m: { data: string }) => void> = {};
		closed = false;
		readyState = 1;
		static CLOSED = 2;
		constructor(public url: string) {
			FakeEventSource.last = this;
		}
		addEventListener(name: string, fn: (m: { data: string }) => void) {
			this.listeners[name] = fn;
		}
		close() {
			this.closed = true;
		}
		send(name: string, data: unknown) {
			this.listeners[name]({ data: JSON.stringify(data) });
		}
	}

	beforeEach(() => {
		vi.stubGlobal('EventSource', FakeEventSource);
	});
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	describe('a run’s events', () => {
		it('replays from the sequence asked for, each event mapped', () => {
			const onEvent = vi.fn();
			runs.events('r', 7, onEvent);
			const es = FakeEventSource.last;
			expect(es.url).toBe('/api/runs/r/events?after_seq=7');
			es.onmessage?.({
				data: JSON.stringify({ run_id: 'r', seq: 8, ts: 't', type: 'x', payload: { a: 1 } })
			});
			expect(onEvent).toHaveBeenCalledWith({
				runId: 'r',
				seq: 8,
				ts: 't',
				type: 'x',
				payload: { a: 1 }
			});
		});

		it('listens for deltas only when asked, dropping ones it does not know', () => {
			runs.events('r', 0, vi.fn());
			expect(FakeEventSource.last.listeners).not.toHaveProperty('delta');
			const onDelta = vi.fn();
			runs.events('r', 0, vi.fn(), onDelta);
			const es = FakeEventSource.last;
			es.send('delta', { kind: 'mystery' });
			expect(onDelta).not.toHaveBeenCalled();
			es.send('delta', { kind: 'message', text: 'hi', stage_id: 's' });
			expect(onDelta).toHaveBeenCalledWith(
				expect.objectContaining({ kind: 'message', text: 'hi', stageId: 's' })
			);
		});

		it('closes when unsubscribed', () => {
			const stop = runs.events('r', 0, vi.fn());
			stop();
			expect(FakeEventSource.last.closed).toBe(true);
		});

		describe('when the stream breaks', () => {
			const event = (seq: number) => ({
				data: JSON.stringify({ run_id: 'r', seq, ts: 't', type: 'x' })
			});
			/** What a non-200 does: the browser gives up on the source. */
			const refused = (es: FakeEventSource) => {
				es.readyState = FakeEventSource.CLOSED;
				es.onerror?.();
			};

			beforeEach(() => {
				vi.useFakeTimers();
			});
			afterEach(() => {
				vi.useRealTimers();
			});

			it('re-opens a refused stream from the last event seen', () => {
				const onEvent = vi.fn();
				runs.events('r', 0, onEvent);
				const first = FakeEventSource.last;
				first.onmessage?.(event(3));

				refused(first);
				vi.runOnlyPendingTimers();

				const second = FakeEventSource.last;
				expect(second).not.toBe(first);
				expect(second.url).toBe('/api/runs/r/events?after_seq=3');
				second.onmessage?.(event(4));
				expect(onEvent).toHaveBeenLastCalledWith(expect.objectContaining({ seq: 4 }));
			});

			it('keeps trying while it is refused', () => {
				runs.events('r', 5, vi.fn());
				const first = FakeEventSource.last;

				refused(first);
				vi.runOnlyPendingTimers();
				const second = FakeEventSource.last;
				refused(second);
				vi.runOnlyPendingTimers();

				expect(FakeEventSource.last).not.toBe(second);
				expect(FakeEventSource.last.url).toBe('/api/runs/r/events?after_seq=5');
			});

			it('leaves a dropped connection to the browser', () => {
				runs.events('r', 0, vi.fn());
				const es = FakeEventSource.last;

				es.readyState = 0; // CONNECTING: the browser is on it
				es.onerror?.();
				vi.runOnlyPendingTimers();

				expect(FakeEventSource.last).toBe(es);
			});

			it('stops trying once unsubscribed', () => {
				const stop = runs.events('r', 0, vi.fn());
				const es = FakeEventSource.last;

				refused(es);
				stop();
				vi.runOnlyPendingTimers();

				expect(FakeEventSource.last).toBe(es);
			});

			it('closes the re-opened stream, not the dead one, when unsubscribed', () => {
				const stop = runs.events('r', 0, vi.fn());
				refused(FakeEventSource.last);
				vi.runOnlyPendingTimers();

				stop();

				expect(FakeEventSource.last.closed).toBe(true);
			});
		});
	});

	describe('the Ask pane', () => {
		describe('when the engine refuses the stream', () => {
			beforeEach(() => {
				vi.useFakeTimers();
			});
			afterEach(() => {
				vi.useRealTimers();
			});

			it('re-opens it from the last message, and says so', () => {
				const onReconnect = vi.fn();
				api.ask.stream('r', vi.fn(), onReconnect);
				const first = FakeEventSource.last;
				first.onopen?.();
				first.onmessage?.({ data: JSON.stringify({ message: { seq: 7, role: 'answer' } }) });

				first.readyState = FakeEventSource.CLOSED;
				first.onerror?.();
				vi.runOnlyPendingTimers();

				const second = FakeEventSource.last;
				expect(second).not.toBe(first);
				expect(second.url).toBe('/api/runs/r/ask/stream?after_seq=7');
				second.onopen?.();
				expect(onReconnect).toHaveBeenCalledOnce();
			});

			it('stops once unsubscribed', () => {
				const stop = api.ask.stream('r', vi.fn());
				const es = FakeEventSource.last;

				es.readyState = FakeEventSource.CLOSED;
				es.onerror?.();
				stop();
				vi.runOnlyPendingTimers();

				expect(FakeEventSource.last).toBe(es);
			});
		});

		it('follows from the start by default', () => {
			api.ask.stream('r', vi.fn());
			expect(FakeEventSource.last.url).toBe('/api/runs/r/ask/stream?after_seq=0');
			api.ask.stream('r', vi.fn(), undefined, 4);
			expect(FakeEventSource.last.url).toBe('/api/runs/r/ask/stream?after_seq=4');
		});

		it('hands on messages, deltas, state and sessions as frames', () => {
			const onFrame = vi.fn();
			api.ask.stream('r', onFrame);
			const es = FakeEventSource.last;
			es.onmessage?.({
				data: JSON.stringify({
					message: { seq: 1, thread_id: 's1', id: 'm', role: 'answer', text: 't', at: 'a' }
				})
			});
			expect(onFrame).toHaveBeenLastCalledWith({
				kind: 'message',
				sessionId: 's1',
				message: expect.objectContaining({ id: 'm', role: 'answer', sessionId: 's1' })
			});
			es.send('delta', { thread_id: 's1', text: 'x', tool: '' });
			expect(onFrame).toHaveBeenLastCalledWith({
				kind: 'delta',
				sessionId: 's1',
				text: 'x',
				tool: undefined
			});
			es.send('delta', { tool: 'read' });
			expect(onFrame).toHaveBeenLastCalledWith({
				kind: 'delta',
				sessionId: '',
				text: '',
				tool: 'read'
			});
			es.send('state', { thread_id: 's2', busy: true, model: 'm' });
			expect(onFrame).toHaveBeenLastCalledWith({
				kind: 'state',
				sessionId: 's2',
				busy: true,
				model: 'm'
			});
			es.send('state', {});
			expect(onFrame).toHaveBeenLastCalledWith({
				kind: 'state',
				sessionId: '',
				busy: false,
				model: undefined
			});
			es.send('thread', {
				thread_id: 's3',
				thread: { id: 's3', model: 'm', busy: false, created_at: 'a', updated_at: 'a' }
			});
			expect(onFrame).toHaveBeenLastCalledWith({
				kind: 'session',
				session: { id: 's3', harnessSession: undefined, model: 'm', busy: false, createdAt: 'a' }
			});
			onFrame.mockClear();
			es.send('thread', {});
			expect(onFrame).not.toHaveBeenCalled();
		});

		it('ignores a keep-alive with no message', () => {
			const onFrame = vi.fn();
			api.ask.stream('r', onFrame);
			FakeEventSource.last.onmessage?.({ data: '{}' });
			expect(onFrame).not.toHaveBeenCalled();
		});

		it('says only when the stream opens again, not the first time', () => {
			const onReconnect = vi.fn();
			api.ask.stream('r', vi.fn(), onReconnect);
			const es = FakeEventSource.last;
			es.onopen?.();
			expect(onReconnect).not.toHaveBeenCalled();
			es.onopen?.();
			expect(onReconnect).toHaveBeenCalledOnce();
		});

		it('closes when unsubscribed', () => {
			const stop = api.ask.stream('r', vi.fn());
			stop();
			expect(FakeEventSource.last.closed).toBe(true);
		});
	});
});

describe('onUnauthorized', () => {
	const answering = (status: number) =>
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => new Response('{}', { status }))
		);

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it('tells the session store when the engine answers 401', async () => {
		const gone = vi.fn();
		onUnauthorized(gone);
		answering(401);
		await client.get({ baseUrl: 'http://engine.test', url: '/api/me' });
		expect(gone).toHaveBeenCalledOnce();
	});

	it('says nothing on any other refusal', async () => {
		const gone = vi.fn();
		onUnauthorized(gone);
		answering(403);
		await client.get({ baseUrl: 'http://engine.test', url: '/api/me' });
		expect(gone).not.toHaveBeenCalled();
	});
});

describe('trackers', () => {
	it('reads a tracker’s statuses, read-only on a remote one, refetched only when asked', async () => {
		const fn = reply('listTrackerStatuses', answer({ statuses: null, read_only: true }));
		await expect(integrations.statuses('i')).resolves.toEqual({ statuses: [], readOnly: true });
		expect(fn).toHaveBeenLastCalledWith({ path: { id: 'i' }, query: undefined });
		await integrations.statuses('i', true);
		expect(fn).toHaveBeenLastCalledWith({ path: { id: 'i' }, query: { refresh: '1' } });
	});

	it('reads a workshop’s ticket statuses and types through the workshop', async () => {
		const st = reply('listWorkshopTicketStatuses', answer({ statuses: [], read_only: false }));
		await expect(projects.ticketStatuses('p')).resolves.toEqual({ statuses: [], readOnly: false });
		expect(st).toHaveBeenLastCalledWith({ path: { id: 'p' } });
		const ty = reply('listWorkshopTicketTypes', answer({ types: [] }));
		await expect(projects.ticketTypes('p')).resolves.toEqual([]);
		expect(ty).toHaveBeenLastCalledWith({ path: { id: 'p' } });
	});

	it('saves the internal tracker’s statuses, replacements only when there are some', async () => {
		const row = {
			id: 's',
			integrationId: 'i',
			remoteId: '',
			name: 'To Do',
			position: 0,
			isDone: false
		};
		const wireRow = {
			id: 's',
			integration_id: 'i',
			remote_id: '',
			name: 'To Do',
			position: 0,
			is_done: false
		};
		const fn = reply('putTrackerStatuses', answer({ statuses: [wireRow], read_only: false }));
		await expect(integrations.saveStatuses('i', [row])).resolves.toEqual({
			statuses: [row],
			readOnly: false
		});
		expect(fn).toHaveBeenLastCalledWith({ path: { id: 'i' }, body: { statuses: [wireRow] } });
		await integrations.saveStatuses('i', [], { old: 'new' });
		expect(fn).toHaveBeenLastCalledWith({
			path: { id: 'i' },
			body: { statuses: [], replace_with: { old: 'new' } }
		});
	});

	it('sends replacements for deleted rows only when there are some', async () => {
		const fn = reply('putTrackerTypes', answer({ types: [] }));
		await integrations.saveTypes('i', []);
		expect(fn).toHaveBeenLastCalledWith({ path: { id: 'i' }, body: { types: [] } });
		await integrations.saveTypes('i', [], { old: 'new' });
		expect(fn).toHaveBeenLastCalledWith({
			path: { id: 'i' },
			body: { types: [], replace_with: { old: 'new' } }
		});
	});
});

describe('refusals', () => {
	it('names the run in the way of a start, in any workshop', async () => {
		reply('startWorkshopTicketRun', refused({ error: 'busy', run_id: 'r9' }));
		const e = await tickets.startRun('p', 'K-1').catch((x: unknown) => x);
		expect(busyRunOf(e)).toBe('r9');
		expect(busyRunOf(new Error('busy'))).toBeUndefined();
	});

	it('tells a 404 from any other refusal', async () => {
		reply('getCliLogin', refused({ error: 'expired' }, 404, 'Not Found'));
		expect(isNotFound(await auth.cliLogin('x').catch((x: unknown) => x))).toBe(true);
		reply('approveCliLogin', refused({ error: 'answered' }));
		expect(isNotFound(await auth.approveCliLogin('x').catch((x: unknown) => x))).toBe(false);
		expect(isNotFound(new Error('404'))).toBe(false);
	});

	it('reads a 409 on a list save as a row still in use', async () => {
		reply('putTrackerStatuses', refused({ error: 'in use' }));
		const e = await integrations.saveStatuses('i', []).catch((x: unknown) => x);
		expect(isInUse(e)).toBe(true);
	});

	it('reads anything but a 409 as no conflict', async () => {
		reply('putTrackerStatuses', refused({ error: 'bad' }, 400, 'Bad Request'));
		const e = await integrations.saveStatuses('i', []).catch((x: unknown) => x);
		expect(isInUse(e)).toBe(false);
	});

	it('says why a source in use cannot go: the engine names the workshops', async () => {
		reply('deleteIntegration', refused({ error: 'used by workshops: shop, lab' }));
		await expect(integrations.remove('i')).rejects.toThrow('used by workshops: shop, lab');
	});
});

// The SDK escapes path values itself: a key with '/' or '#' must reach the
// engine as one segment, so the calls above pass it raw.
describe('a ticket key on the wire', () => {
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it('is one encodeURIComponent-escaped path segment', async () => {
		const fetch = vi.fn(async () => new Response('{}', { status: 200 }));
		vi.stubGlobal('fetch', fetch);
		await client.get({
			baseUrl: 'http://engine.test',
			url: '/api/projects/{id}/tickets/{key}',
			path: { id: 'p', key: 'grp/app#12' }
		});
		const req = (fetch.mock.calls[0] as unknown[])[0] as Request;
		expect(req.url).toBe('http://engine.test/api/projects/p/tickets/grp%2Fapp%2312');
	});
});

describe('notices', () => {
	it('lists the caller’s notices in our shape', async () => {
		reply(
			'listNotices',
			answer([
				{
					id: 'n1',
					user_id: 'u',
					kind: 'channel_failing',
					title: 'Your slack channel is failing',
					count: 2,
					created_at: 'c',
					last_seen_at: 'l'
				}
			])
		);
		await expect(notices.list()).resolves.toEqual([
			{
				id: 'n1',
				kind: 'channel_failing',
				title: 'Your slack channel is failing',
				body: '',
				link: '',
				count: 2,
				createdAt: 'c',
				lastSeenAt: 'l'
			}
		]);
	});

	it('dismisses one by id', async () => {
		const fn = reply('dismissNotice');
		await notices.dismiss('n1');
		expect(fn).toHaveBeenCalledWith({ path: { id: 'n1' } });
	});

	it('dismisses them all', async () => {
		const fn = reply('dismissAllNotices');
		await notices.dismissAll();
		expect(fn).toHaveBeenCalled();
	});
});

describe('swarm', () => {
	it('reads the war room’s snapshot in our shape', async () => {
		reply(
			'getSwarm',
			answer({
				at: 'now',
				units: [
					{
						run_id: 'r1',
						project_id: 'p1',
						ticket_title: 'T',
						flow_name: 'f',
						state: 'running',
						created_at: 'c',
						updated_at: 'u',
						open_pings: 1,
						held: false
					}
				]
			})
		);
		await expect(api.swarm.get()).resolves.toMatchObject({
			at: 'now',
			units: [{ runId: 'r1', projectId: 'p1', title: 'T', state: 'running', openPings: 1 }]
		});
	});
});

// The thin reads and writes: each one reaches its endpoint with its arguments
// as the path, query or body the contract names, and maps what comes back
// without choking on a sparse answer.
describe('the rest of the surface', () => {
	type Case = [string, () => Promise<unknown>, SdkName, unknown, unknown];
	const cases: Case[] = [
		['runs.files', () => runs.files('r'), 'getRunFiles', answer({}), { path: { id: 'r' } }],
		['runs.ports', () => runs.ports('r'), 'getRunPorts', answer({}), { path: { id: 'r' } }],
		['runs.ssh', () => runs.ssh('r'), 'getRunSsh', answer({}), { path: { id: 'r' } }],
		[
			'runs.services',
			() => runs.services('r'),
			'getRunServices',
			answer({}),
			{ path: { id: 'r' } }
		],
		['ask.state', () => ask.state('r'), 'getAsk', answer({}), { path: { id: 'r' } }],
		[
			'ask.send',
			() => ask.send('r', 'why?'),
			'askRun',
			answer({}),
			{ path: { id: 'r' }, body: { text: 'why?' } }
		],
		[
			'ask.send to a session',
			() => ask.send('r', 'why?', 's1'),
			'askRun',
			answer({}),
			{ path: { id: 'r' }, body: { text: 'why?', thread_id: 's1' } }
		],
		[
			'ask.send with files',
			() => ask.send('r', '', 's1', ['a1']),
			'askRun',
			answer({}),
			{ path: { id: 'r' }, body: { text: '', thread_id: 's1', attachment_ids: ['a1'] } }
		],
		[
			'ask.send with no files',
			() => ask.send('r', 'why?', undefined, []),
			'askRun',
			answer({}),
			{ path: { id: 'r' }, body: { text: 'why?' } }
		],
		[
			'ask.newSession',
			() => ask.newSession('r'),
			'newAskThread',
			answer({}),
			{ path: { id: 'r' } }
		],
		[
			'workspace.file',
			() => workspace.file('r', 'a.ts'),
			'getWorkspaceFile',
			answer({}),
			{ path: { id: 'r' }, query: { path: 'a.ts', repo: '' } }
		],
		[
			'workspace.changes',
			() => workspace.changes('r', 'docs'),
			'getWorkspaceChanges',
			answer({}),
			{ path: { id: 'r' }, query: { repo: 'docs' } }
		],
		[
			'workspace.diff',
			() => workspace.diff('r', 'a.ts'),
			'getWorkspaceDiff',
			answer({}),
			{ path: { id: 'r' }, query: { path: 'a.ts', repo: '' } }
		],
		[
			'workspace.pathFile',
			() => workspace.pathFile('r', '~/.bashrc'),
			'getWorkspacePathFile',
			answer({}),
			{ path: { id: 'r' }, query: { path: '~/.bashrc' } }
		],
		[
			'workspace.resolve',
			() => workspace.resolve('r', 'internal/run/run.go'),
			'resolveWorkspacePath',
			answer({}),
			{ path: { id: 'r' }, query: { path: 'internal/run/run.go', repo: '' } }
		],
		[
			'workspace.resolve in a checkout',
			() => workspace.resolve('r', 'a.go', 'lib'),
			'resolveWorkspacePath',
			answer({}),
			{ path: { id: 'r' }, query: { path: 'a.go', repo: 'lib' } }
		],
		['pings.get', () => pings.get('p'), 'getPing', answer({}), { path: { pid: 'p' } }],
		['pings.payload', () => pings.payload('p'), 'getPingFiles', answer({}), { path: { pid: 'p' } }],
		[
			'pings.curation',
			() => pings.curation('p'),
			'getPingCuration',
			answer({}),
			{ path: { pid: 'p' } }
		],
		['tickets.get', () => tickets.get('t'), 'getTicketRecord', answer({}), { path: { id: 't' } }],
		[
			'projects.preflight',
			() => projects.preflight('p'),
			'preflightProject',
			answer({}),
			{ path: { id: 'p' } }
		],
		[
			'projects.envCheck',
			() => projects.envCheck('c'),
			'getEnvCheck',
			answer({}),
			{ path: { id: 'c' } }
		],
		[
			'projects.browser',
			() => projects.browser('p'),
			'getProjectBrowser',
			answer({}),
			{ path: { id: 'p' } }
		],
		[
			'credentials.addKey',
			() => credentials.addKey('acme', 'k', 'work'),
			'createCredential',
			answer({}),
			{ body: { provider: 'acme', key: 'k', name: 'work' } }
		],
		[
			'credentials.rename',
			() => credentials.rename('c', 'home'),
			'renameCredential',
			answer({}),
			{ path: { id: 'c' }, body: { name: 'home' } }
		],
		[
			'credentials.signIn',
			() => credentials.signIn('acme'),
			'startSignIn',
			answer({}),
			{ body: { provider: 'acme' } }
		],
		['files.limits', () => files.limits(), 'getAttachmentLimits', answer({}), undefined],
		[
			'system.harnessOptions',
			() => system.harnessOptions(),
			'listHarnessOptions',
			answer([]),
			undefined
		],
		['system.settings', () => system.settings(), 'getSettings', answer({}), undefined],
		[
			'auth.setup',
			() => auth.setup({ handle: 'lu', email: 'lu@x.test', name: 'Lu', password: 'longenough' }),
			'setupInstance',
			answer({ user: {} }),
			{ body: { handle: 'lu', email: 'lu@x.test', name: 'Lu', password: 'longenough' } }
		],
		['auth.me', () => auth.me(), 'getMe', answer({ user: {} }), undefined],
		[
			'auth.cliLogin',
			() => auth.cliLogin('abcdefgh'),
			'getCliLogin',
			answer({ user_code: 'ABCD-EFGH', name: 'n', expires_at: 'x' }),
			{ path: { code: 'abcdefgh' } }
		],
		[
			'auth.updateMe',
			() => auth.updateMe({ name: 'Lu' }),
			'updateMe',
			answer({ user: {} }),
			{ body: { name: 'Lu' } }
		],
		[
			'users.update',
			() => users.update('u', { role: 'admin' }),
			'updateUser',
			answer({}),
			{ path: { id: 'u' }, body: { role: 'admin' } }
		],
		[
			'projects.addMember',
			() => projects.addMember('p', 'lu@x.test', 'operator'),
			'addMember',
			answer({ user_id: 'u', role: 'operator' }),
			{ path: { id: 'p' }, body: { login: 'lu@x.test', role: 'operator' } }
		],
		[
			'projects.updateMember',
			() => projects.updateMember('p', 'u', 'maintainer'),
			'updateMember',
			answer({ user_id: 'u', role: 'maintainer' }),
			{ path: { id: 'p', uid: 'u' }, body: { role: 'maintainer' } }
		],
		['skills.get', () => skills.get('s'), 'getSkill', answer({ skill: {} }), { path: { id: 's' } }],
		[
			'skills.update',
			() => skills.update('s', { name: 'n', files: [] }),
			'updateSkill',
			answer({}),
			{ path: { id: 's' }, body: { name: 'n', files: [] } }
		],
		[
			'skills.refresh',
			() => skills.refresh('s'),
			'refreshSkill',
			answer({}),
			{ path: { id: 's' } }
		],
		['skillsets.get', () => skillsets.get('k'), 'getSkillset', answer({}), { path: { id: 'k' } }],
		[
			'skillsets.update',
			() => skillsets.update('k', { name: 'n', skillIds: ['s'] }),
			'updateSkillset',
			answer({}),
			{ path: { id: 'k' }, body: { name: 'n', skill_ids: ['s'] } }
		],
		[
			'skillsets.refresh',
			() => skillsets.refresh('k'),
			'refreshSkillset',
			answer({ skillset: {} }),
			{ path: { id: 'k' } }
		]
	];

	it.each(cases)('%s', async (_name, call, sdk, wire, args) => {
		const fn = reply(sdk, wire);
		await call();
		if (args === undefined) expect(fn).toHaveBeenCalledOnce();
		else expect(fn).toHaveBeenCalledWith(args);
	});

	it('asks a tracker for its types, refreshed only when told', async () => {
		const fn = reply('listTrackerTypes', answer({ types: [] }));
		expect(await integrations.types('i')).toEqual([]);
		expect(fn).toHaveBeenLastCalledWith({ path: { id: 'i' }, query: undefined });
		await integrations.types('i', true);
		expect(fn).toHaveBeenLastCalledWith({ path: { id: 'i' }, query: { refresh: '1' } });
	});

	it('reads a negative cap as no cap', async () => {
		reply('getLimits', answer({ max_concurrent_runs: -1, max_environments: 2 }));
		expect(await system.limits()).toMatchObject({ maxConcurrentRuns: null, maxEnvironments: 2 });
	});

	it('checks a custom workspace document, answering its errors', async () => {
		const fn = reply(
			'validateCustomWorkspace',
			answer({ ok: false, errors: ['line 2: unknown key'] })
		);
		await expect(system.checkCustomWorkspace('version: 1\nx: y\n')).resolves.toEqual([
			'line 2: unknown key'
		]);
		expect(fn).toHaveBeenCalledWith({ body: { document: 'version: 1\nx: y\n' } });
		reply('validateCustomWorkspace', answer({ ok: true }));
		await expect(system.checkCustomWorkspace('version: 1\n')).resolves.toEqual([]);
	});

	it('reads the runtime offer', async () => {
		reply('getRuntimeOffer', answer({ offered: false, default: '', approved: [] }));
		await expect(system.runtimeOffer()).resolves.toMatchObject({ offered: false, approved: [] });
	});

	it('reads a workshop’s sandbox usage, newest first, empty when there is none', async () => {
		const fn = reply(
			'getSandboxUsage',
			answer({ runs: [{ run_id: 'r', peak_mem: 1, mem_limit: 2, oom_kills: 0, at: 'T' }] })
		);
		await expect(projects.sandboxUsage('p')).resolves.toEqual([
			{ runId: 'r', peakMem: 1, memLimit: 2, oomKills: 0, at: 'T' }
		]);
		expect(fn).toHaveBeenCalledWith({ path: { id: 'p' } });
		reply('getSandboxUsage', answer({ runs: null }));
		await expect(projects.sandboxUsage('p')).resolves.toEqual([]);
	});
});

describe('the assistant', () => {
	const session = {
		id: 's1',
		user_id: 'u1',
		kind: 'ticket',
		workshop: 'w1',
		subject: 'draft-1',
		model: 'acme/one',
		created_at: 'T0',
		updated_at: 'T1'
	};
	const message = {
		session_id: 's1',
		seq: 2,
		role: 'assistant',
		text: 'done',
		fill: { title: 'x' },
		cost_usd: 0.5,
		at: 'T2'
	};

	it('reads the status, a workshop asked for, every page’s presets and the chosen skillsets', async () => {
		const fn = reply(
			'getAssistant',
			answer({
				enabled: false,
				reason: 'choose a harness',
				choice: {
					integration: '',
					model: '',
					skillsets: [{ id: 'set-1' }, { id: 'set-2', seq: 3 }]
				},
				integrations: null,
				models: null,
				pod: { state: 'absent' },
				repos: [{ workshop: 'w1', name: 'api', ok: true, at: 'T' }],
				pages: {
					flow: { presets: null, repos: true },
					general: { presets: ['Start a run on this ticket.'], repos: true },
					run: { presets: ['Why did this run fail?'], repos: true },
					dashboard: { presets: ['Explain it.'], repos: false },
					odd: { presets: [], repos: false }
				}
			})
		);
		const st = await assistant.status('w1');
		expect(fn).toHaveBeenCalledWith({ query: { workshop: 'w1' } });
		expect(st).toMatchObject({
			enabled: false,
			reason: 'choose a harness',
			choice: { integration: '', model: '', skillsets: [{ id: 'set-1' }, { id: 'set-2', seq: 3 }] },
			integrations: [],
			models: [],
			pod: { state: 'absent', error: undefined },
			repos: [{ workshop: 'w1', name: 'api', ok: true, at: 'T', head: undefined }]
		});
		expect(st.pages).toEqual({
			flow: { presets: [], repos: true },
			general: { presets: ['Start a run on this ticket.'], repos: true },
			run: { presets: ['Why did this run fail?'], repos: true },
			dashboard: { presets: ['Explain it.'], repos: false }
		});
		await assistant.status();
		expect(fn).toHaveBeenLastCalledWith({ query: undefined });
	});

	it.each(['general', 'run', 'dashboard', 'skill'])('keeps a %s session’s kind', async (kind) => {
		reply(
			'openAssistantSession',
			answer({ session: { ...session, kind }, messages: [], busy: false })
		);
		expect((await assistant.open('general', 'palette')).session.kind).toBe(kind);
	});

	it('opens a session and maps its messages', async () => {
		const fn = reply('openAssistantSession', answer({ session, messages: [message], busy: true }));
		const out = await assistant.open('ticket', 'draft-1', 'w1');
		expect(out.busy).toBe(true);
		expect(fn).toHaveBeenCalledWith({
			body: { kind: 'ticket', subject: 'draft-1', workshop_id: 'w1' }
		});
		expect(out.session).toEqual({
			id: 's1',
			kind: 'ticket',
			workshop: 'w1',
			subject: 'draft-1',
			integration: undefined,
			model: 'acme/one',
			createdAt: 'T0',
			updatedAt: 'T1'
		});
		expect(out.messages[0]).toEqual({
			sessionId: 's1',
			seq: 2,
			role: 'assistant',
			text: 'done',
			fill: { title: 'x' },
			error: undefined,
			costUsd: 0.5,
			at: 'T2'
		});
		await assistant.open('skill', 'k');
		expect(fn).toHaveBeenLastCalledWith({
			body: { kind: 'skill', subject: 'k', workshop_id: undefined, fresh: undefined }
		});
		await assistant.open('ticket', 'draft-2', 'w1', { fresh: true });
		expect(fn).toHaveBeenLastCalledWith({
			body: { kind: 'ticket', subject: 'draft-2', workshop_id: 'w1', fresh: true }
		});
	});

	it('reads a session by its id, a null thread as none', async () => {
		const fn = reply('getAssistantSession', answer({ session, messages: null, busy: true }));
		const out = await assistant.session('s1');
		expect(fn).toHaveBeenCalledWith({ path: { id: 's1' } });
		expect(out.session.id).toBe('s1');
		expect(out.messages).toEqual([]);
		expect(out.busy).toBe(true);
	});

	it('sends, picks, warms and stops', async () => {
		const send = reply('sendAssistantMessage', answer({ ...message, role: 'person', fill: null }));
		const m = await assistant.send('s1', 'hi', { title: '' });
		expect(send).toHaveBeenCalledWith({
			path: { id: 's1' },
			body: { text: 'hi', context: { title: '' } }
		});
		expect(m.role).toBe('person');
		expect(m.fill).toBeUndefined();
		const model = reply('setAssistantModel', answer({ ...session, kind: 'odd' }));
		expect((await assistant.setModel('s1', 'acme/two')).kind).toBe('general');
		expect(model).toHaveBeenCalledWith({ path: { id: 's1' }, body: { model: 'acme/two' } });
		const cancel = reply('cancelAssistantTurn');
		await assistant.cancel('s1');
		expect(cancel).toHaveBeenCalledWith({ path: { id: 's1' } });
		const warm = reply('warmAssistant');
		await assistant.warm();
		expect(warm).toHaveBeenCalledWith();
		await assistant.warm('w1');
		expect(warm).toHaveBeenLastCalledWith({ body: { workshop_id: 'w1' } });
		const choice = reply('setAssistantChoice', answer({}));
		await assistant.setChoice({ integration: 'int-1' });
		expect(choice).toHaveBeenCalledWith({
			body: { integration: 'int-1', model: '', skillsets: undefined }
		});
		await assistant.setChoice({
			integration: 'int-1',
			model: 'acme/one',
			skillsets: [{ id: 'set-1' }]
		});
		expect(choice).toHaveBeenLastCalledWith({
			body: { integration: 'int-1', model: 'acme/one', skillsets: [{ id: 'set-1' }] }
		});
		const msgs = reply('listAssistantMessages', answer([message]));
		await assistant.messages('s1', 4);
		expect(msgs).toHaveBeenCalledWith({ path: { id: 's1' }, query: { after: 4 } });
	});
});

describe('the assistant stream', () => {
	class FakeES {
		static last: FakeES;
		static all: FakeES[] = [];
		onerror: (() => void) | null = null;
		listeners: Record<string, (m: { data: string }) => void> = {};
		closed = false;
		readyState = 1;
		static CLOSED = 2;
		constructor(public url: string) {
			FakeES.last = this;
			FakeES.all.push(this);
		}
		addEventListener(name: string, fn: (m: { data: string }) => void) {
			this.listeners[name] = fn;
		}
		close() {
			this.closed = true;
		}
		send(name: string, data: unknown) {
			this.listeners[name]({ data: JSON.stringify(data) });
		}
	}
	beforeEach(() => {
		vi.useFakeTimers();
		FakeES.all = [];
		vi.stubGlobal('EventSource', FakeES);
	});
	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	it('maps every frame, and resumes after the last one seen', () => {
		const got: unknown[] = [];
		const ready = vi.fn();
		const stop = assistant.stream((f) => got.push(f), ready);
		const es = FakeES.last;
		// From now: nothing kept is replayed to a panel just opened.
		expect(es.url).toBe('/api/assistant/stream');
		// Ready once the engine says where the stream starts: it follows.
		expect(ready).not.toHaveBeenCalled();
		es.send('head', { seq: 2 });
		expect(ready).toHaveBeenCalledTimes(1);
		// The engine streams no answer's steps.
		expect(es.listeners).not.toHaveProperty('delta');
		es.send('state', { seq: 4, session: 's1', busy: true });
		es.send('status', { seq: 5, session: 's1', text: 'starting' });
		es.send('fill', { seq: 6, session: 's1', page: 'ticket', subject: 'd', fill: { title: 't' } });
		es.send('fill', { seq: 7, session: 's1', page: 'odd', fill: null });
		es.send('repos', {
			seq: 8,
			workshop: 'w1',
			repos: [{ workshop: 'w1', name: 'a', ok: true, at: 'T' }]
		});
		es.send('repos', { seq: 9, workshop: 'w1', text: 'fetching' });
		es.send('repos', { seq: 10, workshop: 'w1', text: 'failed', error: 'exec refused' });
		es.send('message', {
			seq: 11,
			session: 's1',
			message: { session_id: 's1', seq: 1, role: 'assistant', text: 'x', at: 'T' }
		});
		es.send('message', { seq: 12 });
		es.send('gap', {});
		expect(got).toEqual([
			{ kind: 'state', seq: 4, sessionId: 's1', busy: true },
			{ kind: 'status', seq: 5, sessionId: 's1', text: 'starting' },
			{ kind: 'fill', seq: 6, sessionId: 's1', page: 'ticket', subject: 'd', fill: { title: 't' } },
			{ kind: 'fill', seq: 7, sessionId: 's1', page: 'general', subject: '', fill: null },
			{
				kind: 'repos',
				seq: 8,
				workshop: 'w1',
				text: undefined,
				repos: [expect.objectContaining({ name: 'a' })]
			},
			{ kind: 'repos', seq: 9, workshop: 'w1', text: 'fetching', repos: undefined },
			{
				kind: 'repos',
				seq: 10,
				workshop: 'w1',
				text: 'failed',
				repos: undefined,
				error: 'exec refused'
			},
			expect.objectContaining({ kind: 'message', seq: 11, sessionId: 's1' }),
			{ kind: 'gap' }
		]);
		// A stream the engine closed opens again, after the last frame.
		es.readyState = FakeES.CLOSED;
		es.onerror?.();
		vi.advanceTimersByTime(3000);
		expect(FakeES.last.url).toBe('/api/assistant/stream?after=12');
		// An error on a live stream is the browser's own retry.
		FakeES.last.onerror?.();
		expect(FakeES.all).toHaveLength(2);
		// The engine restarted: its head is behind where the stream was, so
		// the next reconnect resumes from the new head.
		FakeES.last.send('head', { seq: 1 });
		expect(ready).toHaveBeenCalledTimes(2);
		FakeES.last.readyState = FakeES.CLOSED;
		FakeES.last.onerror?.();
		vi.advanceTimersByTime(3000);
		expect(FakeES.last.url).toBe('/api/assistant/stream?after=1');
		stop();
		expect(FakeES.last.closed).toBe(true);
	});
});

describe('custom model providers', () => {
	const gpu = {
		id: 'custom-gpu',
		name: 'GPU',
		baseUrl: 'http://10.0.0.5:11434/v1',
		keyRequired: false
	};
	const wireGpu = {
		id: 'custom-gpu',
		name: 'GPU',
		base_url: 'http://10.0.0.5:11434/v1',
		key_required: false
	};

	it('lists them, none as an empty list', async () => {
		reply('listCustomProviders', answer(null));
		await expect(customProviders.list()).resolves.toEqual([]);
		reply('listCustomProviders', answer([wireGpu]));
		await expect(customProviders.list()).resolves.toEqual([gpu]);
	});

	it('creates and updates with the wire body, the id in the path on update', async () => {
		const created = reply('createCustomProvider', answer(wireGpu));
		await expect(customProviders.create(gpu)).resolves.toEqual(gpu);
		expect(created).toHaveBeenLastCalledWith({ body: wireGpu });
		const updated = reply('updateCustomProvider', answer(wireGpu));
		await customProviders.update(gpu);
		expect(updated).toHaveBeenLastCalledWith({ path: { id: 'custom-gpu' }, body: wireGpu });
	});

	it('removes one', async () => {
		const fn = reply('deleteCustomProvider');
		await customProviders.remove('custom-gpu');
		expect(fn).toHaveBeenLastCalledWith({ path: { id: 'custom-gpu' } });
	});

	it('tests one, reading its models', async () => {
		reply('testCustomProvider', answer({ ok: true, models: ['acme-large'] }));
		await expect(customProviders.test('custom-gpu')).resolves.toEqual({
			ok: true,
			error: undefined,
			models: ['acme-large'],
			warning: undefined
		});
	});
});

describe('views', () => {
	const wireView = {
		id: 'v1',
		user_id: 'u1',
		kind: 'tickets',
		name: 'My TODO',
		position: 0,
		filters: { done: 'open', tickets: { assignee: { me: true } } },
		created_at: 'c',
		updated_at: 'u'
	};
	const view = {
		id: 'v1',
		kind: 'tickets',
		name: 'My TODO',
		position: 0,
		filters: { done: 'open', tickets: { assignee: { me: true } } }
	};

	it('lists one’s views of a kind', async () => {
		const fn = reply('listMyViews', answer([wireView]));
		await expect(views.list('tickets')).resolves.toEqual([view]);
		expect(fn).toHaveBeenCalledWith({ query: { kind: 'tickets' } });
	});

	it('creates a view of a kind', async () => {
		const fn = reply('createMyView', answer(wireView));
		const filters = { done: 'open' as const, tickets: { assignee: { me: true } } };
		await expect(views.create({ kind: 'tickets', name: 'My TODO', filters })).resolves.toEqual(
			view
		);
		expect(fn).toHaveBeenCalledWith({ body: { kind: 'tickets', name: 'My TODO', filters } });
	});

	it('updates a view’s name and filters', async () => {
		const fn = reply('updateMyView', answer({ ...wireView, name: 'Mine' }));
		await expect(views.update('v1', { name: 'Mine', filters: {} })).resolves.toMatchObject({
			name: 'Mine'
		});
		expect(fn).toHaveBeenCalledWith({ path: { id: 'v1' }, body: { name: 'Mine', filters: {} } });
	});

	it('reorders one’s views of a kind', async () => {
		const fn = reply(
			'reorderMyViews',
			answer([
				{ ...wireView, id: 'v2', position: 0 },
				{ ...wireView, position: 1 }
			])
		);
		await expect(views.reorder('tickets', ['v2', 'v1'])).resolves.toMatchObject([
			{ id: 'v2' },
			{ id: 'v1', position: 1 }
		]);
		expect(fn).toHaveBeenCalledWith({ body: { kind: 'tickets', ids: ['v2', 'v1'] } });
	});

	it('deletes a view', async () => {
		const fn = reply('deleteMyView');
		await views.remove('v1');
		expect(fn).toHaveBeenCalledWith({ path: { id: 'v1' } });
	});
});
