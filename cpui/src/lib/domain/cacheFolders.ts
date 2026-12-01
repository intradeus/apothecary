// A workshop's cached folders: rows `name:path`, like a named Docker volume.
// The name keys the cache on the project's gateway; the path is where the
// folder appears in the workspace (~/… the user's home, /… absolute,
// anything else inside the checkout, which git must ignore). Each run
// restores them before its setup; a clean run saves them after it. The
// engine refuses what it must (internal/workspace/cachefolder); these checks
// catch what a person types wrong before a save.

/** One cached folder as the workshop stores it. maxSize '' is 4GiB. */
export interface CacheFolderConfig {
	name: string;
	path: string;
	maxSize: string;
}

/** One preset: rows a common tool's cache takes, which the user confirms. */
export interface CachePreset {
	id: string;
	label: string;
	rows: { name: string; path: string }[];
}

export const CACHE_PRESETS: readonly CachePreset[] = [
	{ id: 'pnpm', label: 'pnpm', rows: [{ name: 'pnpm-store', path: '~/.local/share/pnpm/store' }] },
	{ id: 'npm', label: 'npm', rows: [{ name: 'npm', path: '~/.npm' }] },
	{ id: 'yarn', label: 'Yarn', rows: [{ name: 'yarn', path: '~/.cache/yarn' }] },
	{
		id: 'go',
		label: 'Go',
		rows: [
			{ name: 'go-mod', path: '~/go/pkg/mod' },
			{ name: 'go-build', path: '~/.cache/go-build' }
		]
	},
	{
		id: 'cargo',
		label: 'Cargo',
		rows: [
			{ name: 'cargo-registry', path: '~/.cargo/registry' },
			{ name: 'cargo-git', path: '~/.cargo/git' }
		]
	},
	{ id: 'pip', label: 'pip', rows: [{ name: 'pip', path: '~/.cache/pip' }] },
	{ id: 'uv', label: 'uv', rows: [{ name: 'uv', path: '~/.cache/uv' }] },
	{ id: 'gradle', label: 'Gradle', rows: [{ name: 'gradle', path: '~/.gradle/caches' }] },
	{ id: 'mise', label: 'mise', rows: [{ name: 'mise', path: '~/.local/share/mise' }] }
];

/** Why a row would be refused, as far as the browser can tell. */
export type CacheFolderIssue = 'name' | 'duplicate' | 'path' | 'size';

const NAME = /^[a-z0-9][a-z0-9-]{0,62}$/;
const SIZE = /^\d+\s*([kmgt]i?)?b?$/i;

/** The rows with a preset's added, the ones already named left as they are. */
export function withPreset(rows: CacheFolderConfig[], preset: CachePreset): CacheFolderConfig[] {
	const names = new Set(rows.map((r) => r.name.trim()));
	const added = preset.rows
		.filter((r) => !names.has(r.name))
		.map((r) => ({ name: r.name, path: r.path, maxSize: '' }));
	return [...rows, ...added];
}

/** A preset every row of which the list already names. */
export function presetAdded(rows: CacheFolderConfig[], preset: CachePreset): boolean {
	const names = new Set(rows.map((r) => r.name.trim()));
	return preset.rows.every((r) => names.has(r.name));
}

/** Each row's issue (undefined when it is fine), in row order. A row with
 *  nothing typed is an unfinished one and never an issue. */
export function cacheFolderIssues(rows: CacheFolderConfig[]): (CacheFolderIssue | undefined)[] {
	const seen = new Set<string>();
	return rows.map((r) => {
		const name = r.name.trim();
		const path = r.path.trim();
		const size = r.maxSize.trim();
		if (!name && !path && !size) return undefined;
		if (!NAME.test(name)) return 'name';
		if (seen.has(name)) return 'duplicate';
		seen.add(name);
		if (!path || path === '~' || path === '~/' || path === '/' || path.split('/').includes('..'))
			return 'path';
		if (size && !SIZE.test(size)) return 'size';
		return undefined;
	});
}

/** The list a save sends: fields trimmed, unfinished rows dropped. */
export function cacheFoldersToSave(rows: CacheFolderConfig[]): CacheFolderConfig[] {
	return rows
		.map((r) => ({ name: r.name.trim(), path: r.path.trim(), maxSize: r.maxSize.trim() }))
		.filter((r) => r.name || r.path || r.maxSize);
}

/** One cache as the project's gateway keeps it, for one architecture. */
export interface FolderCache {
	name: string;
	arch: string;
	version: string;
	bytes: number;
	unpacked: number;
	files: number;
	commit?: string;
	run?: string;
	savedAt: string;
	usedAt?: string;
	hits: number;
}

/** What the project's gateway keeps of its cached folders. available false:
 *  no gateway to ask yet (the workshop never ran). */
export interface FolderCaches {
	available: boolean;
	bytes: number;
	caches: FolderCache[];
	misses: Record<string, number>;
}

/** One cache name, its architectures folded: what the Health tab lists. */
export interface CacheSummary {
	name: string;
	/** The row's path, '' for a cache the workshop no longer names. */
	path: string;
	saved: boolean;
	bytes: number;
	unpacked: number;
	files: number;
	hits: number;
	misses: number;
	arches: string[];
	/** The newest save's. */
	commit?: string;
	run?: string;
	savedAt?: string;
	usedAt?: string;
}

const later = (a?: string, b?: string) => (!a ? b : !b ? a : a > b ? a : b);

/** One summary per cache the workshop names, then per cache the gateway
 *  still keeps that it no longer names. */
export function summarizeCaches(
	rows: CacheFolderConfig[],
	kept: FolderCaches | null
): CacheSummary[] {
	const byName = new Map<string, CacheSummary>();
	const blank = (name: string, path: string): CacheSummary => ({
		name,
		path,
		saved: false,
		bytes: 0,
		unpacked: 0,
		files: 0,
		hits: 0,
		misses: kept?.misses[name] ?? 0,
		arches: []
	});
	for (const r of rows) byName.set(r.name, blank(r.name, r.path));
	for (const c of kept?.caches ?? []) {
		const s = byName.get(c.name) ?? blank(c.name, '');
		byName.set(c.name, s);
		s.saved = true;
		s.bytes += c.bytes;
		s.unpacked = Math.max(s.unpacked, c.unpacked);
		s.files = Math.max(s.files, c.files);
		s.hits += c.hits;
		s.arches.push(c.arch);
		if (later(s.savedAt, c.savedAt) === c.savedAt) {
			s.savedAt = c.savedAt;
			s.commit = c.commit;
			s.run = c.run;
		}
		s.usedAt = later(s.usedAt, c.usedAt);
	}
	return [...byName.values()];
}

/** The share of reads that found a version, 0..1; null before any read. */
export function hitRate(s: CacheSummary): number | null {
	const reads = s.hits + s.misses;
	return reads ? s.hits / reads : null;
}
