import { beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { api } from '$lib/api';
import type { View } from '$lib/domain/view';
import { deferred } from '$test/helpers';
import { ActiveView } from './activeView.svelte';

vi.mock('$lib/api', () => ({
	api: {
		views: { list: vi.fn(), create: vi.fn(), update: vi.fn(), reorder: vi.fn(), remove: vi.fn() }
	}
}));

const aView = (id: string): View => ({
	id,
	kind: 'tickets',
	name: id.toUpperCase(),
	position: 0,
	filters: { text: id }
});

let id = '';
const href = (v?: string) => `/x${v ? `?view=${v}` : ''}`;
const active = () => new ActiveView('tickets', () => id, href);

beforeEach(() => {
	vi.resetAllMocks();
	id = '';
});

describe('ActiveView', () => {
	it('reads the views of its kind and the one in the URL', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('a'), aView('b')]);
		const a = active();
		expect(a.store.kind).toBe('tickets');
		id = 'b';
		await a.store.load();
		expect(api.views.list).toHaveBeenCalledWith('tickets');
		expect(a.id).toBe('b');
		expect(a.view?.name).toBe('B');
		expect([a.pending, a.failed, a.gone]).toEqual([false, false, false]);
		id = '';
		expect(a.view).toBeUndefined();
	});

	it('waits on a linked view while the views are read; All does not', async () => {
		const read = deferred<View[]>();
		vi.mocked(api.views.list).mockReturnValue(read.promise);
		const a = active();
		const loading = a.store.load();
		expect(a.pending).toBe(false);
		id = 'a';
		expect(a.pending).toBe(true);
		read.resolve([aView('a')]);
		await loading;
		expect(a.pending).toBe(false);
	});

	it('fails a linked view the views cannot be read for, until a retry reads it', async () => {
		vi.mocked(api.views.list).mockRejectedValue(new Error('down'));
		id = 'a';
		const a = active();
		await a.store.load();
		expect([a.pending, a.failed, a.gone]).toEqual([false, true, false]);
		vi.mocked(api.views.list).mockResolvedValue([aView('a')]);
		await a.store.load();
		expect(a.failed).toBe(false);
		expect(a.view?.id).toBe('a');
	});

	it('lists a view saved since a failed read, the failure notwithstanding', async () => {
		vi.mocked(api.views.list).mockRejectedValue(new Error('down'));
		const a = active();
		await a.store.load();
		vi.mocked(api.views.create).mockResolvedValue(aView('n'));
		await a.store.create('N', {});
		id = 'n';
		expect(a.store.error).toBe('down');
		expect(a.failed).toBe(false);
		expect(a.view?.id).toBe('n');
	});

	it('says a view that is not there is gone, never one on All', async () => {
		vi.mocked(api.views.list).mockResolvedValue([aView('a')]);
		const a = active();
		await a.store.load();
		expect(a.gone).toBe(false);
		id = 'zz';
		expect([a.pending, a.failed, a.gone]).toEqual([false, false, true]);
	});

	it('opens the sheet on a view, or on a new one from what the page filters on', () => {
		const a = active();
		const v = aView('a');
		a.openSheet(v, { text: 'ignored' });
		expect([a.sheetOpen, a.editing, a.startFrom, a.fresh]).toEqual([true, v, { text: 'a' }, false]);
		a.sheetOpen = false;
		a.openSheet(undefined, { workshop: 'p1' });
		expect([a.sheetOpen, a.editing, a.startFrom, a.fresh]).toEqual([
			true,
			undefined,
			{ workshop: 'p1' },
			false
		]);
		a.openSheet();
		expect(a.startFrom).toEqual({});
	});

	it('opens a New view, whatever it starts from, until the sheet opens otherwise', () => {
		const a = active();
		a.openSheet(aView('a'));
		a.openNew({ workshop: 'p1' });
		expect([a.sheetOpen, a.editing, a.startFrom, a.fresh]).toEqual([
			true,
			undefined,
			{ workshop: 'p1' },
			true
		]);
		a.openNew();
		expect(a.startFrom).toEqual({});
		a.openSheet(undefined, { text: 'x' });
		expect(a.fresh).toBe(false);
	});
	it('goes to a view saved, in place', () => {
		active().onsaved(aView('n'));
		expect(goto).toHaveBeenCalledWith('/x?view=n', {
			replaceState: true,
			keepFocus: true,
			noScroll: true
		});
	});

	it('goes back to All when the view listed on is deleted, not another', () => {
		id = 'a';
		const a = active();
		a.ondeleted('b');
		expect(goto).not.toHaveBeenCalled();
		a.ondeleted('a');
		expect(goto).toHaveBeenCalledWith('/x', expect.objectContaining({ replaceState: true }));
	});
});
