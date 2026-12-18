import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { tick } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import type { View } from '$lib/domain/view';
import { aWorkshop, choose } from '$test/fixtures/app.svelte';
import { deferred } from '$test/helpers';
import Page from './+page.svelte';

// The route's URL as SvelteKit's page state holds it; goto moves it, as a
// navigation would. vi.mock is hoisted above the imports, so its factory
// loads the rune fixture itself.
vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return { page: bindable({ params: {}, url: new URL('http://localhost/merge-requests') }) };
});
vi.mock('$lib/api', () => ({
	api: {
		views: { list: vi.fn(), create: vi.fn(), update: vi.fn(), reorder: vi.fn(), remove: vi.fn() },
		projects: { mergeRequestList: vi.fn(), mrLabels: vi.fn() }
	}
}));
vi.mock('$lib/ui/toast.svelte', () => ({ toast: vi.fn() }));

const scoped: View = {
	id: 'scoped',
	kind: 'merge_requests',
	name: 'Shop drafts',
	position: 0,
	filters: { workshop: 'p1', mrs: { draft: 'no' } }
};
const list = () => vi.mocked(api.projects.mergeRequestList);
const drafts = { draft: 'no' };
/** The workshops read with these params. */
const readWith = (params: object) =>
	[
		...new Set(
			list()
				.mock.calls.filter(([, , p]) => JSON.stringify(p) === JSON.stringify(params))
				.map(([id]) => id)
		)
	].sort();

/** Moves the page to this URL, as a navigation (goto) does. */
function at(url: string) {
	page.url = new URL(url, 'http://localhost') as typeof page.url;
}

function visit(query: string) {
	at(`/merge-requests${query}`);
	return render(Page);
}

beforeEach(() => {
	vi.resetAllMocks();
	fleet.projects = [aWorkshop({ id: 'p1', name: 'shop' }), aWorkshop({ id: 'p2', name: 'docs' })];
	fleet.updatedAt = 1;
	vi.mocked(goto).mockImplementation(async (url) => at(String(url)));
	vi.mocked(api.views.list).mockResolvedValue([scoped]);
	list().mockResolvedValue({ mrs: [], warnings: [] });
	vi.mocked(api.projects.mrLabels).mockResolvedValue([]);
});
afterEach(() => {
	fleet.projects = [];
	fleet.updatedAt = null;
});

describe('the merge requests page', () => {
	it('picks All over a view’s workshop, keeping the view’s other filters, also on a reload', async () => {
		const { unmount } = visit('?view=scoped');
		await waitFor(() => expect(list()).toHaveBeenLastCalledWith('p1', undefined, drafts));

		list().mockClear();
		await choose('Filter by workshop', 'All workshops');
		expect(page.url.pathname + page.url.search).toBe('/merge-requests?project=*&view=scoped');
		await waitFor(() => expect(readWith(drafts)).toEqual(['p1', 'p2']));

		unmount();
		list().mockClear();
		render(Page);
		await waitFor(() => expect(readWith(drafts)).toEqual(['p1', 'p2']));
		expect(screen.getByRole('combobox', { name: 'Filter by workshop' })).toHaveTextContent(
			'All workshops'
		);
		expect(screen.getByRole('link', { name: 'Shop drafts' })).toHaveAttribute(
			'aria-current',
			'page'
		);
	});

	it('goes back to the view’s workshop from another one, and to All with no view', async () => {
		visit('?view=scoped');
		await choose('Filter by workshop', 'docs');
		expect(page.url.search).toBe('?project=p2&view=scoped');
		await waitFor(() => expect(list()).toHaveBeenLastCalledWith('p2', undefined, drafts));

		at('/merge-requests?project=p2');
		await choose('Filter by workshop', 'All workshops');
		expect(page.url.search).toBe('');
	});

	it('takes no view’s own workshop to All, where it would be a filter to save', async () => {
		visit('?view=scoped');
		await waitFor(() => expect(list()).toHaveBeenLastCalledWith('p1', undefined, drafts));
		const all = screen.getByRole('link', { name: 'All' });
		expect(all).toHaveAttribute('href', '/merge-requests');
		at(all.getAttribute('href')!);
		await waitFor(() => expect(readWith({})).toEqual(['p1', 'p2']));
		expect(screen.queryByRole('button', { name: 'Save as view' })).not.toBeInTheDocument();
	});

	it('saves All’s search and workshop as a view, which reads the same after a reload', async () => {
		const saved: View = {
			id: 'new',
			kind: 'merge_requests',
			name: 'Shop fixes',
			position: 1,
			filters: { workshop: 'p1', text: 'fix' }
		};
		vi.mocked(api.views.create).mockResolvedValue(saved);
		const { unmount } = visit('');
		// Nothing filtered yet: only a blank new view is offered.
		expect(screen.queryByRole('button', { name: 'Save as view' })).not.toBeInTheDocument();

		await choose('Filter by workshop', 'shop');
		await userEvent.type(screen.getByRole('searchbox'), 'fix');
		await userEvent.click(screen.getByRole('button', { name: 'Save as view' }));
		expect(screen.getByRole('dialog')).toHaveAccessibleName('Save these filters as a view');
		await userEvent.type(screen.getByRole('textbox', { name: 'Name' }), 'Shop fixes');
		await userEvent.click(
			within(screen.getByRole('dialog')).getByRole('button', { name: 'Save as view' })
		);

		expect(api.views.create).toHaveBeenCalledWith({
			kind: 'merge_requests',
			name: 'Shop fixes',
			filters: { workshop: 'p1', text: 'fix' }
		});
		await waitFor(() => expect(page.url.search).toBe('?view=new'));

		unmount();
		list().mockClear();
		vi.mocked(api.views.list).mockResolvedValue([scoped, saved]);
		render(Page);
		await waitFor(() => expect(readWith({ q: 'fix' })).toEqual(['p1']));
	});

	it('reads a linked view’s merge requests only once the views are, its first read already filtered', async () => {
		const views = deferred<View[]>();
		vi.mocked(api.views.list).mockReturnValue(views.promise);
		visit('?view=scoped');
		await tick();
		expect(list()).not.toHaveBeenCalled();
		views.resolve([scoped]);
		await waitFor(() => expect(list()).toHaveBeenCalled());
		expect(list().mock.calls).toEqual([['p1', undefined, drafts]]);
	});

	it('keeps a view made while the views are being read, through later writes', async () => {
		const views = deferred<View[]>();
		vi.mocked(api.views.list).mockReturnValue(views.promise);
		const made = (id: string, text: string): View => ({
			id,
			kind: 'merge_requests',
			name: id,
			position: 0,
			filters: { text }
		});
		vi.mocked(api.views.create).mockResolvedValueOnce(made('first', 'crash'));
		vi.mocked(api.views.create).mockResolvedValueOnce(made('second', 'slow'));
		visit('');
		const save = async (name: string) => {
			await userEvent.click(screen.getByRole('button', { name: 'New view' }));
			const sheet = screen.getByRole('dialog');
			await userEvent.type(within(sheet).getByRole('textbox', { name: 'Name' }), name);
			await userEvent.click(within(sheet).getByRole('button', { name: 'Save' }));
		};
		await save('first');
		// The older list answers after the view was asked for: it lands first.
		views.resolve([]);
		await waitFor(() => expect(page.url.search).toBe('?view=first'));
		const tab = (name: string) => screen.getByRole('link', { name });
		await waitFor(() => expect(tab('first')).toHaveAttribute('aria-current', 'page'));
		await waitFor(() => expect(readWith({ q: 'crash' })).toEqual(['p1', 'p2']));
		expect(screen.queryByText('That view no longer exists: this is All.')).not.toBeInTheDocument();
		// A later write ends at the list the engine saved, which holds it.
		await save('second');
		await waitFor(() => expect(page.url.search).toBe('?view=second'));
		expect(tab('first')).toBeInTheDocument();
		expect(tab('second')).toHaveAttribute('aria-current', 'page');
	});

	it('lists nothing in a linked view’s place while the views cannot be read, until a retry', async () => {
		vi.mocked(api.views.list).mockRejectedValue(new Error('down'));
		visit('?view=scoped');
		expect(await screen.findByText('Couldn’t read the view this link opens')).toBeInTheDocument();
		expect(list()).not.toHaveBeenCalled();
		vi.mocked(api.views.list).mockResolvedValue([scoped]);
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		await waitFor(() => expect(list()).toHaveBeenCalled());
		expect(list().mock.calls).toEqual([['p1', undefined, drafts]]);
	});

	it('lists a view saved after the views could not be read, its filters and all', async () => {
		vi.mocked(api.views.list).mockRejectedValue(new Error('down'));
		vi.mocked(api.views.create).mockResolvedValue({ ...scoped, id: 'review-fresh', name: 'Fresh' });
		visit('');
		await waitFor(() => expect(readWith({})).toEqual(['p1', 'p2']));
		await userEvent.click(screen.getByRole('button', { name: 'New view' }));
		const sheet = screen.getByRole('dialog');
		await userEvent.type(within(sheet).getByRole('textbox', { name: 'Name' }), 'Fresh');
		await userEvent.click(within(sheet).getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(page.url.search).toBe('?view=review-fresh'));
		await waitFor(() => expect(readWith(drafts)).toEqual(['p1']));
		expect(screen.getByRole('link', { name: 'Fresh' })).toHaveAttribute('aria-current', 'page');
		expect(screen.queryByText('Couldn’t read the view this link opens')).not.toBeInTheDocument();
	});

	it('lists All for a linked view that is not there, and says so', async () => {
		visit('?view=gone');
		expect(await screen.findByText('That view no longer exists: this is All.')).toBeInTheDocument();
		await waitFor(() => expect(readWith({})).toEqual(['p1', 'p2']));
	});
});
