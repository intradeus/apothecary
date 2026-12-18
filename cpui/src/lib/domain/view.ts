// A saved view: a person's named set of filters on the Tickets or the Merge
// requests page, one sub-tab each beside All, addressed as `?view=<id>`.
// Every filter is optional and they are AND-ed. The engine hands each one to
// the tracker or the repository host as that integration's own query; one
// it cannot express comes back as an Unapplied warning rather than failing
// the list. The shapes mirror confstore.ViewFilters, trackerport.TicketFilter
// and repoport.MRQuery.

/** Which page a view belongs to. */
export type ViewKind = 'tickets' | 'merge_requests';

/** Who a person filter matches: me (resolved by the engine at query time),
 *  a username on the host, or nobody (tickets' assignee only). At most one
 *  is set; none set = anyone. */
export type UserMatch = { me?: boolean; name?: string; none?: boolean };

/** A yes/no filter: '' = either. */
export type Tri = '' | 'yes' | 'no';

/** Statuses and types are names, any-of; labels are all-of. project is a
 *  Jira project key, a GitHub "owner/repo", a GitLab project path, or on
 *  the internal tracker a workshop id. */
export type TicketFilter = {
	assignee?: UserMatch;
	project?: string;
	statuses?: string[];
	types?: string[];
	labels?: string[];
};

/** state '' = open. */
export type MRFilter = {
	state?: '' | 'merged' | 'closed' | 'any';
	assignee?: UserMatch;
	author?: UserMatch;
	reviewer?: UserMatch;
	draft?: Tri;
	approved?: Tri;
	target?: string;
	labels?: string[];
};

/** A view's filters. workshop '' = the page's picker; repo (merge requests
 *  only) is a checkout name, '' = every repository; done (tickets only)
 *  '' = any. text is free text, either kind. */
export type ViewFilters = {
	workshop?: string;
	repo?: string;
	text?: string;
	done?: '' | 'open' | 'done';
	tickets?: TicketFilter;
	mrs?: MRFilter;
};

/** One saved view, in the order its page shows it (position). */
export type View = {
	id: string;
	kind: ViewKind;
	name: string;
	position: number;
	filters: ViewFilters;
};

/** A filter the integration could not honour, and why. filter is the API
 *  param's name (`assignee`, `status`, …). */
export type Unapplied = { filter: string; reason: string };

/** What the tickets list sends for a view: done always (the API's default
 *  is open; a view's '' means any), the rest only when set. */
export type TicketFilterParams = {
	done: 'open' | 'done' | 'any';
	q?: string;
	assignee?: string;
	project?: string;
	status?: string[];
	type?: string[];
	label?: string[];
};

/** What the merge requests list sends for a view; absent state = open. */
export type MRFilterParams = {
	state?: 'merged' | 'closed' | 'any';
	assignee?: string;
	author?: string;
	reviewer?: string;
	draft?: 'yes' | 'no';
	approved?: 'yes' | 'no';
	target?: string;
	label?: string[];
	q?: string;
};

/** The API's spelling of me and of nobody in a person param. */
export const USER_ME = '@me';
export const USER_NONE = '@none';

/** A person filter as the API param: '@me', '@none', a name, or undefined
 *  for anyone. */
export function userParam(u?: UserMatch): string | undefined {
	if (u?.me) return USER_ME;
	if (u?.none) return USER_NONE;
	return u?.name?.trim() || undefined;
}

/** The reverse of userParam; '' (or blanks) is anyone. */
export function parseUserParam(s: string): UserMatch | undefined {
	const v = s.trim();
	if (!v) return undefined;
	if (v === USER_ME) return { me: true };
	if (v === USER_NONE) return { none: true };
	return { name: v };
}

/** Each value once, blanks dropped, first-seen order: what a filter editor
 *  keeps of a list a person typed or picked. */
export const uniqueValues = (xs: string[]): string[] => [...new Set(xs.filter(Boolean))];

/** The object without its unset fields ('', [], undefined); undefined when
 *  none is left, so an empty filter is no filter. */
export function tidy<T extends object>(o: T): T | undefined {
	const kept = Object.entries(o).filter(
		([, v]) => v !== undefined && v !== '' && !(Array.isArray(v) && v.length === 0)
	);
	return kept.length ? (Object.fromEntries(kept) as T) : undefined;
}

/** A list's values trimmed, the blanks dropped; undefined when none are left. */
const listParam = (xs?: string[]): string[] | undefined => {
	const out = (xs ?? []).map((x) => x.trim()).filter(Boolean);
	return out.length ? out : undefined;
};

const textParam = (s?: string): string | undefined => s?.trim() || undefined;

/** Drops the undefined entries, so a params object says only what is set. */
const defined = <T extends object>(o: T): T =>
	Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined)) as T;

export function ticketParams(f: ViewFilters): TicketFilterParams {
	const tf = f.tickets ?? {};
	return defined({
		done: f.done || 'any',
		q: textParam(f.text),
		assignee: userParam(tf.assignee),
		project: textParam(tf.project),
		status: listParam(tf.statuses),
		type: listParam(tf.types),
		label: listParam(tf.labels)
	});
}

export function mrParams(f: ViewFilters): MRFilterParams {
	const mf = f.mrs ?? {};
	return defined({
		state: mf.state || undefined,
		assignee: userParam(mf.assignee),
		author: userParam(mf.author),
		reviewer: userParam(mf.reviewer),
		draft: mf.draft || undefined,
		approved: mf.approved || undefined,
		target: textParam(mf.target),
		label: listParam(mf.labels),
		q: textParam(f.text)
	});
}

/** No filter of this kind is set: the view would list what All lists in
 *  the picker's workshop. A workshop or a repository counts as a filter. */
export function filtersEmpty(kind: ViewKind, f: ViewFilters): boolean {
	if (textParam(f.workshop) || textParam(f.text)) return false;
	// ticketParams always holds done; anything past it is a filter.
	if (kind === 'tickets') return !f.done && Object.keys(ticketParams(f)).length === 1;
	return !textParam(f.repo) && Object.keys(mrParams(f)).length === 0;
}

/** The `views.*` messages a summary is written in. */
export type ViewSummaryKey =
	| 'views.chip.text'
	| 'views.chip.repo'
	| 'views.chip.open'
	| 'views.chip.done'
	| 'views.chip.assigneeMe'
	| 'views.chip.assigneeNone'
	| 'views.chip.assignee'
	| 'views.chip.authorMe'
	| 'views.chip.author'
	| 'views.chip.reviewerMe'
	| 'views.chip.reviewer'
	| 'views.chip.project'
	| 'views.chip.statuses'
	| 'views.chip.types'
	| 'views.chip.labels'
	| 'views.chip.merged'
	| 'views.chip.closed'
	| 'views.chip.anyState'
	| 'views.chip.draft'
	| 'views.chip.notDraft'
	| 'views.chip.approved'
	| 'views.chip.notApproved'
	| 'views.chip.target';

/** `t` from `$lib/i18n`, narrowed to what a summary needs (domain may not
 *  import i18n). */
export type Translate = (key: ViewSummaryKey, params?: Record<string, string | number>) => string;

type Who = 'assignee' | 'author' | 'reviewer';

const whoChip = (t: Translate, who: Who, u?: UserMatch): string[] => {
	if (u?.me) return [t(`views.chip.${who}Me`)];
	if (u?.none && who === 'assignee') return [t('views.chip.assigneeNone')];
	const name = u?.name?.trim();
	return name ? [t(`views.chip.${who}`, { name })] : [];
};

const listChip = (
	t: Translate,
	key: 'views.chip.statuses' | 'views.chip.types' | 'views.chip.labels',
	xs?: string[]
): string[] => {
	const list = listParam(xs);
	return list ? [t(key, { list: list.join(', ') })] : [];
};

/** Short chips saying what a view filters on, in the editor's order. The
 *  workshop has none: the page's picker shows it. */
export function filterSummary(kind: ViewKind, f: ViewFilters, t: Translate): string[] {
	const out: string[] = [];
	const text = textParam(f.text);
	if (kind === 'tickets') {
		const tf = f.tickets ?? {};
		if (f.done) out.push(t(f.done === 'open' ? 'views.chip.open' : 'views.chip.done'));
		out.push(...whoChip(t, 'assignee', tf.assignee));
		const project = textParam(tf.project);
		if (project) out.push(t('views.chip.project', { name: project }));
		out.push(...listChip(t, 'views.chip.statuses', tf.statuses));
		out.push(...listChip(t, 'views.chip.types', tf.types));
		out.push(...listChip(t, 'views.chip.labels', tf.labels));
	} else {
		const mf = f.mrs ?? {};
		const repo = textParam(f.repo);
		if (repo) out.push(t('views.chip.repo', { name: repo }));
		if (mf.state === 'merged') out.push(t('views.chip.merged'));
		else if (mf.state === 'closed') out.push(t('views.chip.closed'));
		else if (mf.state === 'any') out.push(t('views.chip.anyState'));
		out.push(...whoChip(t, 'assignee', mf.assignee));
		out.push(...whoChip(t, 'author', mf.author));
		out.push(...whoChip(t, 'reviewer', mf.reviewer));
		if (mf.draft) out.push(t(mf.draft === 'yes' ? 'views.chip.draft' : 'views.chip.notDraft'));
		if (mf.approved)
			out.push(t(mf.approved === 'yes' ? 'views.chip.approved' : 'views.chip.notApproved'));
		const target = textParam(mf.target);
		if (target) out.push(t('views.chip.target', { name: target }));
		out.push(...listChip(t, 'views.chip.labels', mf.labels));
	}
	if (text) out.push(t('views.chip.text', { text }));
	return out;
}
