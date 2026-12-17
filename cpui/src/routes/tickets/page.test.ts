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
	return { page: bindable({ params: {}, url: new URL('http://localhost/tickets') }) };
});
vi.mock('$lib/api', () => ({
	api: {
		views: { list: vi.fn(), create: vi.fn(), update: vi.fn(), reorder: vi.fn(), remove: vi.fn() },
		projects: {
			tickets: vi.fn(),
			ticketStatuses: vi.fn(),
			ticketTypes: vi.fn(),
			ticketLabels: vi.fn()
		}
	}
}));
vi.mock('$lib/ui/toast.svelte', () => ({ toast: vi.fn() }));

const tickets = () => vi.mocked(api.projects.tickets);

/** Moves the page to this URL, as a navigation (goto) does. */
function at(url: string) {
	page.url = new URL(url, 'http://localhost') as typeof page.url;
}

function visit(query: string) {
	at(`/tickets${query}`);
	return render(Page);
}

beforeEach(() => {
	vi.resetAllMocks();
	fleet.projects = [aWorkshop({ id: 'p1', name: 'shop' }), aWorkshop({ id: 'p2', name: 'docs' })];
	fleet.updatedAt = 1;
	vi.mocked(goto).mockImplementation(async (url) => at(String(url)));
	vi.mocked(api.views.list).mockResolvedValue([]);
	tickets().mockResolvedValue({ tickets: [], next: '', warnings: [] });
	vi.mocked(api.projects.ticketStatuses).mockResolvedValue({ statuses: [], readOnly: true });
	vi.mocked(api.projects.ticketTypes).mockResolvedValue([]);
	vi.mocked(api.projects.ticketLabels).mockResolvedValue([]);
});
afterEach(() => {
	fleet.projects = [];
	fleet.updatedAt = null;
});

describe('the tickets page', () => {
	it('saves All’s search and workshop as a view, which reads the same after a reload', async () => {
		const saved: View = {
			id: 'new',
			kind: 'tickets',
			name: 'Docs crashes',
			position: 0,
			filters: { workshop: 'p2', text: 'crash' }
		};
		vi.mocked(api.views.create).mockResolvedValue(saved);
		const { unmount } = visit('');
		await waitFor(() => expect(tickets()).toHaveBeenCalledWith('p1', { done: 'any' }));
		// The first workshop, shown when none is picked, is no filter.
		expect(screen.queryByRole('button', { name: 'Save as view' })).not.toBeInTheDocument();

		await choose('Workshop', 'docs');
		await userEvent.type(screen.getByRole('searchbox'), 'crash{Enter}');
		await waitFor(() =>
			expect(tickets()).toHaveBeenLastCalledWith('p2', { done: 'any', q: 'crash' })
		);
		await userEvent.click(screen.getByRole('button', { name: 'Save as view' }));
		const sheet = screen.getByRole('dialog');
		expect(sheet).toHaveAccessibleName('Save these filters as a view');
		await userEvent.type(within(sheet).getByRole('textbox', { name: 'Name' }), 'Docs crashes');
		await userEvent.click(within(sheet).getByRole('button', { name: 'Save as view' }));

		expect(api.views.create).toHaveBeenCalledWith({
			kind: 'tickets',
			name: 'Docs crashes',
			filters: { workshop: 'p2', text: 'crash' }
		});
		await waitFor(() => expect(page.url.search).toBe('?view=new'));

		unmount();
		tickets().mockClear();
		vi.mocked(api.views.list).mockResolvedValue([saved]);
		render(Page);
		await waitFor(() =>
			expect(tickets()).toHaveBeenLastCalledWith('p2', { done: 'any', q: 'crash' })
		);
		expect(screen.getByRole('link', { name: 'Docs crashes' })).toHaveAttribute(
			'aria-current',
			'page'
		);
	});

	it('keeps the first workshop, shown when none is picked, out of the tabs and what All saves', async () => {
		const view = (id: string, workshop?: string): View => ({
			id,
			kind: 'tickets',
			name: id,
			position: 0,
			filters: { workshop, text: 'x' }
		});
		vi.mocked(api.views.list).mockResolvedValue([view('mine'), view('docs-view', 'p2')]);
		vi.mocked(api.views.create).mockResolvedValue({ ...view('new'), filters: { text: 'crash' } });
		visit('');
		const tab = (name: string) => screen.getByRole('link', { name });
		await waitFor(() => expect(tab('mine')).toHaveAttribute('href', '/tickets?view=mine'));
		at(tab('mine').getAttribute('href')!);
		await waitFor(() => expect(tickets()).toHaveBeenLastCalledWith('p1', { done: 'any', q: 'x' }));
		expect(tab('All')).toHaveAttribute('href', '/tickets');
		// A view's own workshop shows in the picker, and is not taken to All.
		at(tab('docs-view').getAttribute('href')!);
		await waitFor(() => expect(tickets()).toHaveBeenLastCalledWith('p2', { done: 'any', q: 'x' }));
		expect(tab('All')).toHaveAttribute('href', '/tickets');
		at(tab('All').getAttribute('href')!);
		await waitFor(() => expect(tickets()).toHaveBeenLastCalledWith('p1', { done: 'any' }));
		expect(screen.queryByRole('button', { name: 'Save as view' })).not.toBeInTheDocument();

		await userEvent.type(screen.getByRole('searchbox'), 'crash{Enter}');
		await userEvent.click(screen.getByRole('button', { name: 'Save as view' }));
		const sheet = screen.getByRole('dialog');
		await userEvent.type(within(sheet).getByRole('textbox', { name: 'Name' }), 'Crashes');
		await userEvent.click(within(sheet).getByRole('button', { name: 'Save as view' }));
		expect(api.views.create).toHaveBeenCalledWith({
			kind: 'tickets',
			name: 'Crashes',
			filters: { text: 'crash' }
		});

		// A workshop picked is kept on every tab that names none.
		at('/tickets?project=p2');
		await waitFor(() =>
			expect(tab('mine')).toHaveAttribute('href', '/tickets?project=p2&view=mine')
		);
		expect(tab('docs-view')).toHaveAttribute('href', '/tickets?view=docs-view');
	});

	it('reads a linked view’s tickets only once the views are, its first read already filtered', async () => {
		const mine: View = {
			id: 'mine',
			kind: 'tickets',
			name: 'Mine',
			position: 0,
			filters: { workshop: 'p2', done: 'open', tickets: { assignee: { me: true } } }
		};
		const views = deferred<View[]>();
		vi.mocked(api.views.list).mockReturnValue(views.promise);
		visit('?view=mine');
		await tick();
		expect(tickets()).not.toHaveBeenCalled();
		views.resolve([mine]);
		await waitFor(() => expect(tickets()).toHaveBeenCalled());
		expect(tickets().mock.calls).toEqual([['p2', { done: 'open', assignee: '@me' }]]);
	});

	it('keeps a view made while the views are being read, through later writes', async () => {
		const views = deferred<View[]>();
		vi.mocked(api.views.list).mockReturnValue(views.promise);
		const made = (id: string, text: string): View => ({
			id,
			kind: 'tickets',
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
		await waitFor(() =>
			expect(tickets()).toHaveBeenLastCalledWith('p1', { done: 'any', q: 'crash' })
		);
		expect(screen.queryByText('That view no longer exists: this is All.')).not.toBeInTheDocument();
		// A later write ends at the list the engine saved, which holds it.
		await save('second');
		await waitFor(() => expect(page.url.search).toBe('?view=second'));
		expect(tab('first')).toBeInTheDocument();
		expect(tab('second')).toHaveAttribute('aria-current', 'page');
	});

	it('lists nothing in a linked view’s place while the views cannot be read, until a retry', async () => {
		vi.mocked(api.views.list).mockRejectedValue(new Error('down'));
		visit('?view=mine');
		expect(await screen.findByText('Couldn’t read the view this link opens')).toBeInTheDocument();
		expect(tickets()).not.toHaveBeenCalled();
		vi.mocked(api.views.list).mockResolvedValue([
			{ id: 'mine', kind: 'tickets', name: 'Mine', position: 0, filters: { text: 'x' } }
		]);
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		await waitFor(() => expect(tickets()).toHaveBeenCalledWith('p1', { done: 'any', q: 'x' }));
		expect(tickets()).toHaveBeenCalledTimes(1);
	});

	it('lists a view saved after the views could not be read, its filters and all', async () => {
		vi.mocked(api.views.list).mockRejectedValue(new Error('down'));
		vi.mocked(api.views.create).mockResolvedValue({
			id: 'fresh',
			kind: 'tickets',
			name: 'Fresh',
			position: 0,
			filters: { done: 'open', text: 'crash' }
		});
		visit('');
		await waitFor(() => expect(tickets()).toHaveBeenCalledWith('p1', { done: 'any' }));
		await userEvent.click(screen.getByRole('button', { name: 'New view' }));
		const sheet = screen.getByRole('dialog');
		await userEvent.type(within(sheet).getByRole('textbox', { name: 'Name' }), 'Fresh');
		await userEvent.click(within(sheet).getByRole('button', { name: 'Save' }));
		await waitFor(() => expect(page.url.search).toBe('?view=fresh'));
		await waitFor(() =>
			expect(tickets()).toHaveBeenLastCalledWith('p1', { done: 'open', q: 'crash' })
		);
		expect(screen.getByRole('link', { name: 'Fresh' })).toHaveAttribute('aria-current', 'page');
		expect(screen.queryByText('Couldn’t read the view this link opens')).not.toBeInTheDocument();
	});

	it('lists All for a linked view that is not there, and says so', async () => {
		visit('?view=gone');
		expect(await screen.findByText('That view no longer exists: this is All.')).toBeInTheDocument();
		await waitFor(() => expect(tickets()).toHaveBeenCalledWith('p1', { done: 'any' }));
	});
});
