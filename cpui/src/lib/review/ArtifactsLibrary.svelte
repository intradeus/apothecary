<script lang="ts">
	// The artifacts library as a page: the browser, its filters and sort in
	// the URL (a link or a reload keeps them), and the artifact named by
	// ?open= read in the file viewer, read-only: previous / next through the
	// listed artifacts (loading the next page at the end of the loaded ones),
	// a download, a link to its run, a close. A gone artifact (its content
	// expired) can't be opened. On a workshop's tab (`project`) the URL keeps
	// that tab and never names the workshop.
	import { untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api } from '$lib/api';
	import type { SnapshotQuery, SnapshotRow } from '$lib/domain';
	import { to } from '$lib/core/urls';
	import { I } from '$lib/design/icons';
	import { t } from '$lib/i18n/index.svelte';
	import ArtifactsBrowser from '$lib/artifacts-ui/ArtifactsBrowser.svelte';
	import { fromParams, toParams } from '$lib/artifacts-ui/query';
	import FileViewer from './FileViewer.svelte';
	import { ReviewFiles, type DocCache } from './files.svelte';

	let { project }: { project?: string } = $props();

	const read = (url: URL): SnapshotQuery => {
		const q = fromParams(url.searchParams);
		if (project) delete q.project;
		return q;
	};

	let query = $state<SnapshotQuery>(read(page.url));
	let rows = $state<SnapshotRow[]>([]);
	let browser = $state<ArtifactsBrowser | null>(null);

	const openId = $derived(page.url.searchParams.get('open') ?? '');
	/** What can be opened: the stored rows loaded, in the list's order. */
	const openable = $derived(rows.filter((r) => r.stored));
	const at = $derived(openable.findIndex((r) => r.id === openId));
	const row = $derived(at < 0 ? undefined : openable[at]);

	const href = (q: SnapshotQuery, open: string) => {
		const p = toParams(q, project ? { omit: ['project'] } : {});
		if (open) p.set('open', open);
		return project ? to.workshopArtifacts(project, p) : to.artifacts(p);
	};
	const nav = (url: string) => goto(url, { replaceState: true, keepFocus: true, noScroll: true });

	// The URL follows the query (a filter changed) …
	$effect(() => {
		const url = href(
			query,
			untrack(() => openId)
		);
		if (url !== untrack(() => href(read(page.url), openId))) void nav(url);
	});
	// … and the query follows the URL (a link, the back button).
	$effect(() => {
		const q = read(page.url);
		if (toParams(q).toString() !== untrack(() => toParams(query).toString())) query = q;
	});

	const open = (id: string) => void nav(href(query, id));

	/** The rows a load-more found nothing past: next stops there. */
	let exhausted = $state<SnapshotRow[] | null>(null);
	const last = $derived(at === openable.length - 1);

	async function step(d: 1 | -1) {
		if (d === 1 && last) {
			const loaded = rows;
			if (!(await browser?.loadMore())) {
				exhausted = loaded;
				return;
			}
		}
		const next = openable[at + d];
		if (next) open(next.id);
	}

	// A link to an artifact past the loaded pages (a reload, a shared link):
	// load on until it is listed, the list ends, or the link moves on. A list
	// loaded again (a filter changed) is looked through again.
	let seeking = $state(false);
	async function seek(id: string) {
		seeking = true;
		try {
			while (openId === id && !rows.some((r) => r.id === id)) {
				const loaded = rows;
				if (!(await browser?.loadMore())) {
					exhausted = loaded;
					return;
				}
			}
		} finally {
			seeking = false;
		}
	}
	$effect(() => {
		const id = openId;
		if (!id || seeking || !rows.length || exhausted === rows || rows.some((r) => r.id === id))
			return;
		untrack(() => void seek(id));
	});

	// One viewer per row set, opened on the row the URL names; prev/next and
	// the viewer's own steps move within it. Every set shares what was read
	// (another page loaded, a filter changed: nothing is fetched twice).
	const shown = $derived(!!row);
	const docs: DocCache = new Map();
	const set = $derived.by(() =>
		shown ? new ReviewFiles({ snapshots: openable, open: untrack(() => openId) }, docs) : null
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
	// The URL moves the viewer (prev/next) …
	$effect(() => {
		const r = row;
		const s = ready;
		if (s && r && s === set && untrack(() => s.file?.snapshotId) !== r.id)
			void s.open(s.pathOf(r.id));
	});
	// … and the viewer's own steps (its list, j/k) move the URL.
	$effect(() => {
		const id = ready?.file?.snapshotId;
		if (ready === set && id && id !== untrack(() => openId)) open(id);
	});
</script>

{#if row && set}
	<div class="viewer">
		<FileViewer {set} embedded>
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
						disabled={last && exhausted === rows}
						onclick={() => step(1)}>{I.forward}</button
					>
					{#if f.snapshotId}
						<a class="btn btn-sm" href={api.files.snapshotUrl(f.snapshotId, true)} download
							>{t('artifacts.viewer.download')}</a
						>
					{/if}
					<a class="btn btn-sm" href={to.run(row.runId)}>{t('artifacts.viewer.run')}</a>
					<button
						class="btn-icon btn-sm"
						aria-label={t('artifacts.viewer.close')}
						title={t('artifacts.viewer.close')}
						onclick={() => open('')}>{I.close}</button
					>
				</span>
			{/snippet}
		</FileViewer>
	</div>
{/if}
<ArtifactsBrowser bind:this={browser} bind:query bind:rows {project} onopen={(r) => open(r.id)} />

<style>
	.viewer {
		display: flex;
		flex-direction: column;
		min-height: 0;
		margin-bottom: 14px;
	}
	.acts {
		display: inline-flex;
		align-items: center;
		gap: 4px;
	}
</style>
