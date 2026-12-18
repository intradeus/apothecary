// One person's saved views of one kind, in their tab order: what ViewTabs
// shows and what the sheets edit. A page makes one per kind and loads it.
//
// The order and a delete show at once and go back if the engine refuses
// them; a create or a rename waits for the engine, which trims, checks and
// may refuse the name (a duplicate is a 409). A refused write throws after
// putting the list back, for the caller to show where it was asked.
//
// Writes go to the engine one at a time, in the order they were asked: two
// quick moves send two orders, and the second is sent once the first has
// answered, so no answer lands after a later one's. A write asked while
// another is in flight shows at once on top of it; once the last has
// answered, the list is what the engine last saved. A load takes its turn
// in the same line: a create asked while the list is being read is sent
// once it is in, so the older list never lands over the new view.

import { api } from '$lib/api';
import { errorMessage } from '$lib/core/errors';
import type { View, ViewFilters, ViewKind } from '$lib/domain/view';

export class ViewStore {
	readonly kind: ViewKind;
	views = $state<View[]>([]);
	/** Set once the first load has answered, either way. */
	loaded = $state(false);
	/** Why the last load failed; '' when it did not. */
	error = $state('');
	/** The list as the engine last saved it: where a refused write goes back to. */
	#saved: View[] = [];
	/** The writes asked and not yet answered, and the last of them. */
	#pending = 0;
	#last: Promise<unknown> = Promise.resolve();

	constructor(kind: ViewKind) {
		this.kind = kind;
	}

	/** Reads the views, in turn with the writes; a failed load's error stays
	 *  until a retry answers, so a page waiting on a view linked does not
	 *  list without it meanwhile. */
	async load(): Promise<void> {
		await this.#write(async () => {
			try {
				this.views = this.#saved = await api.views.list(this.kind);
				this.error = '';
			} catch (e) {
				this.error = errorMessage(e);
			}
		});
		this.loaded = true;
	}

	/** The view with this id; undefined for none, or one not (or no longer) here. */
	byId(id?: string): View | undefined {
		return id ? this.views.find((v) => v.id === id) : undefined;
	}

	/** Sends a write once those asked before it have answered; the last to
	 *  answer leaves the list as the engine saved it. */
	#write<T>(send: () => Promise<T>): Promise<T> {
		const run = (this.#pending ? this.#last.then(send) : send()).finally(() => {
			if (--this.#pending === 0) this.views = this.#saved;
		});
		this.#pending++;
		this.#last = run.catch(() => {});
		return run;
	}

	/** Saves a new view, last of its kind. */
	create(name: string, filters: ViewFilters): Promise<View> {
		return this.#write(async () => {
			const v = await api.views.create({ kind: this.kind, name, filters });
			this.#saved = [...this.#saved, v];
			this.views = [...this.views, v];
			return v;
		});
	}

	update(id: string, name: string, filters: ViewFilters): Promise<View> {
		return this.#write(async () => {
			const v = await api.views.update(id, { name, filters });
			this.#saved = this.#saved.map((x) => (x.id === id ? v : x));
			this.views = this.views.map((x) => (x.id === id ? v : x));
			return v;
		});
	}

	/** Puts the views in this order: every one of them, each once. */
	reorder(ids: string[]): Promise<void> {
		const shown = this.views;
		this.views = ids.flatMap((id) => shown.filter((v) => v.id === id));
		return this.#write(async () => {
			this.#saved = await api.views.reorder(this.kind, ids);
		});
	}

	/** Moves a view one place up (-1) or down (1); nothing past either end. */
	async move(id: string, delta: -1 | 1): Promise<void> {
		const ids = this.views.map((v) => v.id);
		const at = ids.indexOf(id);
		const to = at + delta;
		if (at < 0 || to < 0 || to >= ids.length) return;
		[ids[at], ids[to]] = [ids[to], ids[at]];
		await this.reorder(ids);
	}

	remove(id: string): Promise<void> {
		this.views = this.views.filter((v) => v.id !== id);
		return this.#write(async () => {
			await api.views.remove(id);
			this.#saved = this.#saved.filter((v) => v.id !== id);
		});
	}
}
