<!-- Merge requests (DESIGN 7.6): the other work item runs start on, beside
     tickets — every workshop's open ones on All. A row opens its page,
     where a run is started on it. ?project= keeps to one workshop; the
     person's saved views are tabs beside All (?view=), and a view's
     workshop applies to the picker until the picker is changed — to All
     as well (?project=*). On All, the search and the workshop picked save
     as a view. -->
<script lang="ts">
	import { page } from '$app/state';
	import { EVERY_WORKSHOP, to } from '$lib/core/urls';
	import { fleet } from '$lib/app/fleet.svelte';
	import { filtersEmpty, tidy, type ViewFilters } from '$lib/domain/view';
	import { t } from '$lib/i18n/index.svelte';
	import Callout from '$lib/ui/Callout.svelte';
	import PageHeader from '$lib/ui/PageHeader.svelte';
	import SearchInput from '$lib/ui/SearchInput.svelte';
	import MergeRequestList from '$lib/mrs/MergeRequestList.svelte';
	import MRFilterEditor from '$lib/mrs/MRFilterEditor.svelte';
	import WorkshopFilter from '$lib/shell/WorkshopFilter.svelte';
	import { ActiveView } from '$lib/views/activeView.svelte';
	import ManageViews from '$lib/views/ManageViews.svelte';
	import ViewGate from '$lib/views/ViewGate.svelte';
	import ViewSheet from '$lib/views/ViewSheet.svelte';
	import ViewTabs from '$lib/views/ViewTabs.svelte';

	// A view naming a workshop opens on it; another tab keeps the workshop
	// picked, never the one shown for none (a view's own).
	const active: ActiveView = new ActiveView(
		'merge_requests',
		() => page.url.searchParams.get('view') ?? '',
		(id) =>
			to.mergeRequests({
				project: views.byId(id)?.filters.workshop ? undefined : asked || undefined,
				view: id
			})
	);
	const views = active.store;
	$effect(() => {
		void views.load();
	});

	let q = $state('');
	let count = $state(0);
	const view = $derived(active.view);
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

	// All picked over a view's own workshop is said, or the view's comes back.
	function setProject(id: string) {
		const project = id || (viewWorkshop ? EVERY_WORKSHOP : undefined);
		active.go(to.mergeRequests({ project, view: view?.id }));
	}

	// What All lists, as a view's filters: the search and the workshop.
	const allFilters = $derived<ViewFilters>(tidy({ workshop: projectFilter, text: q.trim() }) ?? {});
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
		href={active.href}
		onnew={() => active.openNew()}
		onmanage={() => (active.manageOpen = true)}
		onedit={() => active.openSheet(view)}
		onsaveas={filtersEmpty('merge_requests', allFilters)
			? undefined
			: () => active.openSheet(undefined, allFilters)}
	/>
	{#if views.error && !active.failed}
		<Callout hue="warning">{t('filters.viewsError', { error: views.error })}</Callout>
	{/if}
	{#if active.gone}
		<Callout hue="warning">{t('filters.viewGone')}</Callout>
	{:else if workshopGone}
		<Callout hue="warning">{t('filters.workshopGoneAll')}</Callout>
	{/if}
	<div class="filters">
		<SearchInput bind:value={q} placeholder={t('filters.mrs.search')} />
		<WorkshopFilter value={projectFilter} onchange={setProject} />
	</div>
	<ViewGate
		pending={active.pending}
		failed={active.failed}
		error={views.error}
		onretry={() => void views.load()}
	>
		<MergeRequestList
			projectId={projectFilter}
			viewFilters={view?.filters}
			query={q}
			bind:count
			onclear={() => {
				q = '';
				active.go(to.mergeRequests());
			}}
		/>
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
			<MRFilterEditor {filters} {onchange} projectId={projectFilter} />
		{/snippet}
	</ViewSheet>
	<ManageViews store={views} bind:open={active.manageOpen} ondeleted={active.ondeleted} />
</div>
