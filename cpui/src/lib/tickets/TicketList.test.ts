import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { createRawSnippet } from 'svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { TicketPage } from '$lib/domain';
import type { Unapplied } from '$lib/domain/view';
import { fleet } from '$lib/app/fleet.svelte';
import { aTicketRow } from '$test/fixtures';
import { deferred } from '$test/helpers';
import TicketList from './TicketList.svelte';

vi.mock('$lib/api', () => ({ api: { projects: { tickets: vi.fn() } } }));

const page = (keys: string[], next = '', warnings: Unapplied[] = []): TicketPage => ({
	tickets: keys.map((k) => aTicketRow({ key: k, title: `Title ${k}` })),
	next,
	warnings
});
const list = () => vi.mocked(api.projects.tickets);
const setup = (over: Record<string, unknown> = {}) =>
	render(TicketList, { projectId: 'p1', ...over });

beforeEach(() => {
	vi.resetAllMocks();
	fleet.reset();
	list().mockResolvedValue(page(['A-1']));
});

describe('TicketList', () => {
	it("reads every ticket of the workshop's source on All, done ones too", async () => {
		setup();
		expect(await screen.findByRole('link', { name: 'Title A-1' })).toHaveAttribute(
			'href',
			'/w/p1/tickets/A-1'
		);
		expect(list()).toHaveBeenCalledWith('p1', {
			done: 'any',
			cursor: undefined,
			refresh: undefined
		});
	});

	it("sends the view's whole query", async () => {
		setup({
			viewFilters: {
				workshop: 'p9',
				done: 'open',
				text: 'crash',
				tickets: {
					assignee: { me: true },
					project: 'ABC',
					statuses: ['TODO', 'Doing'],
					types: ['Bug'],
					labels: ['ui']
				}
			}
		});
		await screen.findByText('Title A-1');
		expect(list()).toHaveBeenCalledWith('p1', {
			done: 'open',
			q: 'crash',
			assignee: '@me',
			project: 'ABC',
			status: ['TODO', 'Doing'],
			type: ['Bug'],
			label: ['ui'],
			cursor: undefined,
			refresh: undefined
		});
	});

	it('names the filters the source could not apply', async () => {
		list().mockResolvedValue(
			page(['A-1'], '', [{ filter: 'assignee', reason: 'the internal tracker has no assignee' }])
		);
		setup({ viewFilters: { tickets: { assignee: { me: true } } } });
		expect(await screen.findByText(/the internal tracker has no assignee/)).toBeInTheDocument();
		expect(screen.getByText('Title A-1')).toBeInTheDocument();
	});

	it('names them over an empty list too', async () => {
		list().mockResolvedValue(page([], '', [{ filter: 'type', reason: 'one type at most' }]));
		setup({ viewFilters: { tickets: { types: ['Bug', 'Task'] } } });
		expect(await screen.findByText(/one type at most/)).toBeInTheDocument();
		expect(screen.getByText('No tickets match')).toBeInTheDocument();
	});

	it('starts over on another view, and not on the same filters handed over again', async () => {
		const { rerender } = setup({ viewFilters: { done: 'open' } });
		await screen.findByText('Title A-1');
		expect(list()).toHaveBeenCalledTimes(1);
		await rerender({ viewFilters: { done: 'open' } });
		expect(list()).toHaveBeenCalledTimes(1);
		list().mockResolvedValue(page(['B-1']));
		await rerender({ viewFilters: { done: 'done' } });
		expect(await screen.findByText('Title B-1')).toBeInTheDocument();
		expect(list()).toHaveBeenLastCalledWith('p1', expect.objectContaining({ done: 'done' }));
	});

	it('loads the next page with the cursor, and stops on the last', async () => {
		list()
			.mockResolvedValueOnce(page(['A-1'], 'c2'))
			.mockResolvedValueOnce(page(['A-2']));
		setup();
		await userEvent.click(await screen.findByRole('button', { name: 'Load more' }));
		expect(await screen.findByText('Title A-2')).toBeInTheDocument();
		expect(screen.getByText('Title A-1')).toBeInTheDocument();
		expect(list()).toHaveBeenLastCalledWith('p1', expect.objectContaining({ cursor: 'c2' }));
		expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument();
	});

	it("searches on Enter in place of the view's text, and goes back to it once cleared", async () => {
		setup({ viewFilters: { text: 'saved' } });
		const box = await screen.findByRole('searchbox', { name: 'Search the tracker' });
		await userEvent.type(box, ' keys {Enter}');
		await waitFor(() =>
			expect(list()).toHaveBeenLastCalledWith('p1', expect.objectContaining({ q: 'keys' }))
		);
		await userEvent.clear(box);
		await waitFor(() =>
			expect(list()).toHaveBeenLastCalledWith('p1', expect.objectContaining({ q: 'saved' }))
		);
	});

	it('reads the tracker now on Refresh', async () => {
		setup();
		await screen.findByText('Title A-1');
		await userEvent.click(screen.getByRole('button', { name: /Refresh/ }));
		expect(list()).toHaveBeenLastCalledWith('p1', expect.objectContaining({ refresh: true }));
	});

	it('names Refresh for a screen reader, its glyph aside (a phone shows the glyph alone)', async () => {
		setup();
		await screen.findByText('Title A-1');
		const refresh = screen.getByRole('button', { name: 'Refresh' });
		expect(refresh).toHaveAttribute('title', expect.stringMatching(/./));
		expect(refresh.querySelector('[aria-hidden="true"]')).toHaveTextContent('↻');
		expect(refresh.querySelector('.refresh-label')).toHaveTextContent('Refresh');
	});

	it('shares the filter row: the page’s own select, the search, Refresh', async () => {
		const filters = createRawSnippet(() => ({
			render: () => '<span class="sel"><button>Workshop</button></span>'
		}));
		const { container } = setup({ filters });
		await screen.findByText('Title A-1');
		const row = container.querySelector('.filters')!;
		// A phone lifts the search to a row of its own; the selects share the next.
		expect(row.querySelector(':scope > .si')).toBeInTheDocument();
		expect(row.querySelectorAll(':scope > .sel')).toHaveLength(1);
	});

	it('shows a skeleton, then a failure with a retry', async () => {
		list().mockRejectedValueOnce(new Error('rate limited'));
		setup();
		expect(await screen.findByText('rate limited')).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		expect(await screen.findByText('Title A-1')).toBeInTheDocument();
	});

	it('keeps the rows when loading more fails', async () => {
		list()
			.mockResolvedValueOnce(page(['A-1'], 'c2'))
			.mockRejectedValueOnce(new Error('down'));
		setup();
		await userEvent.click(await screen.findByRole('button', { name: 'Load more' }));
		expect(await screen.findByText('down')).toBeInTheDocument();
		expect(screen.getByText('Title A-1')).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }));
		expect(screen.queryByText('down')).not.toBeInTheDocument();
	});

	it('drops an answer a later load overtook', async () => {
		const slow = deferred<TicketPage>();
		list()
			.mockReturnValueOnce(slow.promise)
			.mockResolvedValueOnce(page(['B-1']));
		const { rerender } = setup();
		await rerender({ projectId: 'p2' });
		expect(await screen.findByText('Title B-1')).toBeInTheDocument();
		slow.resolve(page(['OLD']));
		await Promise.resolve();
		expect(screen.queryByText('Title OLD')).not.toBeInTheDocument();
	});

	it('says when the source has no tickets, with what the page offers', async () => {
		list().mockResolvedValue(page([]));
		const empty = createRawSnippet(() => ({ render: () => '<a href="/new">Write one</a>' }));
		setup({ empty });
		expect(await screen.findByText('No tickets')).toBeInTheDocument();
		expect(screen.getByRole('link', { name: 'Write one' })).toBeInTheDocument();
	});

	it("says when nothing matches the view's filters", async () => {
		list().mockResolvedValue(page([]));
		setup({ viewFilters: { done: 'done' } });
		expect(await screen.findByText('No tickets match')).toBeInTheDocument();
	});

	it('reads on past a page the tracker filtered to nothing, to the tickets that match', async () => {
		list()
			.mockResolvedValueOnce(page([], '2'))
			.mockResolvedValueOnce(page(['A-7'], '3'))
			.mockResolvedValueOnce(page([]));
		setup({ viewFilters: { tickets: { project: 'lu/a' }, text: 'repo:lu/b' } });
		expect(await screen.findByText('No matches yet')).toBeInTheDocument();
		expect(screen.queryByText('No tickets match')).not.toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: 'Load more' }));
		expect(await screen.findByRole('link', { name: 'Title A-7' })).toBeInTheDocument();
		expect(list()).toHaveBeenLastCalledWith('p1', expect.objectContaining({ cursor: '2' }));
		expect(screen.queryByText('No matches yet')).not.toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: 'Load more' }));
		await waitFor(() =>
			expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument()
		);
		expect(screen.getByRole('link', { name: 'Title A-7' })).toBeInTheDocument();
	});

	it('says when no page past an empty one could be read, and lets it be asked again', async () => {
		list()
			.mockResolvedValueOnce(page([], '2'))
			.mockRejectedValueOnce(new Error('down'))
			.mockResolvedValueOnce(page(['A-7']));
		setup({ viewFilters: { done: 'done' } });
		await userEvent.click(await screen.findByRole('button', { name: 'Load more' }));
		expect(await screen.findByText('down')).toBeInTheDocument();
		expect(screen.getByText('No matches yet')).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: 'Load more' }));
		expect(await screen.findByRole('link', { name: 'Title A-7' })).toBeInTheDocument();
		expect(list()).toHaveBeenLastCalledWith('p1', expect.objectContaining({ cursor: '2' }));
	});

	it('says when nothing matches the search', async () => {
		list().mockResolvedValue(page([]));
		setup();
		await screen.findByText('No tickets');
		await userEvent.type(screen.getByRole('searchbox'), 'zzz{Enter}');
		expect(await screen.findByText('No tickets match')).toBeInTheDocument();
	});

	it("puts the page's action at the filter row's end, after Refresh", async () => {
		const action = createRawSnippet(() => ({ render: () => '<a href="/new">New ticket</a>' }));
		const { container } = setup({ action });
		await screen.findByRole('link', { name: 'Title A-1' });
		const row = container.querySelector('.filters')!;
		expect(row.lastElementChild).toHaveAccessibleName('New ticket');
		expect(row.lastElementChild?.previousElementSibling).toHaveAccessibleName(/Refresh/);
	});
});
