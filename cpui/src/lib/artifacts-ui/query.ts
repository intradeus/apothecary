// The artifacts library's filters and sort as a URL query, both ways, so a
// filtered library is a link and survives a reload. Defaults are left out, so
// an unfiltered library keeps a clean URL; what a hand-edited URL holds that
// the server would refuse (an unknown sort, order or kind, a bound that is
// neither a date nor an RFC 3339 time) is dropped on the way in. The page
// (cursor, limit) is never in the URL.
import type { SnapshotKind, SnapshotQuery, SnapshotSort, SortOrder } from '$lib/domain';

export const SNAPSHOT_SORTS: readonly SnapshotSort[] = ['created_at', 'filename', 'size', 'run'];
export const SNAPSHOT_KINDS: readonly SnapshotKind[] = ['output', 'log', 'ping_file', 'session'];

/** The order a sort runs in when none is given: newest first by date, A→Z
 *  (smallest first) otherwise. */
export const defaultOrder = (sort?: SnapshotSort): SortOrder =>
	!sort || sort === 'created_at' ? 'desc' : 'asc';

/** A run's record as a library query: every kind of its snapshots, oldest
 *  first, as its Record view lists them. */
export const runRecord = (run: string): SnapshotQuery => ({
	run,
	kind: [...SNAPSHOT_KINDS],
	sort: 'created_at',
	order: 'asc'
});

const TEXT = ['project', 'run', 'ticket', 'flow', 'stage', 'mime', 'q', 'from', 'to'] as const;
const DATE = /^\d{4}-\d{2}-\d{2}$/;
const TIME = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/;

/** A from/to bound that is an RFC 3339 time (to the second, with its zone)
 *  rather than a whole day. */
export const isTime = (v: string) => TIME.test(v) && !Number.isNaN(Date.parse(v));

/** An RFC 3339 time as a datetime-local field shows it: the same instant in
 *  local time, to the second. */
export function toLocalInput(time: string): string {
	const d = new Date(time);
	const p = (n: number) => String(n).padStart(2, '0');
	return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

/** A datetime-local field's value (local time) as an RFC 3339 time in UTC. */
export const fromLocalInput = (local: string) =>
	new Date(local).toISOString().replace('.000Z', 'Z');

/** The query's filters and sort as URL params, defaults omitted; `omit`
 *  leaves fields out (a workshop's tab fixes `project`). */
export function toParams(
	q: SnapshotQuery,
	opts: { omit?: (keyof SnapshotQuery)[] } = {}
): URLSearchParams {
	const p = new URLSearchParams();
	for (const k of TEXT) if (q[k]) p.set(k, q[k]);
	const kind = q.kind ?? [];
	if (kind.length && !(kind.length === 1 && kind[0] === 'output')) p.set('kind', kind.join(','));
	if (q.type?.length) p.set('type', q.type.join(','));
	if (q.ext?.length) p.set('ext', q.ext.join(','));
	if (q.sort && q.sort !== 'created_at') p.set('sort', q.sort);
	if (q.order && q.order !== defaultOrder(q.sort)) p.set('order', q.order);
	for (const k of opts.omit ?? []) p.delete(k);
	return p;
}

/** The filters and sort a URL holds; anything the server would refuse is
 *  dropped. */
export function fromParams(p: URLSearchParams): SnapshotQuery {
	const q: SnapshotQuery = {};
	for (const k of TEXT) {
		const v = p.get(k);
		if (v && ((k !== 'from' && k !== 'to') || DATE.test(v) || isTime(v))) q[k] = v;
	}
	const list = (k: string) =>
		(p.get(k) ?? '')
			.split(',')
			.map((s) => s.trim())
			.filter(Boolean);
	const kind = list('kind').filter((k): k is SnapshotKind =>
		SNAPSHOT_KINDS.includes(k as SnapshotKind)
	);
	if (kind.length) q.kind = kind;
	const type = list('type');
	if (type.length) q.type = type;
	const ext = list('ext');
	if (ext.length) q.ext = ext;
	const sort = p.get('sort') as SnapshotSort | null;
	if (sort && SNAPSHOT_SORTS.includes(sort)) q.sort = sort;
	const order = p.get('order');
	if (order === 'asc' || order === 'desc') q.order = order;
	return q;
}
