// The saved view a page lists on, and what every host of views shares: the
// person's views of one kind, the one in the URL (`?view=`) and its
// states, the page's link to each tab, and the sheets that edit them. The
// global Tickets and Merge requests pages and a workshop's own tabs each
// make one; what a view's workshop does there stays with the host.
import { goto } from '$app/navigation';
import type { View, ViewFilters, ViewKind } from '$lib/domain/view';
import { ViewStore } from './views.svelte';

export class ActiveView {
	readonly store: ViewStore;
	/** The page's URL on a view's tab; undefined = All. */
	readonly href: (id?: string) => string;
	readonly #active: () => string;

	/** Whether the view sheet is open, and the view it edits: none = a new
	 *  one, from `startFrom`; `fresh` when New view opened it. */
	sheetOpen = $state(false);
	editing = $state<View | undefined>();
	startFrom = $state<ViewFilters>({});
	fresh = $state(false);
	manageOpen = $state(false);

	/** `active` reads the `?view=` in the URL ('' = All); `href` is the
	 *  page's link to a view's tab. */
	constructor(kind: ViewKind, active: () => string, href: (id?: string) => string) {
		this.store = new ViewStore(kind);
		this.#active = active;
		this.href = href;
	}

	/** The `?view=` asked; '' = All. */
	get id(): string {
		return this.#active();
	}

	/** The view listed on; undefined on All, or while it is not known. */
	get view(): View | undefined {
		return this.store.byId(this.id);
	}

	/** An id with no view of this person's behind it (deleted, mistyped): All. */
	get gone(): boolean {
		return !!this.id && this.store.loaded && !this.store.error && !this.view;
	}

	/** A linked view is listed once the views are read, so the first read
	 *  already carries its filters. */
	get pending(): boolean {
		return !!this.id && !this.store.loaded;
	}

	/** While the views cannot be read, nothing is listed in the view's
	 *  place, unless it is known all the same (one saved here since). */
	get failed(): boolean {
		return !!this.id && this.store.loaded && !!this.store.error && !this.view;
	}

	/** Goes to a URL of the same page, in place. */
	go = (url: string) => void goto(url, { replaceState: true, keepFocus: true, noScroll: true });

	/** Opens the sheet on a view, or on a new one saving what the page
	 *  filters on (`from`). */
	openSheet = (v?: View, from: ViewFilters = {}) => {
		this.editing = v;
		this.startFrom = v?.filters ?? from;
		this.fresh = false;
		this.sheetOpen = true;
	};

	/** Opens the sheet on a New view, its filters starting from `from`. */
	openNew = (from: ViewFilters = {}) => {
		this.openSheet(undefined, from);
		this.fresh = true;
	};

	/** A view saved is listed on. */
	onsaved = (v: View) => this.go(this.href(v.id));

	/** The active view deleted: back to All. */
	ondeleted = (id: string) => {
		if (id === this.id) this.go(this.href());
	};
}
