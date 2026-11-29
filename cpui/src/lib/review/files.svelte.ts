// The files a review shows (DESIGN3 §3), one store per review page: the
// ping's files in the order the gate shows them, each one's content read
// once from its raise-time snapshot and kept — switching files never fetches
// twice — and which one is open. What you review is what was captured, not
// what the workspace holds by the time you look (DESIGN-FILES §9).
//
// The same store backs the read-only viewer: its files are then artifacts
// (snapshot rows the library listed) or a run's outputs, never live files.
import { errorMessage } from '$lib/core/errors';
import { SvelteMap, SvelteSet } from 'svelte/reactivity';
import { api } from '$lib/api';
import type { PingFile, Snapshot, SnapshotRow } from '$lib/domain';
import {
	fileKind,
	looksBinary,
	readDoc,
	type DocBlock,
	type FileKind
} from '$lib/review/reviewDoc';
import { t } from '$lib/i18n/index.svelte';
import { treeOrder } from '$lib/core/pathTree';
import { prefs } from '$lib/app/prefs.svelte';

export interface ShownFile extends PingFile {
	kind: FileKind;
	/** When the file was captured (artifacts, a run's outputs). */
	createdAt?: string;
}

/** Where the files come from: a ping's (its payload), artifacts the library
 *  listed (`open` names the snapshot shown first), or a run's outputs. */
export type FileSource =
	{ ping: string } | { snapshots: SnapshotRow[]; open?: string } | { run: string };

/** Snapshots as shown files: each at its workspace path (its filename when it
 *  has none); a path shown twice is told apart by its snapshot id. A row
 *  whose content retention swept is shown as not captured. */
function fromSnapshots(list: (Snapshot | SnapshotRow)[]): ShownFile[] {
	const seen = new Set<string>();
	return list.map((s) => {
		let path = s.path || s.filename;
		if (seen.has(path)) path = `${s.id}/${path}`;
		seen.add(path);
		const f: PingFile = {
			path,
			captured: 'stored' in s ? s.stored : true,
			snapshotId: s.id,
			mime: s.mime,
			size: s.size,
			...(s.type ? { type: s.type } : {})
		};
		return { ...f, kind: fileKind(f), createdAt: s.createdAt };
	});
}

/** A read text file: its blocks, or why there are none, and whether they
 *  are rendered (markdown, a structured type's view) rather than a listing.
 *  An HTML page (format 'html') has no blocks: its source is shown in a
 *  sandboxed frame. */
export interface LoadedDoc {
	blocks: DocBlock[];
	rendered?: boolean;
	format?: 'markdown' | 'html';
	src?: string;
	error?: string;
}

export class ReviewFiles {
	files = $state.raw<ShownFile[]>([]);
	/** The link the ping opens beside its files, if any. */
	link = $state<string | undefined>();
	loading = $state(true);
	error = $state('');
	/** The open file's path. */
	current = $state('');
	/** Files opened at least once. */
	readonly viewed = new SvelteSet<string>();
	/** Read text files, by path. */
	readonly docs = new SvelteMap<string, LoadedDoc>();
	/** Each file's scroll offset, so going back lands where you were. Read on
	 *  demand, never rendered. */
	readonly scrolls = new Map<string, number>();
	readonly #reads = new Map<string, Promise<void>>();
	readonly #source: FileSource;

	constructor(source: FileSource) {
		this.#source = source;
	}

	readonly file = $derived(this.files.find((f) => f.path === this.current));
	readonly paths = $derived(this.files.map((f) => f.path));
	/** The paths in the order the file list shows them (prefs: list or tree). */
	readonly order = $derived(prefs.fileLayout === 'tree' ? treeOrder(this.paths) : this.paths);
	/** The gate's first file, whatever the layout: the review opens on it,
	 *  and an old draft's comments are on it. */
	readonly primary = $derived(this.files[0]?.path ?? '');

	/** The path a snapshot is shown at ('' when it is not among the files). */
	pathOf(snapshotId: string): string {
		return this.files.find((f) => f.snapshotId === snapshotId)?.path ?? '';
	}

	async #list(): Promise<ShownFile[]> {
		const s = this.#source;
		if ('ping' in s) {
			const p = await api.pings.payload(s.ping);
			this.link = p.link;
			return p.files.map((f) => ({ ...f, kind: fileKind(f) }));
		}
		if ('snapshots' in s) return fromSnapshots(s.snapshots);
		const r = await api.runs.files(s.run);
		return fromSnapshots(r.snapshots.filter((x) => x.kind === 'output'));
	}

	/** ONE fetch for the list; then the first file, then the rest in the
	 *  background, so moving on is instant. */
	async init(): Promise<void> {
		try {
			this.files = await this.#list();
			if (!this.files.length)
				this.error = t('ping' in this.#source ? 'doc.noFiles' : 'viewer.noFiles');
		} catch (e) {
			this.error = errorMessage(e);
		} finally {
			this.loading = false;
		}
		if (!this.files.length) return;
		const s = this.#source;
		const first = 'snapshots' in s && s.open ? this.pathOf(s.open) : '';
		await this.open(first || this.primary);
		void (async () => {
			for (const f of this.files) await this.read(f.path);
		})();
	}

	open(path: string): Promise<void> {
		this.current = path;
		this.viewed.add(path);
		return this.read(path);
	}

	/** Move d files along the list as shown (j/k), staying at its ends. */
	step(d: number) {
		const i = this.order.indexOf(this.current);
		const next = this.order[Math.max(0, Math.min(this.order.length - 1, i + d))];
		if (next && next !== this.current) void this.open(next);
	}

	/** Read a text file's snapshot once. A file whose head holds a NUL turns
	 *  out to be binary, and is offered as a download instead. */
	read(path: string): Promise<void> {
		const f = this.files.find((x) => x.path === path);
		if (!f || f.kind !== 'text' || !f.captured || !f.snapshotId || this.docs.has(path))
			return Promise.resolve();
		let r = this.#reads.get(path);
		if (!r) {
			r = this.#fetch(f);
			this.#reads.set(path, r);
		}
		return r;
	}

	async #fetch(f: ShownFile): Promise<void> {
		try {
			const res = await fetch(api.files.snapshotUrl(f.snapshotId!));
			if (!res.ok) throw new Error(t('doc.docUnavailable', { status: res.status }));
			const bytes = new Uint8Array(await res.arrayBuffer());
			if (looksBinary(bytes)) {
				this.files = this.files.map((x) =>
					x.path === f.path ? { ...x, kind: 'other' as const } : x
				);
				return;
			}
			this.docs.set(f.path, readDoc(new TextDecoder().decode(bytes), f.path, f.type, f.mime));
		} catch (e) {
			this.docs.set(f.path, { blocks: [], error: errorMessage(e) });
		}
	}
}
