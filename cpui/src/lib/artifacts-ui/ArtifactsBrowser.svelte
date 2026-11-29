<script lang="ts">
	// The artifacts library's list (GET /api/snapshots): a filter bar, a sort,
	// a table of the files runs produced, a page at a time. `query` holds the
	// filters and sort (a page mirrors it in its URL); every change refetches
	// from the first page. Browse mode opens a row (`onopen`); pick mode ticks
	// rows into `picked`, up to `maxPick`. A gone row (its content expired) is
	// listed, but can be neither opened nor picked. A fixed `project` (a
	// workshop's tab) hides the workshop filter and is always sent.
	import { onMount, untrack } from 'svelte';
	import { api } from '$lib/api';
	import {
		attemptRef,
		type Project,
		type Run,
		type SnapshotKind,
		type SnapshotQuery,
		type SnapshotRow,
		type SnapshotSort
	} from '$lib/domain';
	import { FILE_TYPES } from '$lib/domain/flowdoc';
	import { errorMessage } from '$lib/core/errors';
	import { ago, fmtAbs, fmtBytes, shortId } from '$lib/core/format';
	import { to } from '$lib/core/urls';
	import { I } from '$lib/design/icons';
	import { t } from '$lib/i18n/index.svelte';
	import WorkshopName from '$lib/app/WorkshopName.svelte';
	import Checkbox from '$lib/ui/Checkbox.svelte';
	import CheckboxGroup from '$lib/ui/CheckboxGroup.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import Popover from '$lib/ui/Popover.svelte';
	import SearchInput from '$lib/ui/SearchInput.svelte';
	import Select, { type SelectOption } from '$lib/ui/Select.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import {
		defaultOrder,
		fromLocalInput,
		isTime,
		SNAPSHOT_KINDS,
		SNAPSHOT_SORTS,
		toLocalInput,
		toParams
	} from './query';

	let {
		query = $bindable({}),
		project,
		mode = 'browse',
		picked = $bindable([]),
		maxPick,
		onopen,
		rows = $bindable([])
	}: {
		/** Filters and sort; never a cursor. */
		query?: SnapshotQuery;
		/** A fixed workshop: no workshop filter, always sent. */
		project?: string;
		mode?: 'browse' | 'pick';
		/** Pick mode: the ticked rows. */
		picked?: SnapshotRow[];
		/** Pick mode: at most this many can be ticked. */
		maxPick?: number;
		/** Browse mode: a row opened, with the rows loaded so far. */
		onopen?: (row: SnapshotRow, rows: SnapshotRow[]) => void;
		/** The rows loaded so far, filtered and sorted (for prev/next). */
		rows?: SnapshotRow[];
	} = $props();

	/** How long typing settles before a text filter applies. */
	const DEBOUNCE_MS = 300;

	const sent = $derived<SnapshotQuery>(project ? { ...query, project } : query);
	const scope = $derived(project ?? query.project);

	let loading = $state(true);
	let error = $state('');
	let next = $state('');
	let more = $state(false);
	let moreError = $state('');
	let projects = $state<Project[]>([]);
	let runs = $state<Run[]>([]);

	/** The query as this component last wrote it (toParams). */
	let wrote = untrack(() => toParams(query).toString());
	function set(patch: Partial<SnapshotQuery>) {
		query = { ...query, ...patch };
		wrote = toParams(query).toString();
	}

	// --- loading -------------------------------------------------------------

	/** Bumped by every first-page fetch: a page that lands for an older query
	 *  is dropped. */
	let seq = 0;

	async function first() {
		const n = ++seq;
		loading = true;
		error = '';
		moreError = '';
		more = false;
		rows = [];
		next = '';
		try {
			const page = await api.files.snapshots(sent);
			if (n !== seq) return;
			rows = page.snapshots;
			next = page.next;
		} catch (e) {
			if (n === seq) error = errorMessage(e);
		} finally {
			if (n === seq) loading = false;
		}
	}

	/** The page request in flight, and the first-page fetch it belongs to. */
	let pending: { n: number; p: Promise<boolean> } | null = null;

	/** Fetches the next page onto the rows; false when there is none (or it
	 *  failed, or the filters changed meanwhile). One request at a time per
	 *  list: a request for an older list never stands in for this one's. */
	export function loadMore(): Promise<boolean> {
		if (!next || loading) return Promise.resolve(false);
		if (pending?.n === seq) return pending.p;
		const n = seq;
		more = true;
		moreError = '';
		const p: Promise<boolean> = api.files
			.snapshots({ ...sent, cursor: next })
			.then(
				(page) => {
					if (n !== seq) return false;
					rows = [...rows, ...page.snapshots];
					next = page.next;
					return true;
				},
				(e) => {
					if (n === seq) moreError = errorMessage(e);
					return false;
				}
			)
			.finally(() => {
				if (pending?.p !== p) return;
				pending = null;
				more = false;
			});
		pending = { n, p };
		return p;
	}

	// One fetch per distinct query: equal filters (defaults spelled out or not)
	// are the same list.
	const key = $derived(toParams(sent).toString());
	$effect(() => {
		void key;
		untrack(() => void first());
	});

	onMount(() => {
		if (!project)
			api.projects
				.list()
				.then((p) => (projects = p))
				.catch(() => (projects = []));
	});

	// The run, ticket and flow choices: the runs of the workshop in scope.
	$effect(() => {
		const p = scope;
		let live = true;
		api.runs
			.list(p ? { project: p } : undefined)
			.then((r) => live && (runs = r))
			.catch(() => live && (runs = []));
		return () => {
			live = false;
		};
	});

	// --- the text filters ------------------------------------------------------
	// Typed text applies once typing settles. A draft keeps what was typed
	// (spaces and all) while the query holds it cleaned; it follows the query
	// only when the query changes to something else (a link, the back button).

	const parseExt = (s: string) =>
		s
			.split(/[\s,]+/)
			.map((e) => e.replace(/^\./, '').toLowerCase())
			.filter(Boolean);

	let qText = $state(untrack(() => query.q ?? ''));
	let stageText = $state(untrack(() => query.stage ?? ''));
	let extText = $state(untrack(() => (query.ext ?? []).join(', ')));
	let mimeText = $state(untrack(() => query.mime ?? ''));
	$effect(() => {
		const v = query.q ?? '';
		if (v !== untrack(() => qText.trim())) qText = v;
	});
	$effect(() => {
		const v = query.stage ?? '';
		if (v !== untrack(() => stageText.trim())) stageText = v;
	});
	$effect(() => {
		const v = (query.ext ?? []).join(',');
		if (v !== untrack(() => parseExt(extText).join(','))) extText = (query.ext ?? []).join(', ');
	});
	$effect(() => {
		const v = query.mime ?? '';
		if (v !== untrack(() => mimeText.trim())) mimeText = v;
	});

	let timer: ReturnType<typeof setTimeout> | undefined;
	let typed: Partial<SnapshotQuery> = {};
	function settle(patch: Partial<SnapshotQuery>) {
		typed = { ...typed, ...patch };
		clearTimeout(timer);
		timer = setTimeout(() => {
			const p = typed;
			typed = {};
			set(p);
		}, DEBOUNCE_MS);
	}
	$effect(() => () => clearTimeout(timer));
	// A query changed from outside (a link, the back button, Clear filters)
	// drops what typing had not applied yet: it was typed over another list.
	$effect(() => {
		const k = toParams(query).toString();
		if (k === wrote) return;
		wrote = k;
		clearTimeout(timer);
		typed = {};
	});

	// --- choices ---------------------------------------------------------------

	/** The options, plus the current value when the list lacks it (a link to a
	 *  run not loaded), so the field still says what filters the list. */
	const withCurrent = (opts: SelectOption[], current: string | undefined) =>
		current && !opts.some((o) => o.value === current)
			? [...opts, { value: current, label: current }]
			: opts;

	const workshopOpts = $derived(
		withCurrent(
			[
				{ value: '', label: t('artifacts.filter.anyWorkshop') },
				...projects.map((p) => ({ value: p.id, label: p.name }))
			],
			query.project
		)
	);
	const runOpts = $derived(
		withCurrent(
			[
				{ value: '', label: t('artifacts.filter.anyRun') },
				...runs.map((r) => ({
					value: r.id,
					label: r.title || shortId(r.id),
					detail: shortId(r.id)
				}))
			],
			query.run
		)
	);
	const ticketOpts = $derived.by(() => {
		const seen = new Map<string, string>();
		for (const r of runs)
			if (r.ticketId && !seen.has(r.ticketId)) seen.set(r.ticketId, r.ticketKey || r.title);
		return withCurrent(
			[
				{ value: '', label: t('artifacts.filter.anyTicket') },
				...[...seen].map(([value, label]) => ({ value, label }))
			],
			query.ticket
		);
	});
	const flowOpts = $derived(
		withCurrent(
			[
				{ value: '', label: t('artifacts.filter.anyFlow') },
				...[...new Set(runs.map((r) => r.flowName).filter(Boolean))].map((f) => ({
					value: f,
					label: f
				}))
			],
			query.flow
		)
	);
	// Any number of types at once (the API takes a list): the field names
	// every one ticked, and ticking keeps the others.
	const types = $derived(query.type ?? []);
	const typeOpts = $derived.by(() => {
		const opts = [
			...FILE_TYPES.map((f) => ({ value: f, label: f })),
			{ value: 'unknown', label: t('artifacts.type.unknown') }
		];
		return [
			...opts,
			...types.filter((v) => !opts.some((o) => o.value === v)).map((v) => ({ value: v, label: v }))
		];
	});
	let typeAnchor = $state<HTMLButtonElement | null>(null);
	let typeOpen = $state(false);
	const sortOpts = $derived<SelectOption<SnapshotSort>[]>(
		SNAPSHOT_SORTS.map((s) => ({ value: s, label: t(`artifacts.sort.${s}`) }))
	);

	const kinds = $derived<SnapshotKind[]>(query.kind?.length ? query.kind : ['output']);
	function setKind(k: SnapshotKind, on: boolean) {
		set({ kind: SNAPSHOT_KINDS.filter((x) => (x === k ? on : kinds.includes(x))) });
	}

	const sort = $derived(query.sort ?? 'created_at');
	const order = $derived(query.order ?? defaultOrder(query.sort));

	const filtered = $derived(toParams(query, { omit: ['sort', 'order'] }).toString() !== '');

	// --- picking -------------------------------------------------------------

	const pickedIds = $derived(new Set(picked.map((p) => p.id)));
	const full = $derived(maxPick !== undefined && picked.length >= maxPick);
	function pick(row: SnapshotRow, on: boolean) {
		picked = on ? [...picked, row] : picked.filter((p) => p.id !== row.id);
	}
</script>

<!-- A date range's end: a whole day, or the exact time a link names (the
     API takes either), shown in local time and kept to the second. -->
{#snippet bound(key: 'from' | 'to')}
	{@const v = query[key] ?? ''}
	{#if v && isTime(v)}
		<input
			class="date"
			type="datetime-local"
			step="1"
			aria-label={t(`artifacts.filter.${key}`)}
			title={t(`artifacts.filter.${key}`)}
			value={toLocalInput(v)}
			onchange={(e) =>
				set({ [key]: e.currentTarget.value ? fromLocalInput(e.currentTarget.value) : undefined })}
		/>
	{:else}
		<input
			class="date"
			type="date"
			aria-label={t(`artifacts.filter.${key}`)}
			title={t(`artifacts.filter.${key}`)}
			value={v}
			onchange={(e) => set({ [key]: e.currentTarget.value || undefined })}
		/>
	{/if}
{/snippet}

<div class="ab">
	<div class="filters">
		<SearchInput
			size="sm"
			width={220}
			placeholder={t('artifacts.filter.search')}
			bind:value={
				() => qText,
				(v) => {
					qText = v;
					settle({ q: v.trim() || undefined });
				}
			}
		/>
		{#if !project}
			<Select
				inline
				size="sm"
				label={t('artifacts.filter.workshop')}
				options={workshopOpts}
				value={query.project ?? ''}
				onchange={(v) => set({ project: v || undefined, run: undefined, ticket: undefined })}
			/>
		{/if}
		<Select
			inline
			size="sm"
			label={t('artifacts.filter.run')}
			options={runOpts}
			value={query.run ?? ''}
			onchange={(v) => set({ run: v || undefined })}
		/>
		<Select
			inline
			size="sm"
			label={t('artifacts.filter.ticket')}
			options={ticketOpts}
			value={query.ticket ?? ''}
			onchange={(v) => set({ ticket: v || undefined })}
		/>
		<Select
			inline
			size="sm"
			label={t('artifacts.filter.flow')}
			options={flowOpts}
			value={query.flow ?? ''}
			onchange={(v) => set({ flow: v || undefined })}
		/>
		<input
			class="txt"
			type="text"
			aria-label={t('artifacts.filter.stage')}
			placeholder={t('artifacts.filter.stage')}
			bind:value={
				() => stageText,
				(v) => {
					stageText = v;
					settle({ stage: v.trim() || undefined });
				}
			}
		/>
		<button
			bind:this={typeAnchor}
			type="button"
			class="btn-sm"
			class:btn-sel={types.length > 0}
			aria-haspopup="dialog"
			aria-expanded={typeOpen}
			onclick={() => (typeOpen = !typeOpen)}
			><span class="muted">{t('artifacts.filter.type')}:</span>
			{types.length
				? types.map((v) => typeOpts.find((o) => o.value === v)?.label ?? v).join(', ')
				: t('artifacts.filter.anyType')}</button
		>
		<Popover
			anchor={typeAnchor}
			bind:open={typeOpen}
			placement="below-start"
			width={240}
			title={t('artifacts.filter.type')}
			portal
			flip
		>
			<div class="types">
				<CheckboxGroup
					label={t('artifacts.filter.type')}
					options={typeOpts}
					value={types}
					onchange={(v) => set({ type: v.length ? v : undefined })}
				/>
				{#if types.length}
					<button type="button" class="btn-ghost btn-sm" onclick={() => set({ type: undefined })}
						>{t('artifacts.filter.anyType')}</button
					>
				{/if}
			</div>
		</Popover>
		<input
			class="txt mono"
			type="text"
			aria-label={t('artifacts.filter.ext')}
			placeholder={t('artifacts.filter.extPlaceholder')}
			bind:value={
				() => extText,
				(v) => {
					extText = v;
					const ext = parseExt(v);
					settle({ ext: ext.length ? ext : undefined });
				}
			}
		/>
		<input
			class="txt mono"
			type="text"
			aria-label={t('artifacts.filter.mime')}
			placeholder={t('artifacts.filter.mimePlaceholder')}
			bind:value={
				() => mimeText,
				(v) => {
					mimeText = v;
					settle({ mime: v.trim() || undefined });
				}
			}
		/>
		{@render bound('from')}
		{@render bound('to')}
		<div class="kinds" role="group" aria-label={t('artifacts.filter.kind')}>
			{#each SNAPSHOT_KINDS as k (k)}
				<!-- The last kind ticked stays ticked: no kind would be the
				     server's default, outputs, under nothing ticked. -->
				<Checkbox
					size="sm"
					label={t(`artifacts.kind.${k}`)}
					checked={kinds.includes(k)}
					disabled={kinds.length === 1 && kinds[0] === k}
					onchange={(on) => setKind(k, on)}
				/>
			{/each}
		</div>
		<span class="sort">
			<Select
				inline
				size="sm"
				label={t('artifacts.sort.label')}
				options={sortOpts}
				value={sort}
				onchange={(v) => set({ sort: v, order: undefined })}
			/>
			<button
				class="btn-icon btn-sm"
				aria-label={t(`artifacts.sort.${order}`)}
				title={t(`artifacts.sort.${order}`)}
				onclick={() => set({ order: order === 'asc' ? 'desc' : 'asc' })}
				>{order === 'asc' ? I.up : I.down}</button
			>
		</span>
	</div>

	{#if loading}
		<Skeleton lines={6} />
	{:else if error}
		<ErrorCard cause={t('artifacts.loadError')} detail={error} onretry={first} />
	{:else if rows.length === 0}
		<EmptyState
			compact
			title={filtered ? t('artifacts.empty.filtered') : t('artifacts.empty.title')}
			text={filtered ? undefined : t('artifacts.empty.text')}
		>
			{#if filtered}
				<button onclick={() => (query = { sort: query.sort, order: query.order })}
					>{t('artifacts.filter.clear')}</button
				>
			{/if}
		</EmptyState>
	{:else}
		<div class="tbl">
			<table>
				<thead>
					<tr>
						<th>{t('artifacts.col.filename')}</th>
						<th>{t('artifacts.col.type')}</th>
						<th>{t('artifacts.col.name')}</th>
						<th>{t('artifacts.col.stage')}</th>
						<th>{t('artifacts.col.run')}</th>
						<th>{t('artifacts.col.ticket')}</th>
						{#if !project}<th>{t('artifacts.col.workshop')}</th>{/if}
						<th class="num">{t('artifacts.col.size')}</th>
						<th>{t('artifacts.col.date')}</th>
					</tr>
				</thead>
				<tbody>
					{#each rows as r (r.id)}
						<tr class:gone={!r.stored}>
							<td
								><span class="file">
									{#if mode === 'pick'}
										<Checkbox
											label={r.filename}
											checked={pickedIds.has(r.id)}
											disabled={!r.stored || (full && !pickedIds.has(r.id))}
											onchange={(on) => pick(r, on)}
										/>
									{:else if r.stored && onopen}
										<button class="linklike fn" onclick={() => onopen(r, rows)}>{r.filename}</button
										>
									{:else}
										<span class="fn">{r.filename}</span>
									{/if}
									{#if !r.stored}<span class="pill sm flat" title={t('artifacts.goneTitle')}
											>{t('artifacts.gone')}</span
										>{/if}</span
								>
							</td>
							<td class="type">
								{#if r.ext}<span class="tag">{r.ext}</span>{/if}
								<span class="pill sm">{r.type || t('artifacts.type.unknown')}</span>
							</td>
							<td class="mono">{r.name}</td>
							<td class="mono">{r.attempt ? attemptRef(r.stageId, r.attempt) : r.stageId}</td>
							<td><a class="mono" href={to.run(r.runId)} title={r.runId}>{shortId(r.runId)}</a></td>
							<td class="truncate" title={r.ticketTitle}>{r.ticketKey || r.ticketTitle}</td>
							{#if !project}<td><WorkshopName projectId={r.projectId} /></td>{/if}
							<td class="num">{fmtBytes(r.size)}</td>
							<td class="muted" title={fmtAbs(r.createdAt)}>{ago(r.createdAt)}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
		{#if moreError}
			<ErrorCard cause={t('artifacts.loadError')} detail={moreError} onretry={loadMore} />
		{/if}
		{#if next}
			<div class="more">
				<button disabled={more} aria-busy={more} onclick={loadMore}
					>{t('artifacts.loadMore')}</button
				>
			</div>
		{/if}
	{/if}
</div>

<style>
	.ab {
		display: flex;
		flex-direction: column;
		gap: 12px;
		min-width: 0;
	}
	.txt {
		width: 120px;
		padding: 3px 8px;
		font-size: var(--fs-label);
	}
	.date {
		width: auto;
		padding: 3px 8px;
		font-size: var(--fs-label);
	}
	.kinds {
		display: flex;
		gap: 10px;
		align-items: center;
	}
	.types {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	.sort {
		display: inline-flex;
		align-items: center;
		gap: 2px;
	}
	.tbl {
		overflow: auto;
		min-width: 0;
	}
	td {
		font-size: var(--fs-label);
		white-space: nowrap;
	}
	.truncate {
		max-width: 24ch;
	}
	.file {
		display: inline-flex;
		align-items: center;
		gap: 6px;
	}
	.fn {
		font-weight: 500;
	}
	.type .tag {
		margin-right: 4px;
	}
	.num {
		text-align: right;
	}
	tr.gone td {
		color: var(--text-faint);
	}
	.more {
		display: flex;
		justify-content: center;
	}
</style>
