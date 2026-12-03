import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { api } from '$lib/api';
import type { Configuration, ConfigurationDefault, MergeRequestRow } from '$lib/domain';
import { toasts } from '$lib/ui/toast.svelte';
import { aWorkshop } from '$test/fixtures/app.svelte';
import { aConfiguration, aDefault, aViewerProject } from '$test/fixtures';
import { deferred } from '$test/helpers';
import MergeRequestsTab from './MergeRequestsTab.svelte';

vi.mock('$lib/api', () => ({
	api: { projects: { mergeRequests: vi.fn(), startRunOnMR: vi.fn() } }
}));

const project = aWorkshop({ id: 'p1' });
const reviewer = aConfiguration({
	id: 'c-rev',
	name: 'reviewer',
	flowName: 'reviewer',
	operatesOn: 'merge_request'
});
const glance = aConfiguration({
	id: 'c-glance',
	name: 'a glance',
	flowName: 'glancer',
	operatesOn: 'merge_request'
});
const builder = aConfiguration({ id: 'c-build', name: 'builder' });
const mine = { configurations: [reviewer], defaults: [] };
const row = (over: Partial<MergeRequestRow['mr']> = {}, rest: Partial<MergeRequestRow> = {}) =>
	({
		mr: {
			iid: 12,
			title: 'Add keys',
			url: 'https://git.test/mr/12',
			author: 'lu',
			source: 'feat/keys',
			target: 'main',
			draft: false,
			fork: false,
			body: '',
			state: 'open',
			...over
		},
		runs: 0,
		...rest
	}) as MergeRequestRow;

function setup(
	rows: MergeRequestRow[] = [row()],
	configurations: Configuration[] | null = [reviewer],
	defaults: ConfigurationDefault[] | null = []
) {
	vi.mocked(api.projects.mergeRequests).mockResolvedValue(rows);
	return render(MergeRequestsTab, { project, configurations, defaults });
}
const start = () => screen.findByRole('button', { name: /Start a run/ });

beforeEach(() => {
	vi.resetAllMocks();
	toasts.list = [];
});
afterEach(() => {
	vi.useRealTimers();
});

describe('MergeRequestsTab, listing', () => {
	it('holds Start a run where the role may not start one (run:operate)', async () => {
		vi.mocked(api.projects.mergeRequests).mockResolvedValue([row()]);
		render(MergeRequestsTab, { project: aViewerProject({ id: 'p1' }), ...mine });
		const btn = await start();
		expect(btn).toBeDisabled();
		expect(btn).toHaveAttribute('title', 'Your role in this workshop does not allow this');
	});

	it('shows a skeleton first', () => {
		vi.mocked(api.projects.mergeRequests).mockReturnValue(new Promise(() => {}));
		render(MergeRequestsTab, { project, ...mine });
		expect(screen.queryByText('No open merge requests')).not.toBeInTheDocument();
	});

	it('says when none are open', async () => {
		setup([]);
		expect(await screen.findByText('No open merge requests')).toBeInTheDocument();
	});

	it('offers a retry when listing fails', async () => {
		vi.mocked(api.projects.mergeRequests).mockRejectedValueOnce(new Error('down'));
		vi.mocked(api.projects.mergeRequests).mockResolvedValueOnce([row()]);
		render(MergeRequestsTab, { project, ...mine });

		expect(await screen.findByText('Could not list the merge requests')).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		expect(await screen.findByRole('link', { name: /Add keys/ })).toBeInTheDocument();
	});

	it('links the merge request’s page and the host, and shows its branches', async () => {
		setup();
		expect(await screen.findByRole('link', { name: '!12 Add keys' })).toHaveAttribute(
			'href',
			'/merge-requests/p1/12'
		);
		expect(screen.getByRole('link', { name: 'Open on the repository host' })).toHaveAttribute(
			'href',
			'https://git.test/mr/12'
		);
		expect(screen.getByText('feat/keys → main')).toBeInTheDocument();
		expect(screen.getByText('no run yet')).toBeInTheDocument();
	});

	it('marks a draft, a fork, and how often it was processed', async () => {
		setup([row({ draft: true, fork: true }, { runs: 1 })]);
		expect(await screen.findByText('draft')).toBeInTheDocument();
		expect(screen.getByText('from a fork')).toBeInTheDocument();
		expect(screen.getByText('processed by apothecary once')).toBeInTheDocument();
	});

	it('says what it is stacked on, linking it', async () => {
		setup([
			row(
				{},
				{ stackedOn: { iid: 9, url: 'https://git.test/mr/9', title: 'Base', branch: 'feat/base' } }
			)
		]);
		expect(await screen.findByRole('link', { name: 'stacked on !9' })).toHaveAttribute(
			'href',
			'https://git.test/mr/9'
		);
	});

	it('shows its last run, and all of them when there are several', async () => {
		setup([
			row(
				{},
				{
					run: { id: 'r1', state: 'running', flow: 'reviewer', createdAt: '2026-10-31T12:00:00Z' },
					runs: 3
				}
			)
		]);
		expect(await screen.findByRole('link', { name: 'all 3 runs' })).toHaveAttribute(
			'href',
			'/merge-requests/p1/12'
		);
		expect(screen.getByText(/reviewer/)).toBeInTheDocument();
	});

	it('marks an archived last run beside its outcome', async () => {
		setup([
			row(
				{},
				{
					run: {
						id: 'r1',
						state: 'completed',
						archived: true,
						flow: 'reviewer',
						createdAt: '2026-10-31T12:00:00Z'
					},
					runs: 1
				}
			)
		]);
		expect(await screen.findByText('Completed')).toBeInTheDocument();
		expect(screen.getByText('archived')).toBeInTheDocument();
	});

	it('reads again every thirty seconds, unless the tab is hidden', async () => {
		vi.useFakeTimers();
		vi.mocked(api.projects.mergeRequests).mockResolvedValue([]);
		render(MergeRequestsTab, { project, ...mine });
		await vi.advanceTimersByTimeAsync(0);
		expect(api.projects.mergeRequests).toHaveBeenCalledTimes(1);

		await vi.advanceTimersByTimeAsync(30_000);
		expect(api.projects.mergeRequests).toHaveBeenCalledTimes(2);

		vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);
		await vi.advanceTimersByTimeAsync(30_000);
		expect(api.projects.mergeRequests).toHaveBeenCalledTimes(2);
	});

	it('stops reading once it leaves the page', async () => {
		vi.useFakeTimers();
		vi.mocked(api.projects.mergeRequests).mockResolvedValue([]);
		const { unmount } = render(MergeRequestsTab, { project, ...mine });
		await vi.advanceTimersByTimeAsync(0);
		unmount();
		await vi.advanceTimersByTimeAsync(60_000);
		expect(api.projects.mergeRequests).toHaveBeenCalledTimes(1);
	});
});

describe('MergeRequestsTab, starting a run', () => {
	const pick = async (name: string | RegExp = /^reviewer/) => {
		await userEvent.click(await start());
		await userEvent.click(await screen.findByRole('button', { name }));
	};
	const offered = () =>
		[...document.querySelectorAll('.pickbox .menu-item')].map((b) => b.textContent?.trim());

	it('offers only the configurations that start on a merge request, each with its flow', async () => {
		setup([row()], [reviewer, builder]);
		await userEvent.click(await start());
		expect(await screen.findByText('Start on !12 with')).toBeInTheDocument();
		expect(screen.getByRole('button', { name: /^reviewer/ })).toHaveTextContent(
			'reviewer reviewer'
		);
		expect(screen.queryByRole('button', { name: /^builder/ })).not.toBeInTheDocument();
	});

	it('lists the default for merge requests first, then by name', async () => {
		setup(
			[row()],
			[reviewer, glance],
			[aDefault({ kind: 'merge_request', configurationId: reviewer.id })]
		);
		await userEvent.click(await start());
		await screen.findByText('Start on !12 with');
		expect(offered()).toEqual([
			expect.stringMatching(/^reviewer\s+reviewer\s+· default$/),
			expect.stringMatching(/^a glance\s+glancer$/)
		]);
	});

	it('lists them by name with no default', async () => {
		setup([row()], [reviewer, glance]);
		await userEvent.click(await start());
		await screen.findByText('Start on !12 with');
		expect(offered()[0]).toMatch(/^a glance/);
	});

	it('says so when no configuration can, and disables the button', async () => {
		setup([row()], [builder]);
		expect(await start()).toBeDisabled();
		expect(
			screen.getByText(/No configuration of this workshop starts on a merge request/)
		).toBeInTheDocument();
	});

	it('says nothing about configurations until they have loaded', async () => {
		setup([row()], null, null);
		expect(await start()).toBeDisabled();
		expect(screen.queryByText(/No configuration of this workshop/)).not.toBeInTheDocument();
	});

	it('warns where a stacked one will land', async () => {
		setup([
			row({}, { stackedOn: { iid: 9, url: 'https://x', title: 'Base', branch: 'feat/base' } })
		]);
		await userEvent.click(await start());
		expect(await screen.findByText(/feat\/base/)).toBeInTheDocument();
	});

	it('starts, offers the run, and reads the list again', async () => {
		vi.mocked(api.projects.startRunOnMR).mockResolvedValue({ runId: 'r9' } as never);
		setup();
		await pick();

		expect(api.projects.startRunOnMR).toHaveBeenCalledWith('p1', 12, { configuration: 'c-rev' });
		await waitFor(() => expect(api.projects.mergeRequests).toHaveBeenCalledTimes(2));
		const told = toasts.list.at(-1)!;
		expect(told.text).toBe('reviewer started on !12');

		told.action!.run();
		expect(goto).toHaveBeenCalledWith('/runs/r9');
	});

	it('holds every start while one is on its way', async () => {
		const run = deferred<never>();
		vi.mocked(api.projects.startRunOnMR).mockReturnValue(run.promise);
		setup([row(), row({ iid: 13 })]);
		await screen.findAllByRole('button', { name: /Start a run/ });
		await userEvent.click(screen.getAllByRole('button', { name: /Start a run/ })[0]);
		await userEvent.click(await screen.findByRole('button', { name: /^reviewer/ }));

		const buttons = screen.getAllByRole('button', { name: /Start a run/ });
		expect(buttons[0]).toBeDisabled();
		expect(buttons[0]).toHaveAttribute('aria-busy', 'true');
		expect(buttons[1]).toBeDisabled();
		expect(buttons[1]).toHaveAttribute('aria-busy', 'false');

		run.resolve({ runId: 'r9' } as never);
		await waitFor(() =>
			expect(screen.getAllByRole('button', { name: /Start a run/ })[1]).toBeEnabled()
		);
	});

	it('shows a refusal as a toast and frees the buttons', async () => {
		vi.mocked(api.projects.startRunOnMR).mockRejectedValue(new Error('no capacity'));
		setup();
		await pick();

		await waitFor(() => expect(toasts.list.at(-1)?.text).toBe('no capacity'));
		await waitFor(async () => expect(await start()).toBeEnabled());
	});

	// t() groups numbers, and an iid is an identifier.
	it('names a merge request as the repository does', async () => {
		setup([row({ iid: 1234 })]);
		await userEvent.click(await start());
		expect(await screen.findByText('Start on !1234 with')).toBeInTheDocument();
	});

	it('names it in the toast', async () => {
		vi.mocked(api.projects.startRunOnMR).mockResolvedValue({ runId: 'r9' } as never);
		setup([row({ iid: 1234 })]);
		await pick();

		await waitFor(() => expect(toasts.list.at(-1)?.text).toBe('reviewer started on !1234'));
	});

	it('names the one it is stacked on', async () => {
		const stackedOn = { iid: 1234, url: 'https://x', title: 'Base', branch: 'feat/base' };
		setup([row({ iid: 5678 }, { stackedOn })]);

		const pill = await screen.findByRole('link', { name: 'stacked on !1234' });
		expect(pill.getAttribute('title')).toContain('Stacked on !1234 (Base)');
		expect(pill.getAttribute('title')).toContain('Merge !1234 first.');

		await userEvent.click(await start());
		expect(await screen.findByText(/^!5678 is stacked on !1234:/)).toBeInTheDocument();
	});
});
