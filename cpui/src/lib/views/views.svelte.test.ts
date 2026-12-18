import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { View } from '$lib/domain/view';
import { deferred } from '$test/helpers';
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

const aView = (id: string, over: Partial<View> = {}): View => ({
	id,
	kind: 'tickets',
	name: id.toUpperCase(),
	position: 0,
	filters: {},
	...over
});

const ids = (s: ViewStore) => s.views.map((v) => v.id);

async function loaded(views = [aView('a'), aView('b'), aView('c')]) {
	vi.mocked(api.views.list).mockResolvedValue(views);
	const s = new ViewStore('tickets');
	await s.load();
	return s;
}

beforeEach(() => vi.resetAllMocks());

describe('ViewStore', () => {
	it('loads the person’s views of its kind', async () => {
		const s = new ViewStore('merge_requests');
		expect(s.loaded).toBe(false);
		vi.mocked(api.views.list).mockResolvedValue([aView('a', { kind: 'merge_requests' })]);
		await s.load();
		expect(api.views.list).toHaveBeenCalledWith('merge_requests');
		expect(ids(s)).toEqual(['a']);
		expect(s.loaded).toBe(true);
		expect(s.error).toBe('');
	});

	it('keeps why a load failed, and is loaded all the same, until a retry answers', async () => {
		vi.mocked(api.views.list).mockRejectedValue(new Error('down'));
		const s = new ViewStore('tickets');
		await s.load();
		expect(s.error).toBe('down');
		expect(s.loaded).toBe(true);
		const retry = deferred<View[]>();
		vi.mocked(api.views.list).mockReturnValue(retry.promise);
		const done = s.load();
		expect(s.error).toBe('down');
		retry.resolve([aView('a')]);
		await done;
		expect(s.error).toBe('');
	});

	it('finds a view by id, and nothing for none or an unknown one', async () => {
		const s = await loaded();
		expect(s.byId('b')?.name).toBe('B');
		expect(s.byId('zz')).toBeUndefined();
		expect(s.byId('')).toBeUndefined();
		expect(s.byId()).toBeUndefined();
	});

	it('creates a view of its kind, last', async () => {
		const s = await loaded();
		vi.mocked(api.views.create).mockResolvedValue(aView('d', { name: 'Mine' }));
		const v = await s.create('Mine', { done: 'open' });
		expect(api.views.create).toHaveBeenCalledWith({
			kind: 'tickets',
			name: 'Mine',
			filters: { done: 'open' }
		});
		expect(v.id).toBe('d');
		expect(ids(s)).toEqual(['a', 'b', 'c', 'd']);
	});

	it('adds nothing when the engine refuses a create', async () => {
		const s = await loaded();
		vi.mocked(api.views.create).mockRejectedValue(new Error('taken'));
		await expect(s.create('A', {})).rejects.toThrow('taken');
		expect(ids(s)).toEqual(['a', 'b', 'c']);
	});

	it('keeps a view created while the list is being read, the list sent first', async () => {
		const list = deferred<View[]>();
		vi.mocked(api.views.list).mockReturnValue(list.promise);
		vi.mocked(api.views.create).mockResolvedValue(aView('d'));
		const s = new ViewStore('tickets');
		const load = s.load();
		const made = s.create('D', {});
		await Promise.resolve();
		expect(api.views.create).not.toHaveBeenCalled();
		list.resolve([aView('a')]);
		await load;
		expect(s.loaded).toBe(true);
		expect((await made).id).toBe('d');
		expect(ids(s)).toEqual(['a', 'd']);
		// What the engine saved holds it too: a refused delete goes back to it.
		vi.mocked(api.views.remove).mockRejectedValue(new Error('no'));
		await expect(s.remove('d')).rejects.toThrow('no');
		expect(ids(s)).toEqual(['a', 'd']);
	});

	it('replaces a view with what the engine saved', async () => {
		const s = await loaded();
		vi.mocked(api.views.update).mockResolvedValue(aView('b', { name: 'Bee' }));
		await s.update('b', ' Bee ', { text: 'x' });
		expect(api.views.update).toHaveBeenCalledWith('b', { name: ' Bee ', filters: { text: 'x' } });
		expect(s.views.map((v) => v.name)).toEqual(['A', 'Bee', 'C']);
	});

	it('shows a new order at once, then the engine’s', async () => {
		const s = await loaded();
		const d = deferred<View[]>();
		vi.mocked(api.views.reorder).mockReturnValue(d.promise);
		const p = s.reorder(['c', 'a', 'b']);
		expect(ids(s)).toEqual(['c', 'a', 'b']);
		expect(api.views.reorder).toHaveBeenCalledWith('tickets', ['c', 'a', 'b']);
		d.resolve([aView('c', { position: 0 }), aView('a', { position: 1 }), aView('b')]);
		await p;
		expect(s.views[1].position).toBe(1);
	});

	it('puts the order back when the engine refuses it', async () => {
		const s = await loaded();
		const d = deferred<View[]>();
		vi.mocked(api.views.reorder).mockReturnValue(d.promise);
		const p = s.reorder(['b', 'a', 'c']);
		expect(ids(s)).toEqual(['b', 'a', 'c']);
		d.reject(new Error('stale'));
		await expect(p).rejects.toThrow('stale');
		expect(ids(s)).toEqual(['a', 'b', 'c']);
	});

	it('moves a view one place up or down', async () => {
		const s = await loaded();
		vi.mocked(api.views.reorder).mockImplementation(async (_kind, order) =>
			order.map((id) => aView(id))
		);
		await s.move('c', -1);
		expect(api.views.reorder).toHaveBeenLastCalledWith('tickets', ['a', 'c', 'b']);
		await s.move('a', 1);
		expect(api.views.reorder).toHaveBeenLastCalledWith('tickets', ['c', 'a', 'b']);
		expect(ids(s)).toEqual(['c', 'a', 'b']);
	});

	it('sends a second move once the first has answered, and ends at the last order', async () => {
		const s = await loaded();
		const first = deferred<View[]>();
		const second = deferred<View[]>();
		vi.mocked(api.views.reorder)
			.mockReturnValueOnce(first.promise)
			.mockReturnValueOnce(second.promise);
		const one = s.move('a', 1);
		const two = s.move('a', 1);
		expect(ids(s)).toEqual(['b', 'c', 'a']);
		expect(api.views.reorder).toHaveBeenCalledTimes(1);
		expect(api.views.reorder).toHaveBeenLastCalledWith('tickets', ['b', 'a', 'c']);
		first.resolve([aView('b'), aView('a'), aView('c')]);
		await one;
		expect(ids(s)).toEqual(['b', 'c', 'a']);
		await vi.waitFor(() =>
			expect(api.views.reorder).toHaveBeenLastCalledWith('tickets', ['b', 'c', 'a'])
		);
		second.resolve([aView('b'), aView('c'), aView('a')]);
		await two;
		expect(ids(s)).toEqual(['b', 'c', 'a']);
	});

	it('keeps a later order the engine saved when an earlier one is refused', async () => {
		const s = await loaded();
		const first = deferred<View[]>();
		const second = deferred<View[]>();
		vi.mocked(api.views.reorder)
			.mockReturnValueOnce(first.promise)
			.mockReturnValueOnce(second.promise);
		const one = s.move('a', 1);
		const two = s.move('a', 1);
		first.reject(new Error('stale'));
		await expect(one).rejects.toThrow('stale');
		expect(ids(s)).toEqual(['b', 'c', 'a']);
		second.resolve([aView('b'), aView('c'), aView('a')]);
		await two;
		expect(ids(s)).toEqual(['b', 'c', 'a']);
	});

	it('goes back to the last saved order when a later move is refused', async () => {
		const s = await loaded();
		const first = deferred<View[]>();
		const second = deferred<View[]>();
		vi.mocked(api.views.reorder)
			.mockReturnValueOnce(first.promise)
			.mockReturnValueOnce(second.promise);
		const one = s.move('a', 1);
		const two = s.move('a', 1);
		first.resolve([aView('b'), aView('a'), aView('c')]);
		await one;
		second.reject(new Error('stale'));
		await expect(two).rejects.toThrow('stale');
		expect(ids(s)).toEqual(['b', 'a', 'c']);
	});

	it('goes back to the order it had when every move is refused', async () => {
		const s = await loaded();
		vi.mocked(api.views.reorder).mockRejectedValue(new Error('stale'));
		const one = s.move('a', 1);
		const two = s.move('a', 1);
		await expect(one).rejects.toThrow('stale');
		await expect(two).rejects.toThrow('stale');
		expect(ids(s)).toEqual(['a', 'b', 'c']);
	});

	it('moves nothing past either end, nor a view it does not have', async () => {
		const s = await loaded();
		await s.move('a', -1);
		await s.move('c', 1);
		await s.move('zz', 1);
		expect(api.views.reorder).not.toHaveBeenCalled();
	});

	it('drops a deleted view at once', async () => {
		const s = await loaded();
		const d = deferred();
		vi.mocked(api.views.remove).mockReturnValue(d.promise);
		const p = s.remove('b');
		expect(ids(s)).toEqual(['a', 'c']);
		expect(api.views.remove).toHaveBeenCalledWith('b');
		d.resolve();
		await p;
		expect(ids(s)).toEqual(['a', 'c']);
	});

	it('puts a view back when the engine refuses its delete', async () => {
		const s = await loaded();
		vi.mocked(api.views.remove).mockRejectedValue(new Error('nope'));
		await expect(s.remove('b')).rejects.toThrow('nope');
		expect(ids(s)).toEqual(['a', 'b', 'c']);
	});
});
