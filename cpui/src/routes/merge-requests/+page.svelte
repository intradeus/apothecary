<!-- Merge requests (DESIGN 7.6): the other work item runs start on, beside
     tickets — every workshop's open ones on All. A row opens its page,
     where a run is started on it. ?project= keeps to one workshop; the
     person's saved views are tabs beside All (?view=), and a view's
     workshop applies to the picker until the picker is changed — to All
     as well (?project=*). On All, the search and the workshop picked save
     as a view. -->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { EVERY_WORKSHOP, to } from '$lib/core/urls';
	import { fleet } from '$lib/app/fleet.svelte';
	import { filtersEmpty, tidy, type View, type ViewFilters } from '$lib/domain/view';
	import { t } from '$lib/i18n/index.svelte';
	import Callout from '$lib/ui/Callout.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import PageHeader from '$lib/ui/PageHeader.svelte';
	import SearchInput from '$lib/ui/SearchInput.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import MergeRequestList from '$lib/mrs/MergeRequestList.svelte';
	import MRFilterEditor from '$lib/mrs/MRFilterEditor.svelte';
	import WorkshopFilter from '$lib/shell/WorkshopFilter.svelte';
	import ManageViews from '$lib/views/ManageViews.svelte';
	import ViewSheet from '$lib/views/ViewSheet.svelte';
	import ViewTabs from '$lib/views/ViewTabs.svelte';
	import { ViewStore } from '$lib/views/views.svelte';

	const views = new ViewStore('merge_requests');
	$effect(() => {
		void views.load();
	});

	let q = $state('');
	let count = $state(0);
	const viewId = $derived(page.url.searchParams.get('view') ?? '');
	const view = $derived(views.byId(viewId));
	// An id with no view of this person's behind it (deleted, mistyped): All.
	const viewGone = $derived(!!viewId && views.loaded && !views.error && !view);
	// A linked view is listed once the views are read, so the first reads
	// already carry its workshop and filters; while they cannot be read,
	// nothing is listed in its place, unless the view is known all the same
	// (one saved here since).
	const viewPending = $derived(!!viewId && !views.loaded);
	const viewFailed = $derived(!!viewId && views.loaded && !!views.error && !view);
	const viewWorkshop = $derived(view?.filters.workshop ?? '');
	const asked = $derived(page.url.searchParams.get('project') ?? '');
	// The view's workshop is gone, and no picked one stands in for it.
	const workshopGone = $derived(
		!asked && !!viewWorkshop && fleet.updatedAt !== null && !fleet.projectById.has(viewWorkshop)
	);
	const projectFilter = $derived(
		asked === EVERY_WORKSHOP ? '' : asked || (workshopGone ? '' : viewWorkshop)
	);
	// Open is what All lists; a view may ask for merged, closed or any.
	const open = $derived(!view?.filters.mrs?.state);

	// A view naming a workshop opens on it; another tab keeps the workshop
	// picked, never the one shown for none (a view's own).
	const href = (id?: string) =>
		to.mergeRequests({
			project: views.byId(id)?.filters.workshop ? undefined : asked || undefined,
			view: id
		});
	const go = (url: string) =>
		void goto(url, { replaceState: true, keepFocus: true, noScroll: true });

	// All picked over a view's own workshop is said, or the view's comes back.
	function setProject(id: string) {
		const project = id || (viewWorkshop ? EVERY_WORKSHOP : undefined);
		go(to.mergeRequests({ project, view: view?.id }));
	}

	let sheetOpen = $state(false);
	let manageOpen = $state(false);
	// The view the sheet edits; none = a new one, from `startFrom`.
	let editing = $state<View | undefined>();
	let startFrom = $state<ViewFilters>({});
	function openSheet(v?: View, from: ViewFilters = {}) {
		editing = v;
		startFrom = v?.filters ?? from;
		sheetOpen = true;
	}
	// What All lists, as a view's filters: the search and the workshop.
	const allFilters = $derived<ViewFilters>(tidy({ workshop: projectFilter, text: q.trim() }) ?? {});
	const ondeleted = (id: string) => id === viewId && go(href());
</script>

<svelte:head><title>{t('page.mr.title')}</title></svelte:head>

<PageHeader
	crumbs={[
		{ label: t('nav.desk'), href: to.desk() },
		...(projectFilter
			? [{ label: fleet.projectName(projectFilter), href: to.workshop(projectFilter) }]
			: []),
		{ label: t('page.mr.title') }
	]}
	title={t('page.mr.title')}
	accent={t('page.mr.accent')}
>
	{#snippet meta()}
		<span>{open ? t('page.mr.count', { count }) : t('filters.mrs.count', { count })}</span>
		<span class="wide-only">{t('page.mr.meta')}</span>
	{/snippet}
</PageHeader>

<div class="page glass">
	<ViewTabs
		views={views.views}
		active={view?.id ?? ''}
		{href}
		onnew={() => openSheet()}
		onmanage={() => (manageOpen = true)}
		onedit={() => openSheet(view)}
		onsaveas={filtersEmpty('merge_requests', allFilters)
			? undefined
			: () => openSheet(undefined, allFilters)}
	/>
	{#if views.error && !viewFailed}
		<Callout hue="warning">{t('filters.viewsError', { error: views.error })}</Callout>
	{/if}
	{#if viewGone}
		<Callout hue="warning">{t('filters.viewGone')}</Callout>
	{:else if workshopGone}
		<Callout hue="warning">{t('filters.workshopGoneAll')}</Callout>
	{/if}
	<div class="filters">
		<SearchInput bind:value={q} placeholder={t('filters.mrs.search')} />
		<WorkshopFilter value={projectFilter} onchange={setProject} />
	</div>
	{#if viewPending}
		<Skeleton pane lines={6} />
	{:else if viewFailed}
		<ErrorCard
			cause={t('filters.viewLoadError')}
			detail={views.error}
			onretry={() => void views.load()}
		/>
	{:else}
		<MergeRequestList
			projectId={projectFilter}
			viewFilters={view?.filters}
			query={q}
			bind:count
			onclear={() => {
				q = '';
				go(to.mergeRequests());
			}}
		/>
	{/if}
	<ViewSheet
		store={views}
		bind:open={sheetOpen}
		view={editing}
		filters={startFrom}
		onsaved={(v) => go(href(v.id))}
		{ondeleted}
	>
		{#snippet editor({ filters, onchange })}
			<MRFilterEditor {filters} {onchange} projectId={projectFilter} />
		{/snippet}
	</ViewSheet>
	<ManageViews store={views} bind:open={manageOpen} {ondeleted} />
</div>
