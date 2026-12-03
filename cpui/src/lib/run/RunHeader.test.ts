import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { goto } from '$app/navigation';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import { session } from '$lib/app/session.svelte';
import { DeskState } from '$lib/desk/deskState.svelte';
import type { Me, Run } from '$lib/domain';
import { toasts } from '$lib/ui/toast.svelte';
import { takeFlowFill } from '$lib/assistant/handoff';
import { aProject, aRun, aViewerProject } from '$test/fixtures';
import { aFlow, settled } from '$test/fixtures/run-components';
import { aLiveRun, aViewStore } from '$test/fixtures/run-views';
import { deferred } from '$test/helpers';
import { HeaderActions } from './header/actions.svelte';
import RunHeader from './RunHeader.svelte';
import AssistantStub from '$test/fixtures/AssistantStub.svelte';

// The assistant's page mode, as the shell would hold it beside the page.
beforeEach(() => void render(AssistantStub));

vi.mock('$lib/api', () => ({
	api: {
		runs: {
			get: vi.fn(),
			pause: vi.fn(),
			play: vi.fn(),
			retry: vi.fn(),
			abort: vi.fn(),
			archive: vi.fn(),
			rebuild: vi.fn(),
			openEditor: vi.fn(),
			ssh: vi.fn(),
			ports: vi.fn(),
			services: vi.fn(),
			mrStatus: vi.fn(),
			rerun: vi.fn()
		},
		files: { upload: vi.fn(), limits: vi.fn() },
		configurations: { list: vi.fn() },
		flows: { inWorkshop: vi.fn(), getInWorkshop: vi.fn() },
		projects: { harnesses: vi.fn(), mergeRequests: vi.fn() },
		skillsets: { list: vi.fn(), versions: vi.fn() }
	}
}));

function setup(run: Run = aLiveRun({ state: 'paused' })) {
	vi.mocked(api.runs.get).mockResolvedValue({ run, events: [] });
	const rs = aViewStore(run);
	const desk = new DeskState();
	const onretried = vi.fn();
	const actions = new HeaderActions();
	render(RunHeader, { rs, desk, actions, onretried });
	return { rs, desk, actions, onretried, run };
}

const btn = (name: string | RegExp) => screen.getByRole('button', { name });
const env = () => btn(/^env/i);
const rebuild = () => btn(/^rebuild\W*$/i);

describe('RunHeader', () => {
	beforeEach(() => {
		vi.resetAllMocks();
		toasts.list = [];
		vi.spyOn(fleet, 'refresh').mockResolvedValue();
		vi.mocked(api.runs.ssh).mockResolvedValue({ enabled: false, reason: 'Off here' } as never);
		vi.mocked(api.runs.ports).mockResolvedValue({ exposed: [], observed: [] } as never);
		vi.mocked(api.runs.services).mockResolvedValue({ workspace: true, services: [] });
		vi.mocked(api.runs.mrStatus).mockResolvedValue([]);
		vi.mocked(api.files.limits).mockResolvedValue(null as never);
		vi.mocked(api.configurations.list).mockResolvedValue([]);
		vi.mocked(api.flows.inWorkshop).mockResolvedValue([aFlow({ name: 'builder' })]);
		vi.mocked(api.flows.getInWorkshop).mockResolvedValue(aFlow());
		vi.mocked(api.projects.harnesses).mockResolvedValue([]);
		vi.mocked(api.skillsets.list).mockResolvedValue([]);
		vi.mocked(api.runs.rebuild).mockResolvedValue(undefined as never);
	});

	it("keeps the run's controls apart from the workspace's", () => {
		setup();
		expect(screen.getByRole('heading', { level: 1 })).toBeInTheDocument();
		expect(btn(/^play/i)).toBeEnabled();
		expect(env()).toBeEnabled();
		expect(btn(/^editor/i)).toBeEnabled();
	});

	it('shows the merge requests when the run has some', () => {
		const mrs = [{ repo: 'repo', iid: 20, url: 'https://git.test/20', branch: 'b' }];
		setup(aLiveRun({ mrs } as Partial<Run>));
		expect(screen.getByRole('link', { name: /^!20/ })).toBeInTheDocument();
	});

	describe('the Env menu', () => {
		it('stays shut until asked', () => {
			setup();
			expect(screen.queryByText('Environment')).not.toBeInTheDocument();
			expect(env()).toHaveAttribute('aria-expanded', 'false');
		});

		it('opens from its button, beside it', async () => {
			const { run } = setup();
			await userEvent.click(env());
			expect(screen.getByText('Environment')).toBeInTheDocument();
			expect(env()).toHaveAttribute('aria-expanded', 'true');
			expect(api.runs.ssh).toHaveBeenCalledWith(run.id);
			expect(await screen.findByText('Off here')).toBeInTheDocument();
		});

		it('cannot open with no workspace', () => {
			setup(aRun());
			expect(env()).toBeDisabled();
		});
	});

	describe('the rebuild menu', () => {
		it('opens from its button', async () => {
			setup();
			expect(rebuild()).toHaveAttribute('aria-expanded', 'false');
			await userEvent.click(rebuild());
			expect(screen.getByRole('button', { name: /^rebuild without cache/i })).toBeInTheDocument();
			expect(rebuild()).toHaveAttribute('aria-expanded', 'true');
		});

		it('holds the run and the workspace while a build runs', async () => {
			const job = deferred<never>();
			vi.mocked(api.runs.rebuild).mockReturnValue(job.promise);
			const { run } = setup();

			await userEvent.click(rebuild());
			await userEvent.click(btn(/^rebuild workspace/i));

			expect(api.runs.rebuild).toHaveBeenCalledWith(run.id, false);
			await waitFor(() => expect(btn(/^play/i)).toBeDisabled());
			expect(rebuild()).toHaveAttribute('aria-busy', 'true');

			job.resolve(undefined as never);
			await waitFor(() => expect(btn(/^play/i)).toBeEnabled());
		});

		it('reads what is in flight from the actions it was given', async () => {
			const { actions } = setup();
			const build = deferred<boolean>();
			void actions.run('rebuild', () => build.promise);
			await waitFor(() => expect(rebuild()).toHaveAttribute('aria-busy', 'true'));
			build.resolve(true);
		});

		it('goes through the store, so a failed build lands on the page', async () => {
			vi.mocked(api.runs.rebuild).mockRejectedValue(new Error('no image'));
			const { rs } = setup();
			await userEvent.click(rebuild());
			await userEvent.click(btn(/^rebuild workspace/i));
			await waitFor(() => expect(rs.error).toBe('no image'));
		});

		it('reaches the desk it was given', async () => {
			const { desk } = setup();
			const reveal = vi.spyOn(desk, 'reveal');
			await userEvent.click(rebuild());
			await userEvent.click(btn(/^rebuild workspace/i));
			toasts.list[0].action?.run();
			expect(reveal).toHaveBeenCalledWith('logs');
		});
	});

	it('tells the page a retry went through', async () => {
		vi.mocked(api.runs.retry).mockResolvedValue(undefined as never);
		const { onretried } = setup(aLiveRun({ state: 'failed' }));
		await userEvent.click(btn(/retry/i));
		await waitFor(() => expect(onretried).toHaveBeenCalledOnce());
	});

	describe('a new run from this one', () => {
		const failed = () => aLiveRun({ state: 'failed', projectId: 'p1' });
		const start = async () => {
			await userEvent.click(btn('New run from this…'));
			await settled();
			await userEvent.click(btn('Start new run'));
		};

		beforeEach(() => {
			// The run's workshop is the caller's own: a rerun is theirs to start.
			fleet.projects = [aProject({ id: 'p1' })];
			vi.mocked(api.runs.rerun).mockResolvedValue('01NEWRUN00000000000000WXYZ');
		});

		it('opens the modal on this run', async () => {
			setup(failed());
			expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
			await userEvent.click(btn('New run from this…'));
			expect(screen.getByRole('dialog', { name: 'New run from r_abcd' })).toBeInTheDocument();
		});

		it('goes to the new run', async () => {
			setup(failed());
			await start();
			await waitFor(() => expect(goto).toHaveBeenCalledWith('/runs/01NEWRUN00000000000000WXYZ'));
		});

		it('says so, with a way back to this one', async () => {
			const { run } = setup(failed());
			await start();
			await waitFor(() => expect(toasts.list.length).toBeGreaterThan(0));

			const [started] = toasts.list;
			expect(started.text).toBe('New run r_wxyz started');
			expect(started.action?.label).toBe('Back to r_abcd');

			vi.mocked(goto).mockClear();
			started.action?.run();
			expect(goto).toHaveBeenCalledExactlyOnceWith(`/runs/${run.id}`);
		});
	});

	describe('the local assistant', () => {
		const modal = () => screen.queryByRole('region', { name: 'Fill assistant' });
		const offer = async (fill: unknown) => {
			const box = screen.getByRole('textbox', { name: 'fill' });
			await userEvent.clear(box);
			box.focus();
			await userEvent.paste(JSON.stringify(fill));
			await userEvent.click(btn('offer the fill'));
		};
		const open = async (over: Partial<Run> = {}) => {
			const { run } = setup(aLiveRun({ projectId: 'p1', state: 'failed', ...over }));
			expect(modal()).not.toBeInTheDocument();
			await userEvent.click(btn('Fill with the assistant'));
			return run;
		};

		beforeEach(() => {
			sessionStorage.clear();
			// The run's workshop is the caller's own: its flows are in their library.
			fleet.projects = [aProject({ id: 'p1' })];
		});

		it('opens on this run, reading it as it stands', async () => {
			const mrs = [{ repo: 'repo', iid: 20, url: 'https://git.test/20', branch: 'b' }];
			const run = await open({ mrs } as Partial<Run>);
			expect(modal()!.dataset).toMatchObject({ kind: 'run', subject: run.id, workshop: 'p1' });
			await userEvent.click(btn('read the page'));
			const read = JSON.parse(screen.getByRole('status', { name: 'page state' }).textContent!);
			expect(read).toEqual({
				run: run.id,
				title: 'Add idempotency keys',
				state: 'failed',
				flow: 'builder',
				flow_hash: 'e7c90c12',
				open_pings: 0,
				merge_requests: ['https://git.test/20']
			});
		});

		it('takes a proposed flow change to the library’s flow editor', async () => {
			await open();
			await offer({ flow: 'builder', yaml: 'name: builder\n' });
			expect(
				screen.getByText('The assistant proposes a change to the flow builder.')
			).toBeInTheDocument();
			await userEvent.click(btn('Open in the flow editor'));
			expect(goto).toHaveBeenCalledWith('/flows/builder');
			expect(takeFlowFill('', 'builder')).toBe('name: builder\n');
			expect(screen.queryByText(/proposes a change/)).not.toBeInTheDocument();
		});

		it('offers the editor to the workshop’s owner only; anyone else copies the YAML', async () => {
			fleet.projects = [aViewerProject({ id: 'p1' })];
			const user = userEvent.setup();
			const write = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue();
			try {
				await open();
				await offer({ flow: 'builder', yaml: 'name: builder\n' });
				expect(screen.queryByRole('button', { name: 'Open in the flow editor' })).toBeNull();
				expect(screen.getByText(/only they can open it in the flow editor/)).toBeInTheDocument();
				await user.click(btn('Copy the YAML'));
				expect(write).toHaveBeenCalledWith('name: builder\n');
			} finally {
				write.mockRestore();
			}
		});

		it('knows the owner by the session when the workshop says no role', async () => {
			fleet.projects = [aViewerProject({ id: 'p1', ownerId: 'u7' })];
			session.me = { user: { id: 'u7', handle: 'me', name: 'Me', role: 'member' } } as Me;
			try {
				await open();
				await offer({ flow: 'builder', yaml: 'name: builder\n' });
				expect(btn('Open in the flow editor')).toBeInTheDocument();
			} finally {
				session.me = null;
			}
		});

		it('keeps a change this tab cannot hold, saying so, with its YAML to copy', async () => {
			const user = userEvent.setup();
			const set = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
				throw new DOMException('denied', 'SecurityError');
			});
			const write = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue();
			try {
				await open();
				await offer({ flow: 'builder', yaml: 'name: builder\n' });
				await user.click(btn('Open in the flow editor'));
				expect(goto).not.toHaveBeenCalled();
				expect(screen.getByText(/proposes a change/)).toBeInTheDocument();
				expect(screen.getByRole('alert')).toHaveTextContent(/session storage is off/);

				await user.click(btn('Copy the YAML'));
				expect(write).toHaveBeenCalledWith('name: builder\n');
				await waitFor(() => expect(toasts.list.map((x) => x.text)).toEqual(['Copied the YAML']));

				write.mockRejectedValue(new Error('denied'));
				await user.click(btn('Copy the YAML'));
				await waitFor(() =>
					expect(toasts.list.map((x) => [x.text, x.tone])).toContainEqual([
						'Could not copy — the browser refused clipboard access.',
						'bad'
					])
				);

				set.mockRestore();
				await user.click(btn('Open in the flow editor'));
				expect(goto).toHaveBeenCalledWith('/flows/builder');
				expect(screen.queryByRole('alert')).not.toBeInTheDocument();
			} finally {
				set.mockRestore();
				write.mockRestore();
			}
		});

		it('drops a proposed change, and ignores what is not one', async () => {
			await open();
			await offer({ yaml: 'no flow' });
			expect(screen.queryByText(/proposes a change/)).not.toBeInTheDocument();
			await offer({ flow: 'ship', yaml: 'name: ship\n' });
			await userEvent.click(btn(/Dismiss/));
			expect(screen.queryByText(/proposes a change/)).not.toBeInTheDocument();
			expect(goto).not.toHaveBeenCalled();
		});

		it('is not offered on a run outside any workshop', () => {
			setup(aLiveRun());
			expect(screen.queryByRole('button', { name: 'Fill with the assistant' })).toBeNull();
		});
	});
});
