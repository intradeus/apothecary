import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { SnapshotPage, SnapshotRow } from '$lib/domain';
import { aSnapshotRow } from '$test/fixtures';
import { deferred } from '$test/helpers';
import { SnapshotPages } from './snapshotPages.svelte';

vi.mock('$lib/api', () => ({ api: { files: { snapshots: vi.fn() } } }));

const snapshots = vi.mocked(api.files.snapshots);
const page = (rows: SnapshotRow[], next = ''): SnapshotPage => ({ snapshots: rows, next });
const ids = (p: SnapshotPages) => p.rows.map((r) => r.id);

beforeEach(() => {
	snapshots.mockReset();
});

describe('SnapshotPages', () => {
	describe('the first page', () => {
		it('loads the query, then says it is done', async () => {
			snapshots.mockResolvedValue(page([aSnapshotRow()], 'c2'));
			const p = new SnapshotPages();
			expect(p.loading).toBe(true);
			await p.first({ q: 'x' });
			expect(snapshots).toHaveBeenCalledWith({ q: 'x' });
			expect(p.loading).toBe(false);
			expect(ids(p)).toEqual(['snap-1']);
			expect(p.next).toBe('c2');
		});

		it('keeps a failure, and lists the same query again on a retry', async () => {
			snapshots
				.mockRejectedValueOnce(new Error('boom'))
				.mockResolvedValueOnce(page([aSnapshotRow()]));
			const p = new SnapshotPages();
			await p.first({ q: 'x' });
			expect(p.error).toBe('boom');
			expect(p.loading).toBe(false);
			await p.first();
			expect(snapshots).toHaveBeenLastCalledWith({ q: 'x' });
			expect(p.error).toBe('');
			expect(ids(p)).toEqual(['snap-1']);
		});

		it('drops a page, or a failure, that lands for an older query', async () => {
			const old = deferred<SnapshotPage>();
			const oldFail = deferred<SnapshotPage>();
			snapshots
				.mockReturnValueOnce(old.promise)
				.mockReturnValueOnce(oldFail.promise)
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'new' })]));
			const p = new SnapshotPages();
			const a = p.first({ q: 'old' });
			const b = p.first({ q: 'older' });
			await p.first({ q: 'new' });
			old.resolve(page([aSnapshotRow({ id: 'stale' })]));
			oldFail.reject(new Error('late'));
			await a;
			await b;
			expect(ids(p)).toEqual(['new']);
			expect(p.error).toBe('');
			expect(p.loading).toBe(false);
		});
	});

	describe('the next pages', () => {
		it('appends the next page with the cursor, until the last', async () => {
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'snap-2' })], ''));
			const p = new SnapshotPages();
			await p.first({ q: 'x' });
			expect(await p.loadMore()).toBe(true);
			expect(snapshots).toHaveBeenLastCalledWith({ q: 'x', cursor: 'c2' });
			expect(ids(p)).toEqual(['snap-1', 'snap-2']);
			expect(await p.loadMore()).toBe(false);
			expect(snapshots).toHaveBeenCalledTimes(2);
		});

		it('loads one page at a time', async () => {
			const more = deferred<SnapshotPage>();
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockReturnValueOnce(more.promise);
			const p = new SnapshotPages();
			await p.first();
			const a = p.loadMore();
			const b = p.loadMore();
			expect(p.more).toBe(true);
			more.resolve(page([aSnapshotRow({ id: 'snap-2' })], ''));
			expect(await a).toBe(true);
			expect(await b).toBe(true);
			expect(p.more).toBe(false);
			expect(snapshots).toHaveBeenCalledTimes(2);
		});

		it('says nothing more while the first page loads', async () => {
			snapshots.mockReturnValue(new Promise(() => {}));
			const p = new SnapshotPages();
			void p.first();
			expect(await p.loadMore()).toBe(false);
		});

		it('keeps a failed page, and loads it again', async () => {
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockRejectedValueOnce(new Error('boom'))
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'snap-2' })], ''));
			const p = new SnapshotPages();
			await p.first();
			expect(await p.loadMore()).toBe(false);
			expect(p.moreError).toBe('boom');
			expect(await p.loadMore()).toBe(true);
			expect(p.moreError).toBe('');
			expect(ids(p)).toEqual(['snap-1', 'snap-2']);
		});

		it('drops a page, or its failure, that lands after the list started again', async () => {
			const late = deferred<SnapshotPage>();
			const lateFail = deferred<SnapshotPage>();
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockReturnValueOnce(late.promise)
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'other' })], 'c3'))
				.mockReturnValueOnce(lateFail.promise)
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'third' })], ''));
			const p = new SnapshotPages();
			await p.first();
			const a = p.loadMore();
			await p.first({ q: 'other' });
			late.resolve(page([aSnapshotRow({ id: 'stale' })], ''));
			expect(await a).toBe(false);
			expect(ids(p)).toEqual(['other']);

			const b = p.loadMore();
			await p.first({ q: 'third' });
			lateFail.reject(new Error('late'));
			expect(await b).toBe(false);
			expect(p.moreError).toBe('');
			expect(ids(p)).toEqual(['third']);
		});

		it('fetches its own next page while an older list’s page is still in flight', async () => {
			const stale = deferred<SnapshotPage>();
			const fresh = deferred<SnapshotPage>();
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockReturnValueOnce(stale.promise)
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'new-1' })], 'n2'))
				.mockReturnValueOnce(fresh.promise);
			const p = new SnapshotPages();
			await p.first();
			const a = p.loadMore();
			await p.first({ q: 'other' });
			const b = p.loadMore();
			expect(b).not.toBe(a);
			expect(snapshots).toHaveBeenLastCalledWith({ q: 'other', cursor: 'n2' });

			// The older page lands first: dropped, and this list's still loads.
			stale.resolve(page([aSnapshotRow({ id: 'stale' })], ''));
			expect(await a).toBe(false);
			expect(p.more).toBe(true);

			fresh.resolve(page([aSnapshotRow({ id: 'new-2' })], ''));
			expect(await b).toBe(true);
			expect(ids(p)).toEqual(['new-1', 'new-2']);
			expect(p.more).toBe(false);
		});

		it('drops an older list’s page that lands after this list’s', async () => {
			const stale = deferred<SnapshotPage>();
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockReturnValueOnce(stale.promise)
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'new-1' })], 'n2'))
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'new-2' })], 'n3'));
			const p = new SnapshotPages();
			await p.first();
			const a = p.loadMore();
			await p.first({ q: 'other' });
			expect(await p.loadMore()).toBe(true);
			stale.resolve(page([aSnapshotRow({ id: 'stale' })], ''));
			expect(await a).toBe(false);
			expect(ids(p)).toEqual(['new-1', 'new-2']);
			expect(p.more).toBe(false);
			expect(p.next).toBe('n3');
		});
	});
});
