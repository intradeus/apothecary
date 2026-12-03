import { EditorView } from '@codemirror/view';
import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { goto } from '$app/navigation';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { ApiError } from '$lib/api/client';
import { activeDesk } from '$lib/desk/active.svelte';
import type { EgressDenial, Run, RunEvent, RunServices } from '$lib/domain';
import { NEUTRAL_MIX, noise } from '$lib/ui/noiseState.svelte';
import { toasts } from '$lib/ui/toast.svelte';
import { fleet } from '$lib/app/fleet.svelte';
import { aRun, aViewerProject } from '$test/fixtures';
import { aSample, settled } from '$test/fixtures/run-components';
import { sizeDesk, tab, windows } from '$test/fixtures/desk';
import { aLiveRun, anAskMessage, anAskState, anEvent, aRaise } from '$test/fixtures/run-views';
import { deferred } from '$test/helpers';
import RunPage from './RunPage.svelte';
import { STREAM_BATCH_MS } from './store.svelte';

// Every call a test does not set stays unanswered, so the fifteen real views
// sit in their loading states and what is left to see is the page's own work.
vi.mock('$lib/api', () => {
	const pending: unknown = Object.assign(() => {}, {
		then: () => pending,
		catch: () => pending,
		finally: () => pending
	});
	const group = () =>
		new Proxy({} as Record<string | symbol, unknown>, {
			get: (fns, name) => (fns[name] ??= vi.fn(() => pending))
		});
	return {
		api: new Proxy({} as Record<string | symbol, unknown>, {
			get: (groups, name) => (groups[name] ??= group())
		})
	};
});

vi.mock('@xterm/xterm', () => ({
	Terminal: class {
		loadAddon() {}
		open() {}
		onData() {}
		dispose() {}
		write() {}
		attachCustomKeyEventHandler() {}
		onSelectionChange = () => ({ dispose() {} });
		getSelection = () => '';
		hasSelection = () => false;
		clearSelection() {}
		paste() {}
		scrollToTop() {}
		scrollToBottom() {}
	}
}));
vi.mock('@xterm/addon-fit', () => ({
	FitAddon: class {
		fit() {}
	}
}));
vi.mock('@xterm/addon-web-links', () => ({ WebLinksAddon: class {} }));

const close = vi.fn();

async function setup(run: Run | null = aLiveRun()) {
	if (run) vi.mocked(api.runs.get).mockResolvedValue({ run, events: [] });
	vi.mocked(api.runs.events).mockReturnValue(close);
	const onretried = vi.fn();
	const view = render(RunPage, { runId: run?.id ?? 'missing', onretried });
	await settled();
	// Resolves once the stream's batch has landed on the page.
	const emit = (e: RunEvent) => {
		vi.mocked(api.runs.events).mock.calls[0][2](e);
		return new Promise((r) => setTimeout(r, STREAM_BATCH_MS + 1));
	};
	return { ...view, onretried, emit };
}

const denial = (host: string): EgressDenial => ({
	host,
	count: 1,
	last: '2026-10-31T12:00:00Z',
	status: 'held'
});
const denied = (...hosts: string[]) =>
	vi.mocked(api.egress.denials).mockResolvedValue(hosts.map(denial));

const selected = (label: string) => expect(tab(label)).toHaveAttribute('aria-selected', 'true');
const countOn = (label: string) => tab(label).textContent;

beforeAll(() => {
	// CodeMirror (the Files viewer) measures text; jsdom lays nothing out.
	Range.prototype.getClientRects = () => [] as unknown as DOMRectList;
	Range.prototype.getBoundingClientRect = () => new DOMRect();
});

beforeEach(() => {
	vi.clearAllMocks();
	localStorage.clear();
	toasts.list = [];
	sizeDesk();
	vi.mocked(api.runs.get).mockReset();
	vi.mocked(api.runs.files).mockResolvedValue({ snapshots: [], attachments: [] } as never);
	vi.mocked(api.egress.denials).mockResolvedValue([]);
	noise.blue = NEUTRAL_MIX;
});

afterEach(() => {
	activeDesk.desk = null;
});

describe('RunPage', () => {
	describe('before the run is here', () => {
		it('says it is connecting', async () => {
			vi.mocked(api.runs.get).mockReturnValue(deferred<never>().promise);
			await setup(null);
			expect(screen.getByText('Connecting…')).toBeInTheDocument();
			expect(screen.queryByRole('tablist')).not.toBeInTheDocument();
			expect(document.title).toBe('Run · Apothecary');
		});

		it('shows why it could not load', async () => {
			vi.mocked(api.runs.get).mockRejectedValue(new Error('no such run'));
			await setup(null);
			expect(screen.getByText('This run could not be loaded.')).toBeInTheDocument();
			expect(screen.getByText('no such run')).toBeInTheDocument();
			expect(screen.queryByText('Connecting…')).not.toBeInTheDocument();
		});

		it('retries the load and carries on', async () => {
			vi.mocked(api.runs.get).mockRejectedValueOnce(new Error('blip'));
			await setup(null);

			vi.mocked(api.runs.get).mockResolvedValue({ run: aLiveRun(), events: [] });
			await userEvent.click(screen.getByRole('button', { name: /retry/i }));

			expect(await screen.findByRole('heading', { level: 1 })).toBeInTheDocument();
			expect(screen.queryByText('This run could not be loaded.')).not.toBeInTheDocument();
		});
	});

	describe('its lifetime', () => {
		it('titles the tab with the run', async () => {
			await setup(aLiveRun({ title: 'Ship it' }));
			expect(document.title).toBe('r_abcd · Ship it · Apothecary');
		});

		it('closes the stream when it leaves', async () => {
			const { unmount } = await setup();
			expect(close).not.toHaveBeenCalled();
			unmount();
			expect(close).toHaveBeenCalledOnce();
		});

		it('hands its desk to the sidebar while it is here', async () => {
			const { unmount } = await setup();
			expect(activeDesk.desk).not.toBeNull();
			unmount();
			expect(activeDesk.desk).toBeNull();
		});

		it.each<[Run['state'], number]>([
			['running', 20],
			['provisioning', 20],
			['waiting_on_human', 80],
			['paused', NEUTRAL_MIX],
			['completed', NEUTRAL_MIX],
			['failed', NEUTRAL_MIX]
		])('colours the backdrop for a %s run', async (state, blue) => {
			await setup(aLiveRun({ state }));
			expect(noise.blue).toBe(blue);
		});

		it('hands the backdrop back when it leaves', async () => {
			const { unmount } = await setup(aLiveRun({ state: 'running' }));
			unmount();
			expect(noise.blue).toBe(NEUTRAL_MIX);
		});

		it('follows the run as its state changes', async () => {
			const { emit } = await setup(aLiveRun({ state: 'running' }));
			vi.mocked(api.runs.get).mockResolvedValue({
				run: aLiveRun({ state: 'waiting_on_human' }),
				events: []
			});
			emit(anEvent(1, 'run_paused'));
			await waitFor(() => expect(noise.blue).toBe(80));
		});
	});

	describe('the windows', () => {
		it('starts on the split layout', async () => {
			await setup();
			expect(windows()[0]).toEqual(['Flow']);
			expect(windows().length).toBeGreaterThan(2);
		});

		it('gives a phone one window with every view', async () => {
			sizeDesk(600, 800);
			await setup();
			await waitFor(() => expect(windows()).toHaveLength(1));
			expect(windows()[0]).toHaveLength(15);
		});

		it('names the flow and its version', async () => {
			await setup(aLiveRun({ flowName: 'builder', flowHash: 'e7c90c12' }));
			expect(screen.getByText('builder @e7c90c')).toBeInTheDocument();
		});

		it('names a flow with no version', async () => {
			await setup(aLiveRun({ flowName: 'builder', flowHash: '' }));
			expect(screen.getByText('builder')).toBeInTheDocument();
		});

		it.each<[string, Run['state'], string]>([
			['live', 'running', 'following'],
			['finished', 'completed', 'closed']
		])('says a %s session is %s', async (_, state, hint) => {
			await setup(aLiveRun({ state }));
			expect(screen.getByText(hint)).toBeInTheDocument();
		});

		it('counts the pings waiting and marks the tab', async () => {
			const { emit } = await setup();
			emit(aRaise(1, 'p1'));
			emit(aRaise(2, 'p2'));
			await waitFor(() => expect(countOn('Pings')).toContain('2'));
			expect(tab('Pings').querySelector('.count')).toHaveClass('hot');
		});

		it('counts every ping, unmarked, once none waits', async () => {
			const { emit } = await setup();
			emit(aRaise(1, 'p1'));
			emit(anEvent(2, 'ping_answered', { ping_id: 'p1', answer: 'approve' }));
			await waitFor(() => expect(countOn('Pings')).toContain('1'));
			expect(tab('Pings').querySelector('.count')).not.toHaveClass('hot');
		});

		it('leaves the transcript out of the timeline count', async () => {
			const { emit } = await setup();
			emit(anEvent(1, 'stage_started', { stage_id: 'a' }));
			emit(anEvent(2, 'agent_message', { segment: 's', text: 'Hi' }));
			emit(anEvent(3, 'agent_tool', { tool_call_id: 't' }));
			await waitFor(() => expect(countOn('Timeline')).toContain('1'));
			expect(countOn('Timeline')).not.toContain('3');
		});

		it('counts the record: what was captured and what was attached', async () => {
			vi.mocked(api.runs.files).mockResolvedValue({
				snapshots: [{ id: 's1' }, { id: 's2' }],
				attachments: [{ id: 'a1' }]
			} as never);
			await setup();
			expect(countOn('Record')).toContain('3');
		});

		it('counts held hosts on the Egress tab and marks it', async () => {
			denied('a.test', 'b.test');
			await setup();
			expect(countOn('Egress')).toContain('2');
			expect(tab('Egress').querySelector('.count')).toHaveClass('hot');
		});

		describe('the Services tab', () => {
			const services = (...states: string[]) =>
				vi.mocked(api.runs.services).mockResolvedValue({
					workspace: true,
					services: states.map((state, i) => ({
						name: `s${i}`,
						state,
						ports: []
					}))
				} as unknown as RunServices);

			it('counts the healthy', async () => {
				services('healthy', 'healthy', 'starting');
				await setup();
				expect(countOn('Services')).toContain('2');
				expect(tab('Services').querySelector('.count')).not.toHaveClass('bad');
			});

			it('raises the alarm for an unhealthy one', async () => {
				services('healthy', 'unhealthy');
				await setup();
				expect(tab('Services').querySelector('.count')).toHaveClass('bad');
			});
		});

		it('counts the ports seen', async () => {
			vi.mocked(api.runs.ports).mockResolvedValue({
				exposed: [],
				observed: [{ port: 3000 }, { port: 4000 }]
			} as never);
			await setup();
			expect(countOn('Ports')).toContain('2');
		});
	});

	describe('held hosts', () => {
		it('asks about them, by name', async () => {
			denied('a.test', 'b.test');
			await setup();
			expect(screen.getByText(/^Egress held/)).toBeInTheDocument();
			expect(screen.getByText(/a\.test/)).toBeInTheDocument();
			expect(screen.getByText(/b\.test/)).toBeInTheDocument();
		});

		it('says nothing with none', async () => {
			await setup();
			expect(screen.queryByText(/^Egress held/)).not.toBeInTheDocument();
		});

		it('opens the Egress window on the held hosts', async () => {
			denied('a.test');
			await setup();
			await userEvent.click(tab('Services'));

			await userEvent.click(screen.getByRole('button', { name: 'Review' }));

			selected('Egress');
			expect(await screen.findByRole('radio', { name: /^Held/ })).toHaveAttribute(
				'aria-checked',
				'true'
			);
		});

		it('snoozes on dismiss, without ruling on them', async () => {
			denied('a.test');
			await setup();
			await userEvent.click(screen.getByRole('button', { name: /dismiss/i }));
			expect(screen.queryByText(/^Egress held/)).not.toBeInTheDocument();
			expect(api.egress.denials).toHaveBeenCalled();
		});

		it('stops asking once the run is over', async () => {
			denied('a.test');
			const { emit } = await setup();
			expect(screen.getByText(/^Egress held/)).toBeInTheDocument();

			vi.mocked(api.runs.get).mockResolvedValue({
				run: aLiveRun({ state: 'completed' }),
				events: []
			});
			emit(anEvent(1, 'run_completed'));

			await waitFor(() => expect(screen.queryByText(/^Egress held/)).not.toBeInTheDocument());
		});
	});

	describe('a workspace in an unknown state', () => {
		const lost = () => aLiveRun({ envStatus: 'unknown' });

		it('says so', async () => {
			await setup(lost());
			expect(screen.getByText('Workspace unknown')).toBeInTheDocument();
			expect(
				screen.getByText(/Provisioner unreachable — check the integration token/)
			).toBeInTheDocument();
		});

		it('says nothing of a healthy one', async () => {
			await setup();
			expect(screen.queryByText('Workspace unknown')).not.toBeInTheDocument();
		});

		it('points at the integrations', async () => {
			await setup(lost());
			await userEvent.click(screen.getByRole('button', { name: 'Integrations' }));
			expect(goto).toHaveBeenCalledWith('/system/integrations');
		});

		it('can be dismissed', async () => {
			await setup(lost());
			await userEvent.click(screen.getByRole('button', { name: /dismiss/i }));
			expect(screen.queryByText('Workspace unknown')).not.toBeInTheDocument();
		});
	});

	describe('a broken workspace', () => {
		const broken = (state: Run['state']) => aLiveRun({ state, envStatus: 'broken' });
		const banner = () =>
			screen.getByText('Workspace broken').closest('[role="alert"]') as HTMLElement;

		it('says why and that the checkout is kept, never the integration token', async () => {
			await setup(broken('paused'));
			expect(screen.getByText('Workspace broken')).toBeInTheDocument();
			expect(
				within(banner()).getByText(/stopped responding.*checkout is kept/)
			).toBeInTheDocument();
			expect(screen.queryByText(/integration token/)).not.toBeInTheDocument();
			expect(screen.queryByText('Workspace unknown')).not.toBeInTheDocument();
		});

		it('says nothing of a healthy one', async () => {
			await setup();
			expect(screen.queryByText('Workspace broken')).not.toBeInTheDocument();
		});

		it('rebuilds a paused run, busy in the header too', async () => {
			const job = deferred<never>();
			vi.mocked(api.runs.rebuild).mockReturnValue(job.promise);
			const run = broken('paused');
			await setup(run);
			expect(within(banner()).queryByText(/Pause the run/)).not.toBeInTheDocument();

			await userEvent.click(within(banner()).getByRole('button', { name: 'Rebuild' }));

			expect(api.runs.rebuild).toHaveBeenCalledExactlyOnceWith(run.id, false);
			const header = screen.getByRole('banner');
			expect(within(header).getByRole('button', { name: /^rebuild\W*$/i })).toHaveAttribute(
				'aria-busy',
				'true'
			);
			job.resolve(undefined as never);
		});

		it('pauses a running run first, and says so', async () => {
			const run = broken('running');
			await setup(run);
			expect(within(banner()).getByText(/Pause the run, then rebuild\./)).toBeInTheDocument();
			expect(within(banner()).queryByRole('button', { name: 'Rebuild' })).not.toBeInTheDocument();

			await userEvent.click(within(banner()).getByRole('button', { name: 'Pause' }));

			expect(api.runs.pause).toHaveBeenCalledExactlyOnceWith(run.id);
		});

		it('offers nothing it cannot do on an archived run', async () => {
			await setup({ ...broken('failed'), archivedAt: '2026-10-31T12:00:00Z' });
			expect(
				within(banner())
					.getAllByRole('button')
					.map((b) => b.textContent)
			).toEqual(['Dismiss']);
			expect(within(banner()).queryByText(/Pause the run/)).not.toBeInTheDocument();
		});

		it('offers a viewer of the workshop neither remedy', async () => {
			fleet.projects = [aViewerProject({ id: 'p1' })];
			await setup({ ...broken('paused'), projectId: 'p1' });
			expect(
				within(banner())
					.getAllByRole('button')
					.map((b) => b.textContent)
			).toEqual(['Dismiss']);
			fleet.projects = [];
		});

		it('can be dismissed', async () => {
			await setup(broken('paused'));
			await userEvent.click(within(banner()).getByRole('button', { name: /dismiss/i }));
			expect(screen.queryByText('Workspace broken')).not.toBeInTheDocument();
		});
	});

	describe('a failed action', () => {
		async function fail() {
			vi.mocked(api.runs.pause).mockRejectedValue(new Error('the engine refused'));
			const view = await setup(aLiveRun({ state: 'running' }));
			await userEvent.click(screen.getByRole('button', { name: /^pause/i }));
			return view;
		}

		it('shows under the header', async () => {
			await fail();
			expect(await screen.findByText('the engine refused')).toBeInTheDocument();
		});

		it('can be dismissed', async () => {
			await fail();
			const cause = await screen.findByText('the engine refused');
			const card = cause.closest('[role="alert"]') as HTMLElement;
			await userEvent.click(within(card).getByRole('button', { name: /dismiss/i }));
			expect(screen.queryByText('the engine refused')).not.toBeInTheDocument();
		});
	});

	describe('a stage pill', () => {
		const RECIPE = 'name: f\nversion: 5\nmain:\n  - { id: build, type: agent }\n';
		const inRecipe = () => aLiveRun({ projectId: 'p1' });
		const pill = () => screen.findByTitle(/build · agent/);
		const started = anEvent(1, 'stage_started', { stage_id: 'build', attempt: 1 });

		beforeEach(() => {
			vi.mocked(api.flows.workshopVersion).mockResolvedValue({ yaml: RECIPE } as never);
		});

		it('opens the session of a stage still going', async () => {
			const { emit } = await setup(inRecipe());
			emit(started);
			await userEvent.click(tab('Timeline'));
			selected('Timeline');

			await userEvent.click(await pill());

			selected('Session');
		});

		it('opens the session of a stage not started at all', async () => {
			await setup(inRecipe());
			await userEvent.click(tab('Timeline'));
			await userEvent.click(await pill());
			selected('Session');
		});

		it.each(['stage_completed', 'stage_failed', 'stage_paused'])(
			'opens the log once it has %s',
			async (type) => {
				const { emit } = await setup(inRecipe());
				void emit(started);
				await emit(anEvent(2, type, { stage_id: 'build', duration_ms: 1000 }));

				await userEvent.click(await pill());

				selected('Logs');
			}
		);

		it("does not count another stage's finish", async () => {
			const { emit } = await setup(inRecipe());
			emit(started);
			emit(anEvent(2, 'stage_completed', { stage_id: 'other', duration_ms: 1000 }));
			await userEvent.click(tab('Timeline'));

			await userEvent.click(await pill());

			selected('Session');
		});
	});

	describe('a path a message names', () => {
		const PATH = 'internal/run/run.go';
		const said = (text: string) => anEvent(1, 'agent_message', { segment: 's', text });
		const link = () => screen.findByRole('button', { name: `${PATH}:336` });
		const toastTexts = () => toasts.list.map((x) => x.text);
		const lines = Array.from({ length: 400 }, (_, i) => `line ${i + 1}`).join('\n');

		beforeEach(() => {
			vi.mocked(api.workspace.stat).mockResolvedValue([]);
			vi.mocked(api.workspace.tree).mockResolvedValue([]);
			vi.mocked(api.workspace.file).mockResolvedValue({
				path: PATH,
				size: 10,
				binary: false,
				truncated: false,
				content: lines,
				mtime: '1'
			});
		});

		it('opens in Files at its line', async () => {
			vi.mocked(api.workspace.resolve).mockResolvedValue({
				loc: { repo: '', path: PATH },
				dir: false
			});
			const { emit } = await setup();
			await emit(said(`Fixed in \`${PATH}:336\`.`));

			await userEvent.click(await link());

			expect(api.workspace.resolve).toHaveBeenCalledExactlyOnceWith(aLiveRun().id, PATH);
			selected('Files');
			expect(await screen.findByRole('tab', { name: /run\.go/ })).toHaveAttribute(
				'aria-selected',
				'true'
			);
			const content = await screen.findByRole('textbox', { name: `Contents of ${PATH}` });
			const view = EditorView.findFromDOM(content)!;
			await waitFor(() => {
				const sel = view.state.selection.main;
				expect(view.state.doc.lineAt(sel.from).number).toBe(336);
			});
			expect(api.workspace.file).toHaveBeenCalledWith(aLiveRun().id, PATH, '');
		});

		it('opens a range, and a file without a line', async () => {
			vi.mocked(api.workspace.resolve).mockResolvedValue({
				loc: { repo: '', path: PATH },
				dir: false
			});
			const { emit } = await setup();
			await emit(said(`See ${PATH}:4-9 and \`${PATH}\`.`));

			await userEvent.click(await screen.findByRole('button', { name: `${PATH}:4-9` }));
			const view = EditorView.findFromDOM(
				await screen.findByRole('textbox', { name: `Contents of ${PATH}` })
			)!;
			await waitFor(() => {
				const sel = view.state.selection.main;
				expect(view.state.doc.lineAt(sel.from).number).toBe(4);
				expect(view.state.doc.lineAt(sel.to).number).toBe(9);
			});

			await userEvent.click(tab('Session'));
			await userEvent.click(await screen.findByRole('button', { name: PATH }));
			selected('Files');
		});

		it('shows a folder in the tree', async () => {
			vi.mocked(api.workspace.resolve).mockResolvedValue({
				loc: { repo: '', path: 'internal/run' },
				dir: true
			});
			const { emit } = await setup();
			await emit(said(`Fixed in \`${PATH}:336\`.`));

			await userEvent.click(await link());

			selected('Files');
			await waitFor(() =>
				expect(api.workspace.tree).toHaveBeenCalledWith(aLiveRun().id, 'internal/run', '')
			);
			expect(screen.queryByRole('tablist', { name: 'Open files' })).not.toBeInTheDocument();
		});

		it.each([
			[404, `${PATH} is not in the workspace.`],
			[501, 'This workspace predates opening linked paths: restart or rebuild it.'],
			[500, 'boom']
		])('says why on a %i, and opens nothing', async (status, text) => {
			vi.mocked(api.workspace.resolve).mockRejectedValue(new ApiError('boom', status, null));
			const { emit } = await setup();
			await emit(said(`Fixed in \`${PATH}:336\`.`));

			await userEvent.click(await link());

			await waitFor(() => expect(toastTexts()).toEqual([text]));
			expect(screen.queryByRole('tablist', { name: 'Open files' })).not.toBeInTheDocument();
			expect(api.workspace.file).not.toHaveBeenCalled();
		});

		it('says the workspace is gone, asking nothing', async () => {
			const { emit } = await setup(aLiveRun({ envStatus: 'absent' }));
			await emit(said(`Fixed in \`${PATH}:336\`.`));

			await userEvent.click(await link());

			expect(toastTexts()).toEqual([`The workspace is gone: ${PATH} cannot be opened.`]);
			expect(api.workspace.resolve).not.toHaveBeenCalled();
		});

		it('opens from Ask too, and an annotation sent there shows Ask again', async () => {
			vi.mocked(api.workspace.resolve).mockResolvedValue({
				loc: { repo: '', path: PATH },
				dir: false
			});
			vi.mocked(api.ask.state).mockResolvedValue(
				anAskState({
					messages: [anAskMessage({ role: 'answer', text: `See \`${PATH}:336\`.` })]
				})
			);
			vi.mocked(api.ask.stream).mockReturnValue(() => {});
			await setup();
			await userEvent.click(tab('Ask'));

			await userEvent.click(await link());

			selected('Files');
			const view = EditorView.findFromDOM(
				await screen.findByRole('textbox', { name: `Contents of ${PATH}` })
			)!;
			await waitFor(() => expect(view.state.selection.main.empty).toBe(false));
			const send = await screen.findByRole('button', { name: 'Send to Ask' });
			await waitFor(() => expect(send).toBeEnabled());
			await userEvent.click(send);

			selected('Ask');
		});
	});

	describe('a window with nothing behind it', () => {
		const toRecord = () => screen.queryAllByRole('button', { name: 'Open the Record' });
		const goesAway = (emit: (e: RunEvent) => void) => {
			vi.mocked(api.runs.get).mockResolvedValue({
				run: aLiveRun({ envStatus: 'absent' }),
				events: []
			});
			emit(anEvent(1, 'env_destroyed'));
		};

		it('sends Vitals to the Record', async () => {
			await setup(aRun());
			expect(screen.getByText('No workspace yet')).toBeInTheDocument();
			await userEvent.click(toRecord()[0]);
			selected('Record');
		});

		it('does the same on Ports', async () => {
			await setup(aRun());
			expect(toRecord()).toHaveLength(1);
			await userEvent.click(tab('Ports'));
			await waitFor(() => expect(toRecord()).toHaveLength(2));
		});

		it('shows the real windows while there is a workspace', async () => {
			await setup();
			await userEvent.click(tab('Ports'));
			await settled();
			expect(toRecord()).toEqual([]);
		});

		// The samples outlive the workspace on this page, so a run watched to its
		// end keeps its graphs; ports were live facts and have nothing left.
		it('keeps the graphs of a workspace that went away while watching', async () => {
			vi.mocked(api.runs.resources).mockResolvedValue([aSample(), aSample()]);
			const { emit } = await setup();
			await userEvent.click(tab('Ports'));
			await settled();

			goesAway(emit);

			await waitFor(() => expect(toRecord()).toHaveLength(1));
		});

		it('gives way too with too few samples to draw', async () => {
			vi.mocked(api.runs.resources).mockResolvedValue([aSample()]);
			const { emit } = await setup();
			await userEvent.click(tab('Ports'));
			await settled();

			goesAway(emit);

			await waitFor(() => expect(toRecord()).toHaveLength(2));
		});
	});
});
