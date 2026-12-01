import { describe, expect, it } from 'vitest';
import {
	CACHE_PRESETS,
	cacheFolderIssues,
	cacheFoldersToSave,
	hitRate,
	presetAdded,
	summarizeCaches,
	withPreset,
	type FolderCache
} from './cacheFolders';

const row = (name: string, path = '~/.npm', maxSize = '') => ({ name, path, maxSize });
const preset = (id: string) => CACHE_PRESETS.find((p) => p.id === id)!;

describe('cacheFolders', () => {
	it('adds a preset once, keeping the rows already named', () => {
		const go = preset('go');
		const rows = withPreset([row('go-mod', '~/elsewhere')], go);
		expect(rows).toEqual([
			row('go-mod', '~/elsewhere'),
			{ name: 'go-build', path: '~/.cache/go-build', maxSize: '' }
		]);
		expect(presetAdded(rows, go)).toBe(true);
		expect(presetAdded([row('go-mod')], go)).toBe(false);
		expect(withPreset(rows, go)).toEqual(rows);
	});

	it('says what the engine would refuse, row by row', () => {
		expect(
			cacheFolderIssues([
				row('npm'),
				row('', '', ''),
				row('Npm'),
				row('npm', '~/.yarn'),
				row('a', ''),
				row('b', '~'),
				row('c', '~/'),
				row('d', '/'),
				row('e', '~/a/../b'),
				row('f', '~/.cache', 'lots'),
				row('g', '.turbo', ' 4 GiB '),
				row('h', '/opt/x', '500mb')
			])
		).toEqual([
			undefined,
			undefined,
			'name',
			'duplicate',
			'path',
			'path',
			'path',
			'path',
			'path',
			'size',
			undefined,
			undefined
		]);
	});

	it('saves the rows trimmed, without the unfinished ones', () => {
		expect(cacheFoldersToSave([row(' npm ', ' ~/.npm ', ' 1GiB '), row('', ' ', '')])).toEqual([
			row('npm', '~/.npm', '1GiB')
		]);
	});

	it('folds the gateway’s caches into one line per name', () => {
		const kept = (c: Partial<FolderCache>): FolderCache => ({
			name: 'npm',
			arch: 'amd64',
			version: 'v',
			bytes: 10,
			unpacked: 100,
			files: 5,
			savedAt: '2026-12-01T00:00:00Z',
			hits: 1,
			...c
		});
		const got = summarizeCaches([row('npm'), row('turbo', '.turbo')], {
			available: true,
			bytes: 30,
			misses: { npm: 1, turbo: 4 },
			caches: [
				kept({ commit: 'old', run: 'r0', usedAt: '2026-12-02T00:00:00Z' }),
				kept({
					arch: 'arm64',
					bytes: 20,
					unpacked: 120,
					files: 6,
					hits: 2,
					savedAt: '2026-12-03T00:00:00Z',
					commit: 'new',
					run: 'r1'
				}),
				kept({ name: 'gone', savedAt: '' })
			]
		});
		expect(got).toEqual([
			{
				name: 'npm',
				path: '~/.npm',
				saved: true,
				bytes: 30,
				unpacked: 120,
				files: 6,
				hits: 3,
				misses: 1,
				arches: ['amd64', 'arm64'],
				commit: 'new',
				run: 'r1',
				savedAt: '2026-12-03T00:00:00Z',
				usedAt: '2026-12-02T00:00:00Z'
			},
			{
				name: 'turbo',
				path: '.turbo',
				saved: false,
				bytes: 0,
				unpacked: 0,
				files: 0,
				hits: 0,
				misses: 4,
				arches: []
			},
			expect.objectContaining({ name: 'gone', path: '', saved: true, misses: 0 })
		]);
		expect(hitRate(got[0])).toBe(0.75);
		expect(hitRate({ ...got[1], misses: 0 })).toBeNull();
		expect(summarizeCaches([row('npm')], null)[0]).toMatchObject({ saved: false, misses: 0 });
	});
});
