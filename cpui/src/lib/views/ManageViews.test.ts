import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { View } from '$lib/domain/view';
import { confirmDialog } from '$lib/ui/confirm.svelte';
import { toast } from '$lib/ui/toast.svelte';
import { asPhone } from '$test/helpers';
import ManageViews from './ManageViews.svelte';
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

const aView = (id: string, name: string): View => ({
	id,
	kind: 'merge_requests',
	name,
	position: 0,
	filters: { mrs: { draft: 'no' } }
});

/** A store holding these views; the engine takes any order it is sent. */
async function store(views = [aView('a', 'Mine'), aView('b', 'Review'), aView('c', 'Old')]) {
	vi.mocked(api.views.list).mockResolvedValue(views);
	vi.mocked(api.views.reorder).mockImplementation(async (_kind, ids) =>
		ids.flatMap((id) => views.filter((v) => v.id === id))
	);
	const s = new ViewStore('merge_requests');
	await s.load();
	return s;
}

const names = () => screen.getAllByRole('textbox').map((i) => (i as HTMLInputElement).value);
const button = (name: string) => screen.getByRole('button', { name });
const field = (name: string) => screen.getByRole('textbox', { name: `Name of ${name}` });

beforeEach(() => vi.resetAllMocks());

describe('ManageViews', () => {
	it('lists the views in order, with nothing above the first or below the last', async () => {
		render(ManageViews, { store: await store(), open: true });
		expect(screen.getByRole('dialog')).toHaveAccessibleName('Manage views');
		expect(names()).toEqual(['Mine', 'Review', 'Old']);
		expect(button('Move Mine up')).toBeDisabled();
		expect(button('Move Old down')).toBeDisabled();
		expect(button('Move Review up')).toBeEnabled();
	});

	it('moves a view up and down', async () => {
		const s = await store();
		render(ManageViews, { store: s, open: true });
		await userEvent.click(button('Move Old up'));
		expect(api.views.reorder).toHaveBeenLastCalledWith('merge_requests', ['a', 'c', 'b']);
		await userEvent.click(button('Move Mine down'));
		expect(api.views.reorder).toHaveBeenLastCalledWith('merge_requests', ['c', 'a', 'b']);
		expect(names()).toEqual(['Old', 'Mine', 'Review']);
	});

	it('moves from the keyboard', async () => {
		render(ManageViews, { store: await store(), open: true });
		// The sheet puts focus on its first field once open.
		await waitFor(() => expect(field('Mine')).toHaveFocus());
		field('Review').focus();
		await userEvent.tab();
		await userEvent.tab();
		expect(button('Move Review down')).toHaveFocus();
		await userEvent.keyboard('{Enter}');
		expect(api.views.reorder).toHaveBeenCalledWith('merge_requests', ['a', 'c', 'b']);
	});

	it('shows a refused move, the order back as it was', async () => {
		const s = await store();
		vi.mocked(api.views.reorder).mockRejectedValue(new Error('stale order'));
		render(ManageViews, { store: s, open: true });
		await userEvent.click(button('Move Review up'));
		expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t reorder your views');
		expect(screen.getByText('stale order')).toBeInTheDocument();
		expect(names()).toEqual(['Mine', 'Review', 'Old']);
	});

	it('renames a view on Enter, keeping its filters', async () => {
		const s = await store();
		vi.mocked(api.views.update).mockResolvedValue(aView('b', 'To review'));
		render(ManageViews, { store: s, open: true });
		// The sheet focuses its first field once open; leaving this one then
		// would commit it.
		await waitFor(() => expect(field('Mine')).toHaveFocus());
		await userEvent.clear(field('Review'));
		await userEvent.type(field('Review'), ' To review {Enter}');
		expect(api.views.update).toHaveBeenCalledWith('b', {
			name: 'To review',
			filters: { mrs: { draft: 'no' } }
		});
		expect(s.views[1].name).toBe('To review');
	});

	it('renames a view when its field is left', async () => {
		vi.mocked(api.views.update).mockResolvedValue(aView('c', 'Older'));
		render(ManageViews, { store: await store(), open: true });
		await userEvent.type(field('Old'), 'er');
		await userEvent.tab();
		expect(api.views.update).toHaveBeenCalledWith('c', expect.objectContaining({ name: 'Older' }));
	});

	it('saves nothing for a name left as it was', async () => {
		render(ManageViews, { store: await store(), open: true });
		await userEvent.type(field('Mine'), ' {Enter}');
		expect(api.views.update).not.toHaveBeenCalled();
	});

	it('puts back a blank name, and a name the engine refused', async () => {
		vi.mocked(api.views.update).mockRejectedValue(new Error('name taken'));
		render(ManageViews, { store: await store(), open: true });
		const mine = field('Mine');
		await userEvent.clear(mine);
		await userEvent.tab();
		expect(mine).toHaveValue('Mine');
		expect(api.views.update).not.toHaveBeenCalled();

		await userEvent.clear(mine);
		await userEvent.type(mine, 'Old{Enter}');
		expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t save the view');
		expect(mine).toHaveValue('Mine');
	});

	it('deletes a view once confirmed', async () => {
		const s = await store();
		const ondeleted = vi.fn();
		vi.mocked(confirmDialog).mockResolvedValue(true);
		vi.mocked(api.views.remove).mockResolvedValue(undefined);
		render(ManageViews, { store: s, open: true, ondeleted });
		await userEvent.click(button('Delete Review'));
		expect(vi.mocked(confirmDialog).mock.calls[0][0].body).toContain('<b>Review</b>');
		expect(api.views.remove).toHaveBeenCalledWith('b');
		expect(ondeleted).toHaveBeenCalledWith('b');
		expect(toast).toHaveBeenCalledWith('Deleted “Review”', { tone: 'ok' });
		expect(names()).toEqual(['Mine', 'Old']);
	});

	it('keeps a view whose delete is not confirmed, or refused', async () => {
		const ondeleted = vi.fn();
		render(ManageViews, { store: await store(), open: true, ondeleted });
		vi.mocked(confirmDialog).mockResolvedValue(false);
		await userEvent.click(button('Delete Old'));
		expect(api.views.remove).not.toHaveBeenCalled();

		vi.mocked(confirmDialog).mockResolvedValue(true);
		vi.mocked(api.views.remove).mockRejectedValue(new Error('no'));
		await userEvent.click(button('Delete Old'));
		expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t delete the view');
		expect(names()).toEqual(['Mine', 'Review', 'Old']);
		expect(ondeleted).not.toHaveBeenCalled();
	});

	it('says how to make a view when there is none', async () => {
		render(ManageViews, { store: await store([]), open: true });
		expect(
			screen.getByText('No saved views yet. Set filters on All, then save them as a view.')
		).toBeInTheDocument();
	});

	it('closes from its close button', async () => {
		render(ManageViews, { store: await store(), open: true });
		await userEvent.click(button('Close'));
		await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
	});

	it('rises from the bottom on a phone, its buttons finger-sized', async () => {
		asPhone();
		render(ManageViews, { store: await store(), open: true });
		expect(screen.getByRole('dialog')).toHaveClass('bottom');
		// .btn-icon is min-height and min-width var(--hit) under a finger.
		for (const name of ['Move Review up', 'Move Review down', 'Delete Review', 'Close'])
			expect(button(name)).toHaveClass('btn-icon');
	});
});
