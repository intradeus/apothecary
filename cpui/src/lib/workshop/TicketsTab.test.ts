import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { tick } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { api } from '$lib/api';
import type { Project, TicketSource } from '$lib/domain';
import type { View, ViewFilters } from '$lib/domain/view';
import { fleet } from '$lib/app/fleet.svelte';
import type * as confirm from '$lib/ui/confirm.svelte';
import { confirmDialog } from '$lib/ui/confirm.svelte';
import { anOperatorProject, aTicketRow, aViewerProject } from '$test/fixtures';
import { aWorkshop } from '$test/fixtures/app.svelte';
import WithHeader from '$test/fixtures/WithHeader.svelte';
import { deferred } from '$test/helpers';
import TicketsTab from './TicketsTab.svelte';

// The page's URL as SvelteKit's page state holds it; goto moves it.
vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return { page: bindable({ params: {}, url: new URL('http://localhost/w/p1?tab=tickets') }) };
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
vi.mock('$lib/ui/confirm.svelte', async (actual) => ({
	...(await actual<typeof confirm>()),
	confirmDialog: vi.fn()
}));

const own: TicketSource = { kind: 'internal', name: 'Mine', home: '' };
const jira: TicketSource = { kind: 'jira', name: 'Jira', home: 'https://acme.atlassian.net' };
const tickets = () => vi.mocked(api.projects.tickets);
const aView = (id: string, filters: ViewFilters): View => ({
	id,
	kind: 'tickets',
	name: id,
	position: 0,
	filters
});

function at(url: string) {
	page.url = new URL(url, 'http://localhost') as typeof page.url;
}
const setup = (p: Project = aWorkshop({ id: 'p1', name: 'shop', ticketSource: own })) =>
	render(WithHeader, { props: { page: TicketsTab, props: { project: p } } });
const visit = (query: string) => {
	at(`/w/p1?tab=tickets${query}`);
	return setup();
};
const sheet = () => screen.getByRole('dialog');
async function saveSheet(name: string, button = 'Save') {
	await userEvent.type(within(sheet()).getByRole('textbox', { name: 'Name' }), name);
	await userEvent.click(within(sheet()).getByRole('button', { name: button }));
}

beforeEach(() => {
	vi.resetAllMocks();
	fleet.projects = [aWorkshop({ id: 'p1', name: 'shop' }), aWorkshop({ id: 'p2', name: 'docs' })];
	fleet.updatedAt = 1;
	at('/w/p1?tab=tickets');
	vi.mocked(goto).mockImplementation(async (url) => at(String(url)));
	vi.mocked(api.views.list).mockResolvedValue([]);
	tickets().mockResolvedValue({ tickets: [], next: '', warnings: [] });
	vi.mocked(api.projects.ticketStatuses).mockResolvedValue({ statuses: [], readOnly: true });
	vi.mocked(api.projects.ticketTypes).mockResolvedValue([]);
	vi.mocked(api.projects.ticketLabels).mockResolvedValue([]);
});
afterEach(() => fleet.reset());

describe('TicketsTab', () => {
	it('reads the workshop’s live list, done ones too, as All', async () => {
		tickets().mockResolvedValue({
			tickets: [aTicketRow({ key: 'P-1', title: 'Add keys' })],
			next: '',
			warnings: []
		});
		setup();
		expect(await screen.findByRole('link', { name: 'Add keys' })).toHaveAttribute(
			'href',
			'/w/p1/tickets/P-1'
		);
		expect(tickets().mock.calls).toEqual([['p1', { done: 'any' }]]);
	});

	it('links each view’s tab on this workshop’s page, the tab kept', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', {})]);
		setup();
		const nav = screen.getByRole('navigation', { name: 'Views' });
		expect(within(nav).getByRole('link', { name: 'All' })).toHaveAttribute(
			'href',
			'/w/p1?tab=tickets'
		);
		expect(await within(nav).findByRole('link', { name: 'v' })).toHaveAttribute(
			'href',
			'/w/p1?tab=tickets&view=v'
		);
	});

	it('sends the view’s filters to this workshop’s source', async () => {
		vi.mocked(api.views.list).mockResolvedValue([
			aView('v', {
				done: 'open',
				text: 'crash',
				tickets: { assignee: { me: true }, statuses: ['To do'], labels: ['bug'] }
			})
		]);
		visit('&view=v');
		await waitFor(() =>
			expect(tickets()).toHaveBeenCalledWith('p1', {
				done: 'open',
				q: 'crash',
				assignee: '@me',
				status: ['To do'],
				label: ['bug']
			})
		);
		expect(screen.getByRole('link', { name: 'v' })).toHaveAttribute('aria-current', 'page');
	});

	it('reads a view naming another workshop on this one, and says so', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { workshop: 'p2', done: 'open' })]);
		visit('&view=v');
		expect(
			await screen.findByText('This view is for docs; it is shown here on shop.')
		).toBeInTheDocument();
		await waitFor(() => expect(tickets()).toHaveBeenCalled());
		expect(tickets().mock.calls).toEqual([['p1', { done: 'open' }]]);
	});

	it('says nothing of a view naming this workshop', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { workshop: 'p1', done: 'open' })]);
		visit('&view=v');
		await waitFor(() => expect(tickets()).toHaveBeenCalledWith('p1', { done: 'open' }));
		expect(screen.queryByText(/This view is for/)).not.toBeInTheDocument();
		expect(screen.queryByText(/no longer exists/)).not.toBeInTheDocument();
	});

	it('reads a view whose workshop is gone on this one, and says so', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { workshop: 'gone', text: 'x' })]);
		visit('&view=v');
		expect(
			await screen.findByText('The view’s workshop no longer exists: this is shop.')
		).toBeInTheDocument();
		await waitFor(() => expect(tickets()).toHaveBeenCalledWith('p1', { done: 'any', q: 'x' }));
	});

	it('starts a new view on this workshop, and goes to it', async () => {
		vi.mocked(api.views.create).mockResolvedValue(aView('new', { workshop: 'p1' }));
		setup();
		await userEvent.click(screen.getByRole('button', { name: 'New view' }));
		await saveSheet('Here');
		expect(api.views.create).toHaveBeenCalledWith({
			kind: 'tickets',
			name: 'Here',
			filters: { workshop: 'p1' }
		});
		await waitFor(() => expect(page.url.search).toBe('?tab=tickets&view=new'));
	});

	it('saves All’s search as a view of this workshop, and offers it only with a search', async () => {
		vi.mocked(api.views.create).mockResolvedValue(aView('new', { workshop: 'p1', text: 'crash' }));
		setup();
		await waitFor(() => expect(tickets()).toHaveBeenCalledWith('p1', { done: 'any' }));
		expect(screen.queryByRole('button', { name: 'Save as view' })).not.toBeInTheDocument();
		await userEvent.type(screen.getByRole('searchbox'), 'crash{Enter}');
		await waitFor(() =>
			expect(tickets()).toHaveBeenLastCalledWith('p1', { done: 'any', q: 'crash' })
		);
		await userEvent.click(screen.getByRole('button', { name: 'Save as view' }));
		expect(sheet()).toHaveAccessibleName('Save these filters as a view');
		await saveSheet('Crashes', 'Save as view');
		expect(api.views.create).toHaveBeenCalledWith({
			kind: 'tickets',
			name: 'Crashes',
			filters: { workshop: 'p1', text: 'crash' }
		});
	});

	it('edits the active view’s own filters, its workshop untouched', async () => {
		const v = aView('v', { workshop: 'p2', text: 'x' });
		vi.mocked(api.views.list).mockResolvedValue([v]);
		vi.mocked(api.views.update).mockResolvedValue({ ...v, name: 'v2' });
		visit('&view=v');
		await userEvent.click(await screen.findByRole('button', { name: 'Edit view' }));
		const name = within(sheet()).getByRole('textbox', { name: 'Name' });
		await userEvent.type(name, '2');
		await userEvent.click(within(sheet()).getByRole('button', { name: 'Save' }));
		expect(api.views.update).toHaveBeenCalledWith('v', { name: 'v2', filters: v.filters });
	});

	it('lists All for a linked view that is not there, and says so', async () => {
		visit('&view=gone');
		expect(await screen.findByText('That view no longer exists: this is All.')).toBeInTheDocument();
		await waitFor(() => expect(tickets()).toHaveBeenCalledWith('p1', { done: 'any' }));
	});

	it('reads a linked view’s tickets only once the views are, its first read already filtered', async () => {
		const views = deferred<View[]>();
		vi.mocked(api.views.list).mockReturnValue(views.promise);
		visit('&view=mine');
		await tick();
		expect(tickets()).not.toHaveBeenCalled();
		views.resolve([aView('mine', { done: 'open' })]);
		await waitFor(() => expect(tickets()).toHaveBeenCalled());
		expect(tickets().mock.calls).toEqual([['p1', { done: 'open' }]]);
	});

	it('lists nothing in a linked view’s place while the views cannot be read, until a retry', async () => {
		vi.mocked(api.views.list).mockRejectedValue(new Error('down'));
		visit('&view=mine');
		expect(await screen.findByText('Couldn’t read the view this link opens')).toBeInTheDocument();
		expect(screen.queryByText(/Couldn’t read your views/)).not.toBeInTheDocument();
		expect(tickets()).not.toHaveBeenCalled();
		vi.mocked(api.views.list).mockResolvedValue([aView('mine', { text: 'x' })]);
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		await waitFor(() => expect(tickets()).toHaveBeenCalledWith('p1', { done: 'any', q: 'x' }));
		expect(tickets()).toHaveBeenCalledTimes(1);
	});

	it('lists All under a warning when the views cannot be read', async () => {
		vi.mocked(api.views.list).mockRejectedValue(new Error('down'));
		setup();
		expect(await screen.findByText('Couldn’t read your views: down')).toBeInTheDocument();
		await waitFor(() => expect(tickets()).toHaveBeenCalledWith('p1', { done: 'any' }));
	});

	it('names the filters the source could not apply', async () => {
		tickets().mockResolvedValue({
			tickets: [aTicketRow({ key: 'P-1', title: 'Add keys' })],
			next: '',
			warnings: [{ filter: 'assignee', reason: 'internal tickets have no assignee' }]
		});
		vi.mocked(api.views.list).mockResolvedValue([
			aView('v', { tickets: { assignee: { me: true } } })
		]);
		visit('&view=v');
		expect(await screen.findByText(/internal tickets have no assignee/)).toBeInTheDocument();
	});

	it('goes back to All when the view listed on is deleted', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { text: 'x' })]);
		vi.mocked(api.views.remove).mockResolvedValue(undefined);
		vi.mocked(confirmDialog).mockResolvedValue(true);
		visit('&view=v');
		await userEvent.click(await screen.findByRole('button', { name: 'Manage views' }));
		await userEvent.click(screen.getByRole('button', { name: 'Delete v' }));
		await waitFor(() => expect(page.url.search).toBe('?tab=tickets'));
	});

	it('offers no New ticket to a role without ticket:write', async () => {
		setup(aViewerProject({ id: 'p1', ticketSource: own }));
		await screen.findByText('No tickets');
		expect(screen.queryByRole('link', { name: /New ticket/ })).not.toBeInTheDocument();
	});

	it('offers New ticket on the internal tracker: header, filter row and empty list', async () => {
		const { container } = setup();
		const head = container.querySelector('header a');
		expect(head).toHaveAttribute('href', '/tickets/new?project=p1');
		// A phone has it beside Refresh, its glyph alone; a wider screen, in the header.
		expect(head).toHaveClass('wide-only');
		const row = container.querySelector('.filters a');
		expect(row).toHaveClass('page-action', 'phone-only');
		expect(row).toHaveAccessibleName('+ New ticket');
		await screen.findByText('No tickets');
		expect(screen.getAllByRole('link', { name: /New ticket/ })).toHaveLength(3);
	});

	it('keeps the empty list’s New ticket on a view naming this workshop', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('v', { workshop: 'p1' })]);
		visit('&view=v');
		await screen.findByText('No tickets');
		expect(screen.getAllByRole('link', { name: /New ticket/ })).toHaveLength(3);
	});

	it("offers New ticket to an operator on a shared workshop's internal tracker", async () => {
		const { container } = setup(anOperatorProject({ id: 'p1', ticketSource: own }));
		expect(container.querySelector('header a')).toHaveAttribute('href', '/tickets/new?project=p1');
	});

	it('links a remote source to its tracker instead', async () => {
		const { container } = setup(aWorkshop({ id: 'p1', ticketSource: jira }));
		const link = container.querySelector('header a');
		expect(link).toHaveTextContent('Open in Jira');
		expect(link).toHaveAttribute('href', 'https://acme.atlassian.net');
		expect(screen.queryByRole('link', { name: /New ticket/ })).not.toBeInTheDocument();
	});

	it('offers neither while the source is gone or has no address', () => {
		const { container } = setup(aWorkshop({ id: 'p1', ticketSource: undefined }));
		expect(container.querySelector('header a')).toBeNull();
		setup(aWorkshop({ id: 'p1', ticketSource: { ...jira, home: '' } }));
		expect(screen.queryByRole('link', { name: /Open in/ })).not.toBeInTheDocument();
	});
});
