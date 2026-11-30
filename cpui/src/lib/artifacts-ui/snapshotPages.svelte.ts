// The artifacts list a page at a time (GET /api/snapshots): the rows loaded
// so far for one query, the next page's cursor, and how the loading goes.
// The library's browser and an artifact's own page (its previous / next)
// list through it. Every first page starts a new list: a page, or a failure,
// that lands for an older one is dropped.
import { api } from '$lib/api';
import type { SnapshotQuery, SnapshotRow } from '$lib/domain';
import { errorMessage } from '$lib/core/errors';

export class SnapshotPages {
	/** The rows loaded so far, in the list's order. */
	rows = $state.raw<SnapshotRow[]>([]);
	/** The next page's cursor; '' on the last. */
	next = $state('');
	/** The first page is loading. */
	loading = $state(true);
	/** The first page failed. */
	error = $state('');
	/** A next page is loading. */
	more = $state(false);
	/** The last next page failed. */
	moreError = $state('');

	#query: SnapshotQuery = {};
	/** Bumped by every first-page fetch: a page that lands for an older query
	 *  is dropped. */
	#seq = 0;
	/** The page request in flight, and the first-page fetch it belongs to. */
	#pending: { n: number; p: Promise<boolean> } | null = null;

	/** Lists `query` from its first page (the last one listed when none). */
	async first(query: SnapshotQuery = this.#query): Promise<void> {
		this.#query = query;
		const n = ++this.#seq;
		this.loading = true;
		this.error = '';
		this.moreError = '';
		this.more = false;
		this.rows = [];
		this.next = '';
		try {
			const page = await api.files.snapshots(query);
			if (n !== this.#seq) return;
			this.rows = page.snapshots;
			this.next = page.next;
		} catch (e) {
			if (n === this.#seq) this.error = errorMessage(e);
		} finally {
			if (n === this.#seq) this.loading = false;
		}
	}

	/** Fetches the next page onto the rows; false when there is none (or it
	 *  failed, or the list started again meanwhile). One request at a time per
	 *  list: a request for an older list never stands in for this one's. */
	loadMore(): Promise<boolean> {
		if (!this.next || this.loading) return Promise.resolve(false);
		if (this.#pending?.n === this.#seq) return this.#pending.p;
		const n = this.#seq;
		this.more = true;
		this.moreError = '';
		const p: Promise<boolean> = api.files
			.snapshots({ ...this.#query, cursor: this.next })
			.then(
				(page) => {
					if (n !== this.#seq) return false;
					this.rows = [...this.rows, ...page.snapshots];
					this.next = page.next;
					return true;
				},
				(e) => {
					if (n === this.#seq) this.moreError = errorMessage(e);
					return false;
				}
			)
			.finally(() => {
				if (this.#pending?.p !== p) return;
				this.#pending = null;
				this.more = false;
			});
		this.#pending = { n, p };
		return p;
	}
}
