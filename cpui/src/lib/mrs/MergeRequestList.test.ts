import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { createRawSnippet, tick } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import type { MergeRequestRow } from '$lib/domain';
import type { Unapplied, ViewFilters } from '$lib/domain/view';
import { aWorkshop, bindable } from '$test/fixtures/app.svelte';
import { anOpenMr } from '$test/fixtures/run-components';
import { deferred } from '$test/helpers';
import MergeRequestList from './MergeRequestList.svelte';

vi.mock('$lib/api', () => ({ api: { projects: { mergeRequestList: vi.fn() } } }));

const row = (over: Partial<MergeRequestRow['mr']> = {}, rest: Partial<MergeRequestRow> = {}) => ({
	mr: anOpenMr(over),
	runs: 0,
	...rest
});
const answer = (mrs: MergeRequestRow[], warnings: Unapplied[] = []) =>
	Promise.resolve({ mrs, warnings });
const list = () => vi.mocked(api.projects.mergeRequestList);
const site = { name: 'site', url: 'https://x/site', locator: 'o/site', defaultBranch: 'main' };

beforeEach(() => {
	vi.resetAllMocks();
	fleet.projects = [aWorkshop({ id: 'p1', name: 'shop' }), aWorkshop({ id: 'p2', name: 'docs' })];
	fleet.updatedAt = 1;
	list().mockImplementation((id) =>
		id === 'p1'
			? answer([row({ iid: 1, title: 'Add keys', author: 'ada' })])
			: answer([row({ iid: 2, title: 'Fix typo', author: 'bob', source: 'fix/typo' })])
	);
});
afterEach(() => {
	fleet.projects = [];
	fleet.updatedAt = null;
	vi.useRealTimers();
});

describe('MergeRequestList', () => {
	it('waits for the workshops before reading', () => {
		fleet.updatedAt = null;
		render(MergeRequestList, {});
		expect(list()).not.toHaveBeenCalled();
	});

	it('lists every workshop’s open ones on All, each opening its own page', async () => {
		render(MergeRequestList, {});
		expect(await screen.findByRole('link', { name: '!1 Add keys' })).toHaveAttribute(
			'href',
			'/merge-requests/p1/1'
		);
		expect(screen.getByRole('link', { name: '!2 Fix typo' })).toHaveAttribute(
			'href',
			'/merge-requests/p2/2'
		);
		expect(screen.getByRole('link', { name: 'docs' })).toHaveAttribute('href', '/w/p2?tab=mrs');
		expect(screen.getAllByText('no run yet')).toHaveLength(2);
		expect(list()).toHaveBeenCalledWith('p1', undefined, {});
		expect(list()).toHaveBeenCalledWith('p2', undefined, {});
	});

	it('keeps to one workshop, without its column, and counts what it shows', async () => {
		const props = bindable({ projectId: 'p1', count: 0 });
		render(MergeRequestList, props);
		expect(await screen.findByText('Add keys')).toBeInTheDocument();
		expect(props.count).toBe(1);
		expect(screen.queryByText('Fix typo')).not.toBeInTheDocument();
		expect(screen.queryByText('Workshop')).not.toBeInTheDocument();
		expect(list()).toHaveBeenCalledTimes(1);
	});

	it('reads every published repository of a workshop, and links into the one a row is from', async () => {
		fleet.projects = [
			aWorkshop({
				id: 'p1',
				name: 'shop',
				repos: [
					{ name: 'site', url: 'https://x/site', locator: 'o/site', defaultBranch: 'main' },
					{ name: 'notes', url: 'https://x/notes', defaultBranch: 'main' }
				]
			})
		];
		list().mockImplementation((_id, repo) =>
			repo === 'site'
				? answer([row({ iid: 5, title: 'Restyle', source: 'feat/style' })])
				: answer([row({ iid: 1, title: 'Add keys' })])
		);
		render(MergeRequestList, {});
		expect(await screen.findByRole('link', { name: '!5 Restyle' })).toHaveAttribute(
			'href',
			'/merge-requests/p1/5?repo=site'
		);
		expect(screen.getByText('site: feat/style')).toBeInTheDocument();
		expect(screen.getByText('Add keys')).toBeInTheDocument();
		expect(list().mock.calls.map((c) => c[1])).toEqual([undefined, 'site']);
	});

	it('ends each row with the host’s action, given the row and its repository', async () => {
		fleet.projects = [aWorkshop({ id: 'p1', name: 'shop', repos: [site] })];
		list().mockImplementation((_id, repo) =>
			answer([row({ iid: repo ? 5 : 1, title: repo ? 'Restyle' : 'Add keys' })])
		);
		const action = createRawSnippet<[{ projectId: string; repo: string; row: MergeRequestRow }]>(
			(a) => ({
				render: () => `<button>Act ${a().projectId}/${a().repo || '-'}/${a().row.mr.iid}</button>`
			})
		);
		const { container } = render(MergeRequestList, { projectId: 'p1', action });
		expect(await screen.findByRole('button', { name: 'Act p1/-/1' })).toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Act p1/site/5' })).toBeInTheDocument();
		const head = container.querySelector('.r.head');
		expect(head).toHaveClass('act');
		expect(head?.children).toHaveLength(4);
	});

	it('has no action column when the host brings none', async () => {
		const { container } = render(MergeRequestList, { projectId: 'p1' });
		expect(await screen.findByText('Add keys')).toBeInTheDocument();
		const head = container.querySelector('.r.head');
		expect(head).not.toHaveClass('act');
		expect(head?.children).toHaveLength(3);
		expect(container.querySelector('.acts')).not.toBeInTheDocument();
	});

	it('reads every source again when the host asks', async () => {
		const { component } = render(MergeRequestList, {});
		await waitFor(() => expect(list()).toHaveBeenCalledTimes(2));
		list().mockImplementation(() => answer([row({ iid: 7, title: 'Fresh' })]));
		await component.reload();
		expect(list()).toHaveBeenCalledTimes(4);
		expect(await screen.findAllByText('Fresh')).toHaveLength(2);
	});

	it("keeps to the view's repository, the primary as no repo at all", async () => {
		fleet.projects = [aWorkshop({ id: 'p1', name: 'shop', repos: [site] })];
		const { rerender } = render(MergeRequestList, {
			projectId: 'p1',
			viewFilters: { repo: 'site' }
		});
		await waitFor(() => expect(list()).toHaveBeenCalledWith('p1', 'site', {}));
		expect(screen.queryByText(/is no longer in/)).not.toBeInTheDocument();
		list().mockClear();
		await rerender({ viewFilters: { repo: 'repo' } });
		await waitFor(() => expect(list()).toHaveBeenCalledWith('p1', undefined, {}));
		expect(list()).toHaveBeenCalledTimes(1);
	});

	it('reads every repository of a workshop that no longer has the view’s, and says so', async () => {
		// p1 renamed site to web; p2 never had it.
		fleet.projects = [
			aWorkshop({ id: 'p1', name: 'shop', repos: [{ ...site, name: 'web' }] }),
			aWorkshop({ id: 'p2', name: 'docs' })
		];
		const viewFilters = { repo: 'site', mrs: { state: 'merged' as const } };
		render(MergeRequestList, { viewFilters });
		expect(
			await screen.findByText(
				'The view’s repository site is no longer in shop, docs: this is every repository there.'
			)
		).toBeInTheDocument();
		await waitFor(() => expect(list()).toHaveBeenCalledTimes(3));
		expect(list().mock.calls).toEqual([
			['p1', undefined, { state: 'merged' }],
			['p1', 'web', { state: 'merged' }],
			['p2', undefined, { state: 'merged' }]
		]);
		expect(viewFilters.repo).toBe('site');
	});

	it('names only the workshops missing the view’s repository', async () => {
		fleet.projects = [
			aWorkshop({ id: 'p1', name: 'shop', repos: [site] }),
			aWorkshop({ id: 'p2', name: 'docs' })
		];
		render(MergeRequestList, { viewFilters: { repo: 'site' } });
		expect(
			await screen.findByText(
				'The view’s repository site is no longer in docs: this is every repository there.'
			)
		).toBeInTheDocument();
		await waitFor(() => expect(list()).toHaveBeenCalledTimes(2));
		expect(list().mock.calls.map((c) => c.slice(0, 2))).toEqual([
			['p1', 'site'],
			['p2', undefined]
		]);
	});

	it("sends the view's query to the repository host", async () => {
		render(MergeRequestList, {
			projectId: 'p1',
			viewFilters: {
				text: 'login',
				mrs: {
					state: 'merged',
					author: { me: true },
					reviewer: { name: 'bob' },
					draft: 'no',
					approved: 'yes',
					target: 'main',
					labels: ['bug']
				}
			}
		});
		await waitFor(() =>
			expect(list()).toHaveBeenCalledWith('p1', undefined, {
				state: 'merged',
				author: '@me',
				reviewer: 'bob',
				draft: 'no',
				approved: 'yes',
				target: 'main',
				label: ['bug'],
				q: 'login'
			})
		);
	});

	it("sends the search once typing pauses, in place of the view's text", async () => {
		vi.useFakeTimers();
		const props = bindable({ projectId: 'p1', viewFilters: { text: 'saved' }, query: '' });
		render(MergeRequestList, props);
		await vi.advanceTimersByTimeAsync(0);
		expect(list()).toHaveBeenLastCalledWith('p1', undefined, { q: 'saved' });
		props.query = 'fi';
		await vi.advanceTimersByTimeAsync(100);
		props.query = 'fix ';
		await vi.advanceTimersByTimeAsync(299);
		expect(list()).toHaveBeenCalledTimes(1);
		await vi.advanceTimersByTimeAsync(1);
		expect(list()).toHaveBeenCalledTimes(2);
		expect(list()).toHaveBeenLastCalledWith('p1', undefined, { q: 'fix' });
	});

	it('names the filters a repository could not apply, once across workshops', async () => {
		const w = { filter: 'approved', reason: 'the host has no approvals' };
		list().mockImplementation(() => answer([row()], [w]));
		render(MergeRequestList, { viewFilters: { mrs: { approved: 'yes' } } });
		expect(await screen.findAllByText(/the host has no approvals/)).toHaveLength(1);
	});

	it('drops an answer a later read overtook', async () => {
		const slow = deferred<{ mrs: MergeRequestRow[]; warnings: Unapplied[] }>();
		list()
			.mockReturnValueOnce(slow.promise)
			.mockImplementation(() => answer([row({ iid: 9, title: 'Merged one' })]));
		const { rerender } = render(MergeRequestList, { projectId: 'p1' });
		await rerender({ viewFilters: { mrs: { state: 'merged' } } });
		expect(await screen.findByText('Merged one')).toBeInTheDocument();
		slow.resolve({ mrs: [row({ iid: 3, title: 'Stale' })], warnings: [] });
		await Promise.resolve();
		expect(screen.queryByText('Stale')).not.toBeInTheDocument();
	});

	it.each([
		['a view', { viewFilters: { mrs: { state: 'merged' } } }, 2],
		['a workshop', { projectId: 'p2' }, 1]
	] as const)(
		'shows nothing of the last query while %s’s reads, nor its warnings and failures',
		async (_, next, rows) => {
			const w = { filter: 'draft', reason: 'the host has no drafts' };
			list().mockImplementation((id) =>
				id === 'p1'
					? answer([row({ iid: 1, title: 'Old open' })], [w])
					: Promise.reject(new Error('no token'))
			);
			const props = bindable<{ count: number; projectId?: string; viewFilters?: ViewFilters }>({
				count: 0
			});
			render(MergeRequestList, props);
			expect(await screen.findByText('Old open')).toBeInTheDocument();
			expect(screen.getByText(/the host has no drafts/)).toBeInTheDocument();
			expect(screen.getByText('no token')).toBeInTheDocument();
			expect(props.count).toBe(1);

			const pending = deferred<{ mrs: MergeRequestRow[]; warnings: Unapplied[] }>();
			list().mockImplementation(() => pending.promise);
			Object.assign(props, next);
			await tick();
			expect(screen.queryByText('Old open')).not.toBeInTheDocument();
			expect(screen.queryByText(/the host has no drafts/)).not.toBeInTheDocument();
			expect(screen.queryByText('no token')).not.toBeInTheDocument();
			expect(props.count).toBe(0);

			pending.resolve({ mrs: [row({ iid: 9, title: 'New one' })], warnings: [] });
			expect(await screen.findAllByRole('link', { name: '!9 New one' })).toHaveLength(rows);
		}
	);

	it('keeps the list in view while the same query is read again', async () => {
		vi.useFakeTimers();
		render(MergeRequestList, { projectId: 'p1' });
		await vi.advanceTimersByTimeAsync(0);
		expect(screen.getByText('Add keys')).toBeInTheDocument();
		list().mockImplementation(() => new Promise(() => {}));
		await vi.advanceTimersByTimeAsync(30_000);
		expect(list()).toHaveBeenCalledTimes(2);
		expect(screen.getByText('Add keys')).toBeInTheDocument();
	});

	it('says when nothing matches, and clears on request', async () => {
		list().mockImplementation(() => answer([]));
		const onclear = vi.fn();
		render(MergeRequestList, { viewFilters: { mrs: { draft: 'yes' } }, onclear });
		await userEvent.click(await screen.findByRole('button', { name: 'Clear filters' }));
		expect(onclear).toHaveBeenCalled();
	});

	it('says when none are open', async () => {
		list().mockImplementation(() => answer([]));
		render(MergeRequestList, {});
		expect(await screen.findByText('No open merge requests')).toBeInTheDocument();
	});

	it('shows the last run and how often it was processed', async () => {
		list().mockImplementation(() =>
			answer([
				row(
					{ iid: 3, title: 'Reviewed' },
					{
						runs: 2,
						run: {
							id: 'r1',
							state: 'completed',
							flow: 'reviewer',
							createdAt: '2026-11-01T00:00:00Z'
						}
					}
				)
			])
		);
		render(MergeRequestList, { projectId: 'p1' });
		expect(await screen.findByText('processed by apothecary 2 times')).toBeInTheDocument();
		expect(screen.getByText(/reviewer ·/)).toBeInTheDocument();
		expect(screen.getByText('Completed')).toBeInTheDocument();
		expect(screen.queryByText('archived')).not.toBeInTheDocument();
	});

	it('marks an archived last run beside its outcome', async () => {
		list().mockImplementation(() =>
			answer([
				row(
					{ iid: 3, title: 'Reviewed' },
					{
						runs: 1,
						run: {
							id: 'r1',
							state: 'abandoned',
							archived: true,
							flow: 'reviewer',
							createdAt: '2026-11-01T00:00:00Z'
						}
					}
				)
			])
		);
		render(MergeRequestList, { projectId: 'p1' });
		expect(await screen.findByText('Abandoned')).toBeInTheDocument();
		expect(screen.getByText('archived')).toBeInTheDocument();
	});

	it('names a workshop whose repository will not answer, and still shows the rest', async () => {
		list().mockImplementation((id) =>
			id === 'p2' ? Promise.reject(new Error('no token')) : answer([row({ title: 'Ok' })])
		);
		render(MergeRequestList, {});
		expect(
			await screen.findByText('Could not list the merge requests of docs')
		).toBeInTheDocument();
		expect(screen.getByText('no token')).toBeInTheDocument();
		expect(screen.getByText('Ok')).toBeInTheDocument();

		list().mockImplementation(() => answer([]));
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		await waitFor(() =>
			expect(screen.queryByText('Could not list the merge requests of docs')).toBeNull()
		);
	});

	it('names the repository too when it is not the primary', async () => {
		fleet.projects = [aWorkshop({ id: 'p1', name: 'shop', repos: [site] })];
		list().mockImplementation(() => Promise.reject(new Error('gone')));
		render(MergeRequestList, { projectId: 'p1', viewFilters: { repo: 'site' } });
		expect(
			await screen.findByText('Could not list the merge requests of shop (site)')
		).toBeInTheDocument();
		expect(screen.queryByText('No open merge requests')).not.toBeInTheDocument();
	});

	it('reads again every thirty seconds, unless the tab is hidden', async () => {
		vi.useFakeTimers();
		render(MergeRequestList, {});
		await vi.advanceTimersByTimeAsync(0);
		expect(list()).toHaveBeenCalledTimes(2);
		await vi.advanceTimersByTimeAsync(30_000);
		expect(list()).toHaveBeenCalledTimes(4);
		vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);
		await vi.advanceTimersByTimeAsync(30_000);
		expect(list()).toHaveBeenCalledTimes(4);
	});
});
