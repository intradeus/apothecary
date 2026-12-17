// One person's saved views of one kind, in their tab order: what ViewTabs
// shows and what the sheets edit. A page makes one per kind and loads it.
//
// The order and a delete show at once and go back if the engine refuses
// them; a create or a rename waits for the engine, which trims, checks and
// may refuse the name (a duplicate is a 409). A refused write throws after
// putting the list back, for the caller to show where it was asked.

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

	constructor(kind: ViewKind) {
		this.kind = kind;
	}

	async load(): Promise<void> {
		this.error = '';
		try {
			this.views = await api.views.list(this.kind);
		} catch (e) {
			this.error = errorMessage(e);
		} finally {
			this.loaded = true;
		}
	}

	/** The view with this id; undefined for none, or one not (or no longer) here. */
	byId(id?: string): View | undefined {
		return id ? this.views.find((v) => v.id === id) : undefined;
	}

	/** Saves a new view, last of its kind. */
	async create(name: string, filters: ViewFilters): Promise<View> {
		const v = await api.views.create({ kind: this.kind, name, filters });
		this.views = [...this.views, v];
		return v;
	}

	async update(id: string, name: string, filters: ViewFilters): Promise<View> {
		const v = await api.views.update(id, { name, filters });
		this.views = this.views.map((x) => (x.id === id ? v : x));
		return v;
	}

	/** Puts the views in this order: every one of them, each once. */
	async reorder(ids: string[]): Promise<void> {
		const before = this.views;
		this.views = ids.flatMap((id) => before.filter((v) => v.id === id));
		try {
			this.views = await api.views.reorder(this.kind, ids);
		} catch (e) {
			this.views = before;
			throw e;
		}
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

	async remove(id: string): Promise<void> {
		const before = this.views;
		this.views = before.filter((v) => v.id !== id);
		try {
			await api.views.remove(id);
		} catch (e) {
			this.views = before;
			throw e;
		}
	}
}
