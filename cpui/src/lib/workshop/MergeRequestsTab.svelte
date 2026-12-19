<script lang="ts">
	// Workshop merge requests tab: every repository's merge requests — what
	// the repository integration brings in — and the runs done on each:
	// open ones on All, what the active view asks for on a view. The
	// person's saved views are tabs beside All (?tab=mrs&view=), the same
	// views as the Merge requests page's: the page's workshop is the one
	// read, whichever a view names, and a view started here names it. One
	// stacked on another (it targets that one's branch) says so, here and
	// when a run is started on it: what it merges lands in that branch. Each
	// configuration of the workshop whose flow starts on a merge request
	// (operates_on: merge_request) starts on one from here, the workshop's
	// default for merge requests first; which, and so what the run does, is
	// the person's pick. A merge request belongs to no ticket: its runs are
	// the ones with it in their data, and its page (title link) is where a
	// run is started with every option.
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { errorMessage } from '$lib/core/errors';
	import { t } from '$lib/i18n/index.svelte';
	import { api } from '$lib/api';
	import { fleet } from '$lib/app/fleet.svelte';
	import {
		defaultFor,
		projectCan,
		type Configuration,
		type ConfigurationDefault,
		type MergeRequestRow,
		type Project
	} from '$lib/domain';
	import type { ViewFilters } from '$lib/domain/view';
	import { to } from '$lib/core/urls';
	import Callout from '$lib/ui/Callout.svelte';
	import Popover from '$lib/ui/Popover.svelte';
	import SearchInput from '$lib/ui/SearchInput.svelte';
	import { toast } from '$lib/ui/toast.svelte';
	import TransportIcon from '$lib/ui/TransportIcon.svelte';
	import { ActiveView } from '$lib/views/activeView.svelte';
	import ManageViews from '$lib/views/ManageViews.svelte';
	import ViewGate from '$lib/views/ViewGate.svelte';
	import ViewSheet from '$lib/views/ViewSheet.svelte';
	import ViewTabs from '$lib/views/ViewTabs.svelte';
	import MergeRequestList from '$lib/mrs/MergeRequestList.svelte';
	import MRFilterEditor from '$lib/mrs/MRFilterEditor.svelte';

	let {
		project,
		configurations,
		defaults
	}: {
		project: Project;
		/** null while loading (or when they could not be listed). */
		configurations: Configuration[] | null;
		defaults: ConfigurationDefault[] | null;
	} = $props();

	/** Starting a run on a merge request needs run:operate. */
	const canOperate = $derived(projectCan(project, 'run:operate'));

	const active = new ActiveView(
		'merge_requests',
		() => page.url.searchParams.get('view') ?? '',
		(id) => to.workshop(project.id, 'mrs', { view: id })
	);
	const views = active.store;
	$effect(() => {
		void views.load();
	});

	const view = $derived(active.view);
	// This workshop is read: the view's own is left out. Its repository
	// keeps to that one of this workshop's, if it has one by that name.
	const viewFilters = $derived<ViewFilters>({ ...view?.filters, workshop: undefined });
	// Another workshop the view names, which this page reads in its place.
	const other = $derived(
		view?.filters.workshop && view.filters.workshop !== project.id ? view.filters.workshop : ''
	);
	// Open is what All lists; a view may ask for merged, closed or any.
	const open = $derived(!view?.filters.mrs?.state);
	let q = $state('');
	let count = $state(0);
	const text = $derived(q.trim());
	let list = $state<ReturnType<typeof MergeRequestList>>();

	// What can start on a merge request: every configuration whose flow
	// starts on one, the default first, then by name.
	const defaultId = $derived(defaultFor(defaults ?? [], 'merge_request')?.configurationId);
	const starts = $derived(
		(configurations ?? [])
			.filter((c) => c.operatesOn === 'merge_request')
			.sort(
				(a, b) =>
					Number(b.id === defaultId) - Number(a.id === defaultId) || a.name.localeCompare(b.name)
			)
	);

	/** A row of one of the workshop's repositories: '' is the primary. */
	type Item = { repo: string; row: MergeRequestRow };
	// The one a run is starting on, as repo/iid: iids repeat across repositories.
	let busy = $state<string | null>(null);
	const key = (it: Item) => `${it.repo}/${it.row.mr.iid}`;

	// The configuration picker, anchored on the row's button.
	let pickFor = $state<Item | null>(null);
	let pickOpen = $state(false);
	let anchor = $state<HTMLElement | null>(null);
	function pick(it: Item, ev: MouseEvent) {
		pickFor = it;
		anchor = ev.currentTarget as HTMLElement;
		pickOpen = true;
	}

	async function start(it: Item, c: Configuration) {
		pickOpen = false;
		if (busy !== null) return;
		busy = key(it);
		const iid = it.row.mr.iid;
		try {
			const started = await api.projects.startRunOnMR(project.id, iid, {
				configuration: c.id,
				...(it.repo ? { repo: it.repo } : {})
			});
			toast(t('workshop.mrs.started', { name: c.name, iid: String(iid) }), {
				action: { label: t('workshop.mrs.openRun'), run: () => void goto(to.run(started.runId)) }
			});
			await list?.reload();
		} catch (e) {
			toast(errorMessage(e));
		} finally {
			busy = null;
		}
	}
</script>

<p class="lede wide-only">{t('workshop.mrs.lede')}</p>

{#if configurations && !starts.length}
	<div class="help hue-warning">{t('workshop.mrs.noConfiguration')}</div>
{/if}

<ViewTabs
	views={views.views}
	active={view?.id ?? ''}
	href={active.href}
	onnew={() => active.openNew({ workshop: project.id })}
	onmanage={() => (active.manageOpen = true)}
	onedit={() => active.openSheet(view)}
	onsaveas={text ? () => active.openSheet(undefined, { workshop: project.id, text }) : undefined}
/>
{#if views.error && !active.failed}
	<Callout hue="warning">{t('filters.viewsError', { error: views.error })}</Callout>
{/if}
{#if active.gone}
	<Callout hue="warning">{t('filters.viewGone')}</Callout>
{:else if other && fleet.projectById.has(other)}
	<Callout>
		{t('views.otherWorkshop', { workshop: fleet.projectName(other), here: project.name })}
	</Callout>
{:else if other && fleet.updatedAt !== null}
	<Callout hue="warning">{t('filters.workshopGone', { name: project.name })}</Callout>
{/if}
<div class="filters">
	<SearchInput bind:value={q} placeholder={t('filters.mrs.search')} />
	<span class="muted small"
		>{open ? t('page.mr.count', { count }) : t('filters.mrs.count', { count })}</span
	>
</div>
<ViewGate
	pending={active.pending}
	failed={active.failed}
	error={views.error}
	onretry={() => void views.load()}
>
	<MergeRequestList
		bind:this={list}
		projectId={project.id}
		{viewFilters}
		query={q}
		bind:count
		onclear={() => {
			q = '';
			active.go(to.workshop(project.id, 'mrs'));
		}}
	>
		{#snippet action({ repo, row })}
			<button
				class="btn-sm"
				disabled={!canOperate || !starts.length || busy !== null}
				aria-busy={busy === key({ repo, row })}
				title={!canOperate
					? t('common.needsPermission')
					: starts.length
						? ''
						: t('workshop.mrs.noConfiguration')}
				onclick={(ev) => pick({ repo, row }, ev)}
				><TransportIcon kind="play" /> {t('workshop.mrs.start')}</button
			>
		{/snippet}
	</MergeRequestList>
</ViewGate>
<ViewSheet
	store={views}
	bind:open={active.sheetOpen}
	view={active.editing}
	filters={active.startFrom}
	fresh={active.fresh}
	onsaved={active.onsaved}
	ondeleted={active.ondeleted}
>
	{#snippet editor({ filters, onchange })}
		<MRFilterEditor {filters} {onchange} projectId={project.id} />
	{/snippet}
</ViewSheet>
<ManageViews store={views} bind:open={active.manageOpen} ondeleted={active.ondeleted} />

<Popover {anchor} bind:open={pickOpen} placement="below-end" portal>
	<div class="pickbox">
		{#if pickFor?.row.stackedOn}
			<span class="help hue-warning small"
				>{t('workshop.mrs.stackedPick', {
					iid: String(pickFor.row.mr.iid),
					base: String(pickFor.row.stackedOn.iid),
					branch: pickFor.row.stackedOn.branch
				})}</span
			>
		{/if}
		<span class="muted faint small"
			>{t('workshop.mrs.pick', { iid: String(pickFor?.row.mr.iid ?? '') })}</span
		>
		{#each starts as c (c.id)}
			<button class="menu-item" onclick={() => pickFor && start(pickFor, c)}
				>{c.name}
				<span class="faint small"
					>{c.flowName}{#if c.id === defaultId}{` · ${t('workshop.mrs.default')}`}{/if}</span
				></button
			>
		{/each}
	</div>
</Popover>

<style>
	.pickbox {
		display: flex;
		flex-direction: column;
		gap: 2px;
		padding: 8px;
		min-width: 220px;
		max-width: 360px;
	}
	@media (max-width: 760px) {
		.pickbox {
			max-width: none;
		}
	}
</style>
