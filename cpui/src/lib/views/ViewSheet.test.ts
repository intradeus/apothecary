import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { createRawSnippet } from 'svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { View, ViewFilters } from '$lib/domain/view';
import { confirmDialog } from '$lib/ui/confirm.svelte';
import { toast } from '$lib/ui/toast.svelte';
import { asPhone, deferred } from '$test/helpers';
import ViewSheet from './ViewSheet.svelte';
import { ViewStore } from './views.svelte';

vi.mock('$lib/api', () => ({
	api: {
		views: {
			list: vi.fn(),
			create: vi.fn(),
			update: vi.fn(),
			reorder: vi.fn(),
			remove: vi.fn()
		}
	}
}));
vi.mock('$lib/ui/confirm.svelte', () => ({ confirmDialog: vi.fn() }));
vi.mock('$lib/ui/toast.svelte', () => ({ toast: vi.fn() }));

const aView = (over: Partial<View> = {}): View => ({
	id: 'v1',
	kind: 'tickets',
	name: 'My TODO',
	position: 0,
	filters: { done: 'open' },
	...over
});

type EditorArgs = { filters: ViewFilters; onchange: (f: ViewFilters) => void };

/** A stand-in for a kind's filter editor: it shows the filters it was
 *  given and, on a press, hands back the filters with a label added. */
const editor = createRawSnippet((args: () => EditorArgs) => ({
	render: () => '<button type="button">Add label</button>',
	setup: (node: Element) => {
		node.setAttribute('data-filters', JSON.stringify(args().filters));
		node.addEventListener('click', () =>
			args().onchange({ ...args().filters, tickets: { labels: ['ui'] } })
		);
	}
}));

async function store(views: View[] = [aView()]) {
	vi.mocked(api.views.list).mockResolvedValue(views);
	const s = new ViewStore('tickets');
	await s.load();
	return s;
}

const nameField = () => screen.getByRole('textbox', { name: 'Name' });
const sheet = () => screen.getByRole('dialog');

beforeEach(() => vi.resetAllMocks());

describe('ViewSheet', () => {
	it('makes a new view from what the editor set', async () => {
		const s = await store([]);
		const onsaved = vi.fn();
		vi.mocked(api.views.create).mockResolvedValue(aView({ id: 'v9', name: 'Mine' }));
		render(ViewSheet, { store: s, open: true, filters: {}, editor, onsaved });

		expect(sheet()).toHaveAccessibleName('New view');
		expect(nameField()).toHaveValue('');
		await userEvent.type(nameField(), '  Mine ');
		await userEvent.click(screen.getByRole('button', { name: 'Add label' }));
		await userEvent.click(screen.getByRole('button', { name: 'Save' }));

		expect(api.views.create).toHaveBeenCalledWith({
			kind: 'tickets',
			name: 'Mine',
			filters: { tickets: { labels: ['ui'] } }
		});
		expect(onsaved).toHaveBeenCalledWith(expect.objectContaining({ id: 'v9' }));
		expect(toast).toHaveBeenCalledWith('Saved “Mine”', { tone: 'ok' });
		expect(s.views.map((v) => v.id)).toEqual(['v9']);
		await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
	});

	it('saves All’s filters as a view', async () => {
		const s = await store([]);
		vi.mocked(api.views.create).mockResolvedValue(aView({ id: 'v2', name: 'Bugs' }));
		const filters: ViewFilters = { workshop: 'w1', text: 'crash' };
		render(ViewSheet, { store: s, open: true, filters, editor });

		expect(sheet()).toHaveAccessibleName('Save these filters as a view');
		expect(screen.getByRole('button', { name: 'Add label' })).toHaveAttribute(
			'data-filters',
			JSON.stringify(filters)
		);
		expect(screen.queryByRole('button', { name: 'Delete' })).not.toBeInTheDocument();
		await userEvent.type(nameField(), 'Bugs');
		await userEvent.click(screen.getByRole('button', { name: 'Save as view' }));
		expect(api.views.create).toHaveBeenCalledWith({ kind: 'tickets', name: 'Bugs', filters });
	});

	it('edits a view: its name and filters to start, saved in place', async () => {
		const v = aView();
		const s = await store([v]);
		vi.mocked(api.views.update).mockResolvedValue(aView({ name: 'Renamed' }));
		render(ViewSheet, { store: s, open: true, view: v, filters: v.filters, editor });

		expect(sheet()).toHaveAccessibleName('Edit view');
		expect(nameField()).toHaveValue('My TODO');
		await userEvent.clear(nameField());
		await userEvent.type(nameField(), 'Renamed');
		await userEvent.click(screen.getByRole('button', { name: 'Save' }));
		expect(api.views.update).toHaveBeenCalledWith('v1', {
			name: 'Renamed',
			filters: { done: 'open' }
		});
		expect(s.views[0].name).toBe('Renamed');
	});

	it('asks for a name, and refuses one past 80 characters', async () => {
		const s = await store([]);
		render(ViewSheet, { store: s, open: true, filters: {}, editor });
		await userEvent.click(screen.getByRole('button', { name: 'Save' }));
		expect(screen.getByText('Give the view a name.')).toBeInTheDocument();
		expect(nameField()).toHaveAttribute('aria-invalid', 'true');

		await userEvent.type(nameField(), 'x'.repeat(81));
		expect(screen.getByText('At most 80 characters.')).toBeInTheDocument();
		await userEvent.type(nameField(), '{Backspace}');
		expect(screen.queryByText('At most 80 characters.')).not.toBeInTheDocument();
		expect(api.views.create).not.toHaveBeenCalled();
	});

	it('shows why the engine refused the save, and stays open', async () => {
		const s = await store([]);
		const d = deferred<View>();
		vi.mocked(api.views.create).mockReturnValue(d.promise);
		render(ViewSheet, { store: s, open: true, filters: {}, editor });
		await userEvent.type(nameField(), 'Dup');
		await userEvent.click(screen.getByRole('button', { name: 'Save' }));
		expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
		d.reject(new Error('a view named Dup exists'));

		expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t save the view');
		expect(screen.getByText('a view named Dup exists')).toBeInTheDocument();
		expect(sheet()).toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled();
	});

	it('deletes a view once confirmed', async () => {
		const v = aView();
		const s = await store([v]);
		const ondeleted = vi.fn();
		vi.mocked(confirmDialog).mockResolvedValue(true);
		vi.mocked(api.views.remove).mockResolvedValue(undefined);
		render(ViewSheet, { store: s, open: true, view: v, filters: v.filters, editor, ondeleted });

		await userEvent.click(screen.getByRole('button', { name: 'Delete' }));
		const asked = vi.mocked(confirmDialog).mock.calls[0][0];
		expect(asked).toMatchObject({ title: 'Delete this view?', action: 'Delete view' });
		expect(asked.body).toContain('<b>My TODO</b>');
		expect(api.views.remove).toHaveBeenCalledWith('v1');
		expect(ondeleted).toHaveBeenCalledWith('v1');
		expect(s.views).toEqual([]);
		expect(toast).toHaveBeenCalledWith('Deleted “My TODO”', { tone: 'ok' });
	});

	it('escapes the view’s name in the question', async () => {
		const v = aView({ name: '<i>x</i>' });
		const s = await store([v]);
		vi.mocked(confirmDialog).mockResolvedValue(false);
		render(ViewSheet, { store: s, open: true, view: v, filters: {}, editor });
		await userEvent.click(screen.getByRole('button', { name: 'Delete' }));
		expect(vi.mocked(confirmDialog).mock.calls[0][0].body).not.toContain('<i>');
	});

	it('keeps the view when the delete is not confirmed', async () => {
		const v = aView();
		const s = await store([v]);
		vi.mocked(confirmDialog).mockResolvedValue(false);
		render(ViewSheet, { store: s, open: true, view: v, filters: v.filters, editor });
		await userEvent.click(screen.getByRole('button', { name: 'Delete' }));
		expect(api.views.remove).not.toHaveBeenCalled();
		expect(sheet()).toBeInTheDocument();
	});

	it('shows a refused delete, the view back in its place', async () => {
		const v = aView();
		const s = await store([v]);
		vi.mocked(confirmDialog).mockResolvedValue(true);
		vi.mocked(api.views.remove).mockRejectedValue(new Error('gone wrong'));
		render(ViewSheet, { store: s, open: true, view: v, filters: v.filters, editor });
		await userEvent.click(screen.getByRole('button', { name: 'Delete' }));
		expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t delete the view');
		expect(s.views).toHaveLength(1);
	});

	it('closes from its close button', async () => {
		const s = await store([]);
		render(ViewSheet, { store: s, open: true, filters: {}, editor });
		await userEvent.click(screen.getByRole('button', { name: 'Close' }));
		await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
	});

	it('starts over each time it opens', async () => {
		const s = await store([]);
		const { rerender } = render(ViewSheet, { store: s, open: true, filters: {}, editor });
		await userEvent.type(nameField(), 'half typed');
		await rerender({ open: false });
		await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
		await rerender({ open: true });
		expect(nameField()).toHaveValue('');
	});

	it('rises from the bottom on a phone, its actions finger-sized', async () => {
		asPhone();
		const v = aView();
		const s = await store([v]);
		render(ViewSheet, { store: s, open: true, view: v, filters: v.filters, editor });
		expect(sheet()).toHaveClass('bottom');
		// .btn and .btn-icon are min-height var(--hit) under a finger.
		expect(screen.getByRole('button', { name: 'Save' })).toHaveClass('btn');
		expect(screen.getByRole('button', { name: 'Delete' })).toHaveClass('btn');
		expect(screen.getByRole('button', { name: 'Close' })).toHaveClass('btn-icon');
	});

	it('slides in from the right on a wider screen', async () => {
		const s = await store([]);
		render(ViewSheet, { store: s, open: true, filters: {}, editor });
		expect(sheet()).toHaveClass('right');
	});
});
