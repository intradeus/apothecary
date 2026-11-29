import { describe, expect, it } from 'vitest';
import type { SnapshotQuery } from '$lib/domain';
import { defaultOrder, fromParams, toParams } from './query';

const params = (s: string) => new URLSearchParams(s);

describe('toParams / fromParams', () => {
	it('round-trips every filter and the sort', () => {
		const q: SnapshotQuery = {
			project: 'p1',
			run: 'r1',
			ticket: 't1',
			flow: 'build',
			stage: 'plan',
			kind: ['output', 'log'],
			type: ['verdict', 'unknown'],
			ext: ['md', 'pdf'],
			mime: 'image/',
			q: 'readme',
			from: '2026-11-01',
			to: '2026-11-29',
			sort: 'size',
			order: 'desc'
		};
		const p = toParams(q);
		expect(p.get('kind')).toBe('output,log');
		expect(p.get('ext')).toBe('md,pdf');
		expect(fromParams(params(p.toString()))).toEqual(q);
	});

	it('leaves the defaults out, so a clean library keeps a clean URL', () => {
		expect(toParams({}).toString()).toBe('');
		expect(toParams({ kind: ['output'], sort: 'created_at', order: 'desc' }).toString()).toBe('');
		expect(toParams({ kind: [], type: [], ext: [], q: '' }).toString()).toBe('');
		expect(toParams({ sort: 'filename', order: 'asc' }).toString()).toBe('sort=filename');
		expect(toParams({ order: 'asc' }).toString()).toBe('order=asc');
		expect(toParams({ kind: ['log'] }).toString()).toBe('kind=log');
	});

	it('never writes the page', () => {
		expect(toParams({ cursor: 'c1', limit: 5 }).toString()).toBe('');
		expect(fromParams(params('cursor=c1&limit=5'))).toEqual({});
	});

	it('omits the fields asked to', () => {
		expect(toParams({ project: 'p1', q: 'x' }, { omit: ['project'] }).toString()).toBe('q=x');
	});

	it('drops what the server would refuse', () => {
		expect(
			fromParams(
				params('sort=colour&order=sideways&kind=output,bogus&from=yesterday&to=2026-1-1&type=,')
			)
		).toEqual({ kind: ['output'] });
		expect(fromParams(params('kind=bogus'))).toEqual({});
	});

	it('trims list entries', () => {
		expect(fromParams(params('ext= md , pdf'))).toEqual({ ext: ['md', 'pdf'] });
	});
});

describe('defaultOrder', () => {
	it('runs dates newest first and everything else ascending', () => {
		expect(defaultOrder()).toBe('desc');
		expect(defaultOrder('created_at')).toBe('desc');
		expect(defaultOrder('filename')).toBe('asc');
		expect(defaultOrder('run')).toBe('asc');
	});
});
