import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { tick } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import type { Configuration, ConfigurationDefault, MergeRequestRow, Project } from '$lib/domain';
import type { Unapplied, View, ViewFilters } from '$lib/domain/view';
import type * as confirm from '$lib/ui/confirm.svelte';
import { confirmDialog } from '$lib/ui/confirm.svelte';
import { toasts } from '$lib/ui/toast.svelte';
import { aWorkshop } from '$test/fixtures/app.svelte';
import { aConfiguration, aDefault, aViewerProject } from '$test/fixtures';
import { deferred } from '$test/helpers';
import MergeRequestsTab from './MergeRequestsTab.svelte';

// The page's URL as SvelteKit's page state holds it; goto moves it.
vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return { page: bindable({ params: {}, url: new URL('http://localhost/w/p1?tab=mrs') }) };
});
vi.mock('$lib/api', () => ({
	api: {
		views: { list: vi.fn(), create: vi.fn(), update: vi.fn(), reorder: vi.fn(), remove: vi.fn() },
		projects: { mergeRequestList: vi.fn(), mrLabels: vi.fn(), startRunOnMR: vi.fn() }
	}
}));
vi.mock('$lib/ui/confirm.svelte', async (actual) => ({
	...(await actual<typeof confirm>()),
	confirmDialog: vi.fn()
}));

const docs = { name: 'docs', url: 'https://x/docs', locator: 'o/docs', defaultBranch: 'main' };
const project = aWorkshop({ id: 'p1', name: 'shop', repos: [docs] });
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
const aView = (id: string, filters: ViewFilters): View => ({
	id,
	kind: 'merge_requests',
	name: id,
	position: 0,
	filters
});
const list = () => vi.mocked(api.projects.mergeRequestList);
/** The primary answers these rows, the docs repository `others`. */
function answer(
	rows: MergeRequestRow[],
	others: MergeRequestRow[] = [],
	warnings: Unapplied[] = []
) {
	list().mockImplementation((_id, repo) =>
		Promise.resolve({ mrs: repo ? others : rows, warnings })
	);
}

function at(url: string) {
	page.url = new URL(url, 'http://localhost') as typeof page.url;
}
function setup(
	rows: MergeRequestRow[] = [row()],
	configurations: Configuration[] | null = [reviewer],
	defaults: ConfigurationDefault[] | null = [],
	p: Project = project
) {
	answer(rows);
	return render(MergeRequestsTab, { project: p, configurations, defaults });
}
const visit = (query: string) => {
	at(`/w/p1?tab=mrs${query}`);
	return render(MergeRequestsTab, { project, ...mine });
};
const start = () => screen.findByRole('button', { name: /Start a run/ });
const sheet = () => screen.getByRole('dialog');

beforeEach(() => {
	vi.resetAllMocks();
	toasts.list = [];
	fleet.projects = [project, aWorkshop({ id: 'p2', name: 'other' })];
	fleet.updatedAt = 1;
	at('/w/p1?tab=mrs');
	vi.mocked(goto).mockImplementation(async (url) => at(String(url)));
	vi.mocked(api.views.list).mockResolvedValue([]);
	vi.mocked(api.projects.mrLabels).mockResolvedValue([]);
	answer([row()]);
});
afterEach(() => {
	fleet.reset();
	vi.useRealTimers();
});

describe('MergeRequestsTab, listing', () => {
	it('reads every repository of the workshop on All, the open ones', async () => {
		answer([row()], [row({ iid: 3, title: 'Fix docs', source: 'fix/docs' })]);
		render(MergeRequestsTab, { project, ...mine });
		expect(await screen.findByRole('link', { name: '!12 Add keys' })).toHaveAttribute(
			'href',
			'/merge-requests/p1/12'
		);
		expect(screen.getByRole('link', { name: '!3 Fix docs' })).toHaveAttribute(
			'href',
			'/merge-requests/p1/3?repo=docs'
		);
		expect(list().mock.calls).toEqual([
			['p1', undefined, {}],
			['p1', 'docs', {}]
		]);
		expect(screen.getByText('2 open merge requests')).toBeInTheDocument();
		expect(screen.getAllByRole('button', { name: /Start a run/ })).toHaveLength(2);
	});

	it('links each view’s tab on this workshop’s page, the tab kept', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', {})]);
		render(MergeRequestsTab, { project, ...mine });
		const nav = screen.getByRole('navigation', { name: 'Views' });
		expect(within(nav).getByRole('link', { name: 'All' })).toHaveAttribute('href', '/w/p1?tab=mrs');
		expect(await within(nav).findByRole('link', { name: 'v' })).toHaveAttribute(
			'href',
			'/w/p1?tab=mrs&view=v'
		);
	});

	it('sends the view’s filters to each repository, and counts what is not only open', async () => {
		vi.mocked(api.views.list).mockResolvedValue([
			aView('v', { text: 'login', mrs: { state: 'merged', author: { me: true } } })
		]);
		visit('&view=v');
		await waitFor(() =>
			expect(list()).toHaveBeenCalledWith('p1', 'docs', {
				state: 'merged',
				author: '@me',
				q: 'login'
			})
		);
		expect(list()).toHaveBeenCalledWith('p1', undefined, {
			state: 'merged',
			author: '@me',
			q: 'login'
		});
		expect(await screen.findByText('1 merge request')).toBeInTheDocument();
	});

	it('keeps to the repository a view names', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { repo: 'docs' })]);
		visit('&view=v');
		await waitFor(() => expect(list()).toHaveBeenCalled());
		expect(list().mock.calls).toEqual([['p1', 'docs', {}]]);
	});

	it('reads every repository when the workshop has none by the view’s name, and says so', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { repo: 'site' })]);
		visit('&view=v');
		expect(
			await screen.findByText(
				'The view’s repository site is no longer in shop: this is every repository there.'
			)
		).toBeInTheDocument();
		expect(list().mock.calls).toEqual([
			['p1', undefined, {}],
			['p1', 'docs', {}]
		]);
	});

	it('sends the search once typing pauses', async () => {
		render(MergeRequestsTab, { project, ...mine });
		await waitFor(() => expect(list()).toHaveBeenCalledTimes(2));
		await userEvent.type(screen.getByRole('searchbox'), 'keys');
		await waitFor(() => expect(list()).toHaveBeenCalledWith('p1', undefined, { q: 'keys' }));
		expect(list()).toHaveBeenCalledWith('p1', 'docs', { q: 'keys' });
	});

	it('reads a view naming another workshop on this one, and says so', async () => {
		vi.mocked(api.views.list).mockResolvedValue([
			aView('v', { workshop: 'p2', mrs: { state: 'any' } })
		]);
		visit('&view=v');
		expect(
			await screen.findByText('This view is for other; it is shown here on shop.')
		).toBeInTheDocument();
		await waitFor(() => expect(list()).toHaveBeenCalledTimes(2));
		expect(list().mock.calls.map((c) => c[0])).toEqual(['p1', 'p1']);
	});

	it('reads a view whose workshop is gone on this one, and says so', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { workshop: 'gone' })]);
		visit('&view=v');
		expect(
			await screen.findByText('The view’s workshop no longer exists: this is shop.')
		).toBeInTheDocument();
		await waitFor(() => expect(list()).toHaveBeenCalledWith('p1', undefined, {}));
	});

	it('starts a new view on this workshop, and goes to it', async () => {
		vi.mocked(api.views.create).mockResolvedValue(aView('new', { workshop: 'p1' }));
		render(MergeRequestsTab, { project, ...mine });
		await userEvent.click(screen.getByRole('button', { name: 'New view' }));
		expect(sheet()).toHaveAccessibleName('New view');
		await userEvent.type(within(sheet()).getByRole('textbox', { name: 'Name' }), 'Here');
		await userEvent.click(within(sheet()).getByRole('button', { name: 'Save' }));
		expect(api.views.create).toHaveBeenCalledWith({
			kind: 'merge_requests',
			name: 'Here',
			filters: { workshop: 'p1' }
		});
		await waitFor(() => expect(page.url.search).toBe('?tab=mrs&view=new'));
	});

	it('saves All’s search as a view of this workshop, offered only with a search', async () => {
		vi.mocked(api.views.create).mockResolvedValue(aView('new', { workshop: 'p1', text: 'keys' }));
		render(MergeRequestsTab, { project, ...mine });
		expect(screen.queryByRole('button', { name: 'Save as view' })).not.toBeInTheDocument();
		await userEvent.type(screen.getByRole('searchbox'), ' keys ');
		await userEvent.click(screen.getByRole('button', { name: 'Save as view' }));
		expect(sheet()).toHaveAccessibleName('Save these filters as a view');
		await userEvent.type(within(sheet()).getByRole('textbox', { name: 'Name' }), 'Keys');
		await userEvent.click(within(sheet()).getByRole('button', { name: 'Save as view' }));
		expect(api.views.create).toHaveBeenCalledWith({
			kind: 'merge_requests',
			name: 'Keys',
			filters: { workshop: 'p1', text: 'keys' }
		});
	});

	it('clears the search and the view from the “no match” state', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { mrs: { draft: 'yes' } })]);
		answer([]);
		visit('&view=v');
		await userEvent.click(await screen.findByRole('button', { name: 'Clear filters' }));
		await waitFor(() => expect(page.url.search).toBe('?tab=mrs'));
	});

	it('lists All for a linked view that is not there, and says so', async () => {
		visit('&view=gone');
		expect(await screen.findByText('That view no longer exists: this is All.')).toBeInTheDocument();
		await waitFor(() => expect(list()).toHaveBeenCalledWith('p1', undefined, {}));
	});

	it('reads a linked view’s merge requests only once the views are, already filtered', async () => {
		const views = deferred<View[]>();
		vi.mocked(api.views.list).mockReturnValue(views.promise);
		visit('&view=mine');
		await tick();
		expect(list()).not.toHaveBeenCalled();
		views.resolve([aView('mine', { mrs: { state: 'closed' } })]);
		await waitFor(() => expect(list()).toHaveBeenCalledTimes(2));
		expect(list().mock.calls.map((c) => c[2])).toEqual([{ state: 'closed' }, { state: 'closed' }]);
	});

	it('lists nothing in a linked view’s place while the views cannot be read, until a retry', async () => {
		vi.mocked(api.views.list).mockRejectedValue(new Error('down'));
		visit('&view=mine');
		expect(await screen.findByText('Couldn’t read the view this link opens')).toBeInTheDocument();
		expect(list()).not.toHaveBeenCalled();
		vi.mocked(api.views.list).mockResolvedValue([aView('mine', { text: 'x' })]);
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		await waitFor(() => expect(list()).toHaveBeenCalledWith('p1', undefined, { q: 'x' }));
	});

	it('lists All under a warning when the views cannot be read', async () => {
		vi.mocked(api.views.list).mockRejectedValue(new Error('down'));
		render(MergeRequestsTab, { project, ...mine });
		expect(await screen.findByText('Couldn’t read your views: down')).toBeInTheDocument();
		await waitFor(() => expect(list()).toHaveBeenCalledWith('p1', undefined, {}));
	});

	it('names the filters a repository could not apply', async () => {
		answer([row()], [], [{ filter: 'approved', reason: 'the host has no approvals' }]);
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { mrs: { approved: 'yes' } })]);
		visit('&view=v');
		expect(await screen.findAllByText(/the host has no approvals/)).toHaveLength(1);
	});

	it('goes back to All when the view listed on is deleted', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { text: 'x' })]);
		vi.mocked(api.views.remove).mockResolvedValue(undefined);
		vi.mocked(confirmDialog).mockResolvedValue(true);
		visit('&view=v');
		await userEvent.click(await screen.findByRole('button', { name: 'Manage views' }));
		await userEvent.click(screen.getByRole('button', { name: 'Delete v' }));
		await waitFor(() => expect(page.url.search).toBe('?tab=mrs'));
	});

	it('holds Start a run where the role may not start one (run:operate)', async () => {
		setup([row()], [reviewer], [], aViewerProject({ id: 'p1' }));
		const btn = await start();
		expect(btn).toBeDisabled();
		expect(btn).toHaveAttribute('title', 'Your role in this workshop does not allow this');
	});

	it('says when none are open', async () => {
		setup([]);
		expect(await screen.findByText('No open merge requests')).toBeInTheDocument();
	});

	it('names a repository that will not answer, with a retry', async () => {
		list().mockRejectedValueOnce(new Error('down'));
		render(MergeRequestsTab, { project, ...mine });
		expect(
			await screen.findByText('Could not list the merge requests of shop')
		).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		expect(await screen.findByRole('link', { name: /Add keys/ })).toBeInTheDocument();
	});

	it('marks a draft, a fork, how often it was processed, and its stack', async () => {
		setup([
			row(
				{ draft: true, fork: true },
				{
					runs: 1,
					stackedOn: { iid: 9, url: 'https://git.test/mr/9', title: 'Base', branch: 'feat/base' }
				}
			)
		]);
		expect(await screen.findByText('draft')).toBeInTheDocument();
		expect(screen.getByText('from a fork')).toBeInTheDocument();
		expect(screen.getByText('processed by apothecary once')).toBeInTheDocument();
		expect(screen.getByRole('link', { name: 'stacked on !9' })).toHaveAttribute(
			'href',
			'https://git.test/mr/9'
		);
	});

	it('reads again every thirty seconds, unless the tab is hidden', async () => {
		vi.useFakeTimers();
		render(MergeRequestsTab, { project, ...mine });
		await vi.advanceTimersByTimeAsync(0);
		expect(list()).toHaveBeenCalledTimes(2);
		await vi.advanceTimersByTimeAsync(30_000);
		expect(list()).toHaveBeenCalledTimes(4);
		vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);
		await vi.advanceTimersByTimeAsync(30_000);
		expect(list()).toHaveBeenCalledTimes(4);
	});

	it('stops reading once it leaves the page', async () => {
		vi.useFakeTimers();
		const { unmount } = render(MergeRequestsTab, { project, ...mine });
		await vi.advanceTimersByTimeAsync(0);
		unmount();
		await vi.advanceTimersByTimeAsync(60_000);
		expect(list()).toHaveBeenCalledTimes(2);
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

	it('starts on a view’s list, offers the run, and reads the list again', async () => {
		vi.mocked(api.projects.startRunOnMR).mockResolvedValue({ runId: 'r9' } as never);
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { mrs: { author: { me: true } } })]);
		visit('&view=v');
		await waitFor(() => expect(list()).toHaveBeenCalledTimes(2));
		await pick();

		expect(api.projects.startRunOnMR).toHaveBeenCalledWith('p1', 12, { configuration: 'c-rev' });
		await waitFor(() => expect(list()).toHaveBeenCalledTimes(4));
		expect(list()).toHaveBeenLastCalledWith('p1', 'docs', { author: '@me' });
		const told = toasts.list.at(-1)!;
		expect(told.text).toBe('reviewer started on !12');

		told.action!.run();
		expect(goto).toHaveBeenCalledWith('/runs/r9');
	});

	it('starts on a merge request of another repository there', async () => {
		vi.mocked(api.projects.startRunOnMR).mockResolvedValue({ runId: 'r9' } as never);
		answer([], [row({ iid: 3, title: 'Fix docs' })]);
		render(MergeRequestsTab, { project, ...mine });
		await pick();
		expect(api.projects.startRunOnMR).toHaveBeenCalledWith('p1', 3, {
			configuration: 'c-rev',
			repo: 'docs'
		});
	});

	it('holds every start while one is on its way, the busy one by its repository', async () => {
		const run = deferred<never>();
		vi.mocked(api.projects.startRunOnMR).mockReturnValue(run.promise);
		// The same iid in two repositories: only the one started on is busy.
		answer([row()], [row({ title: 'Docs keys' })]);
		render(MergeRequestsTab, { project, ...mine });
		await screen.findByText('Docs keys');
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
