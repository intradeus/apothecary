import { describe, expect, it, vi } from 'vitest';
import { deferred } from '$test/helpers';
import { archiveAll } from './archiveAll';

const ids = (n: number) => Array.from({ length: n }, (_, i) => `r${i}`);

describe('archiveAll', () => {
	it('archives each run once', async () => {
		const archive = vi.fn().mockResolvedValue(undefined);
		const got = await archiveAll(ids(6), archive);
		expect(archive.mock.calls.map(([id]) => id)).toEqual(ids(6));
		expect(got).toEqual({ archived: ids(6), failed: [] });
	});

	it('keeps at most the limit in flight, starting the next as one ends', async () => {
		const pending = ids(10).map(() => deferred());
		let inFlight = 0;
		let most = 0;
		const archive = vi.fn(async (id: string) => {
			most = Math.max(most, ++inFlight);
			await pending[Number(id.slice(1))].promise;
			inFlight--;
		});
		const done = archiveAll(ids(10), archive);
		await vi.waitFor(() => expect(archive).toHaveBeenCalledTimes(4));

		pending[0].resolve();
		await vi.waitFor(() => expect(archive).toHaveBeenCalledTimes(5));
		for (const p of pending) p.resolve();
		await done;
		expect(most).toBe(4);
		expect(archive).toHaveBeenCalledTimes(10);
	});

	it('takes another limit', async () => {
		const gate = deferred();
		const archive = vi.fn(() => gate.promise);
		const done = archiveAll(ids(5), archive, 2);
		await vi.waitFor(() => expect(archive).toHaveBeenCalledTimes(2));
		gate.resolve();
		await done;
		expect(archive).toHaveBeenCalledTimes(5);
	});

	it('goes on past a failure, and says which failed and why', async () => {
		const archive = vi.fn(async (id: string) => {
			if (id === 'r1') throw new Error('run r1 is still active');
			if (id === 'r3') throw 'forbidden';
		});
		const got = await archiveAll(ids(5), archive);
		expect(archive).toHaveBeenCalledTimes(5);
		expect(got.archived).toEqual(['r0', 'r2', 'r4']);
		expect(got.failed).toEqual([
			{ id: 'r1', error: 'run r1 is still active' },
			{ id: 'r3', error: 'forbidden' }
		]);
	});

	it('is done at once with nothing to archive', async () => {
		const archive = vi.fn();
		await expect(archiveAll([], archive)).resolves.toEqual({ archived: [], failed: [] });
		expect(archive).not.toHaveBeenCalled();
	});
});
