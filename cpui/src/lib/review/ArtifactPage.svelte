<script lang="ts">
	// One artifact on a page of its own, read-only in the file viewer: previous
	// / next through the artifacts the library's filters (in the URL) list,
	// loading the next page at the end of the loaded ones; a download, a link
	// to its run, and back to the list with the same filters. A link to an
	// artifact past the first page loads on until it is listed. A gone one
	// (its content expired), or one the list does not hold, can't be shown.
	// Through a workshop (`project`) the list is that workshop's tab.
	//
	// The route reuses this component as the id changes (previous / next):
	// the pages loaded and what was read stay.
	//
	// On a phone the trail is the way back (its one link up is the list), and
	// the file's head keeps previous / next and the download.
	import { untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api } from '$lib/api';
	import { fleet } from '$lib/app/fleet.svelte';
	import type { SnapshotQuery } from '$lib/domain';
	import { to } from '$lib/core/urls';
	import { I } from '$lib/design/icons';
	import { t } from '$lib/i18n/index.svelte';
	import { fromParams, toParams } from '$lib/artifacts-ui/query';
	import { SnapshotPages } from '$lib/artifacts-ui/snapshotPages.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import PageHeader from '$lib/ui/PageHeader.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import FileViewer from './FileViewer.svelte';
	import { ReviewFiles, type DocCache } from './files.svelte';

	let { id, project }: { id: string; project?: string } = $props();

	// The list's filters, as the URL holds them; a workshop's is always sent.
	const query = $derived.by<SnapshotQuery>(() => {
		const q = fromParams(page.url.searchParams);
		if (project) delete q.project;
		return q;
	});
	const params = $derived(toParams(query, project ? { omit: ['project'] } : {}));
	const listHref = $derived(project ? to.workshopArtifacts(project, params) : to.artifacts(params));
	/** Previous / next and the viewer's own steps stay one history entry: one
	 *  Back returns to the list. */
	const open = (snapshotId: string) =>
		void goto(
			project ? to.workshopArtifact(project, snapshotId, params) : to.artifact(snapshotId, params),
			{ replaceState: true, keepFocus: true, noScroll: true }
		);

	const pages = new SnapshotPages();
	const sent = $derived<SnapshotQuery>(project ? { ...query, project } : query);
	// One list per distinct query: previous / next keep the pages loaded.
	const key = $derived(toParams(sent).toString());
	$effect(() => {
		void key;
		untrack(() => void pages.first(sent));
	});

	/** What can be opened: the stored rows loaded, in the list's order. */
	const openable = $derived(pages.rows.filter((r) => r.stored));
	const at = $derived(openable.findIndex((r) => r.id === id));
	const row = $derived(at < 0 ? undefined : openable[at]);
	const last = $derived(at === openable.length - 1);
	const listed = $derived(pages.rows.some((r) => r.id === id));
	/** Listed but gone, or nowhere in the list once it ends. */
	const missing = $derived(
		!pages.loading && !pages.error && (listed ? !row : !pages.next && !pages.moreError)
	);

	// Next past the loaded rows loads on (pages of gone rows only included)
	// until a stored one follows, the list ends, a page fails, or the id moves.
	async function step(d: 1 | -1) {
		const from = id;
		if (d === 1) while (id === from && last) if (!(await pages.loadMore())) return;
		const next = id === from ? openable[at + d] : undefined;
		if (next) open(next.id);
	}

	// An artifact past the loaded pages (a reload, a link from a run): load on
	// until it is listed, the list ends, a page fails, or the id moves on.
	let seeking = $state(false);
	async function seek(target: string) {
		seeking = true;
		try {
			while (id === target && !pages.rows.some((r) => r.id === target))
				if (!(await pages.loadMore())) return;
		} finally {
			seeking = false;
		}
	}
	$effect(() => {
		const target = id;
		if (seeking || pages.loading || !pages.next || pages.moreError || listed) return;
		untrack(() => void seek(target));
	});

	// One viewer per row set, opened on the row the URL names; previous /
	// next and the viewer's own steps move within it. Every set shares what
	// was read (another page loaded: nothing is fetched twice).
	const shown = $derived(!!row);
	const docs: DocCache = new Map();
	const set = $derived.by(() =>
		shown ? new ReviewFiles({ snapshots: openable, open: untrack(() => id) }, docs) : null
	);
	let ready = $state<ReviewFiles | null>(null);
	// An older set's init can land after a newer one's: only the current set
	// becomes ready.
	$effect(() => {
		const s = set;
		if (s)
			untrack(
				() =>
					void s.init().then(() => {
						if (s === set) ready = s;
					})
			);
	});
	// The URL moves the viewer (previous / next) …
	$effect(() => {
		const r = row;
		const s = ready;
		if (s && r && s === set && untrack(() => s.file?.snapshotId) !== r.id)
			void s.open(s.pathOf(r.id));
	});
	// … and the viewer's own steps (its list, j/k) move the URL.
	$effect(() => {
		const snapshotId = ready?.file?.snapshotId;
		if (ready === set && snapshotId && snapshotId !== untrack(() => id)) open(snapshotId);
	});

	const crumbs = $derived([
		{ label: t('nav.desk'), href: to.desk() },
		...(project
			? [
					{ label: t('page.workshops.title'), href: to.workshops() },
					{ label: fleet.projectName(project), href: to.workshop(project) }
				]
			: []),
		{ label: t('page.artifacts.title'), href: listHref },
		{ label: row?.filename ?? '…' }
	]);
</script>

<PageHeader {crumbs} title={row?.filename ?? t('page.artifacts.title')}>
	{#snippet actions()}
		<a class="btn wide-only" href={listHref}>{I.back} {t('artifacts.viewer.back')}</a>
	{/snippet}
</PageHeader>

{#if row && set}
	<FileViewer {set}>
		{#snippet actions(f)}
			<span class="acts">
				<button
					class="btn-icon btn-sm"
					aria-label={t('artifacts.viewer.prev')}
					title={t('artifacts.viewer.prev')}
					disabled={at <= 0}
					onclick={() => step(-1)}>{I.back}</button
				>
				<button
					class="btn-icon btn-sm"
					aria-label={t('artifacts.viewer.next')}
					title={t('artifacts.viewer.next')}
					disabled={last && !pages.next}
					onclick={() => step(1)}>{I.forward}</button
				>
				{#if f.snapshotId}
					<a class="btn btn-sm" href={api.files.snapshotUrl(f.snapshotId, true)} download
						>{t('artifacts.viewer.download')}</a
					>
				{/if}
				<a class="btn btn-sm wide-only" href={to.run(row.runId)}>{t('artifacts.viewer.run')}</a>
			</span>
		{/snippet}
	</FileViewer>
{:else}
	<div class="page glass">
		{#if pages.error}
			<ErrorCard
				cause={t('artifacts.loadError')}
				detail={pages.error}
				onretry={() => pages.first()}
			/>
		{:else if pages.moreError && !listed}
			<ErrorCard
				cause={t('artifacts.loadError')}
				detail={pages.moreError}
				onretry={() => pages.loadMore()}
			/>
		{:else if missing}
			<EmptyState title={t('artifacts.viewer.missing')} text={t('artifacts.viewer.missingText')}>
				<a class="btn btn-primary" href={listHref}>{t('artifacts.viewer.back')}</a>
			</EmptyState>
		{:else}
			<Skeleton pane lines={8} />
		{/if}
	</div>
{/if}

<style>
	.acts {
		display: inline-flex;
		align-items: center;
		gap: 4px;
	}
	@media (max-width: 760px) {
		.acts {
			gap: 8px;
		}
	}
</style>
