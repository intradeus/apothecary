<!-- Tickets (DESIGN 7.6): one workshop's source, read live. A ticket belongs
     to no workshop, so the list needs one picked (?project=, else the
     active view's, else the first). The person's saved views are tabs
     beside All (?view=); a view's workshop applies to the picker until the
     picker is changed. On All, the search and the workshop picked save as
     a view. -->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { to } from '$lib/core/urls';
	import { fleet } from '$lib/app/fleet.svelte';
	import { filtersEmpty, tidy, type View, type ViewFilters } from '$lib/domain/view';
	import NewWorkshopLink from '$lib/workshop/NewWorkshopLink.svelte';
	import { t } from '$lib/i18n/index.svelte';
	import NewTicketLink from '$lib/tickets/NewTicketLink.svelte';
	import TicketFilterEditor from '$lib/tickets/TicketFilterEditor.svelte';
	import TicketList from '$lib/tickets/TicketList.svelte';
	import Callout from '$lib/ui/Callout.svelte';
	import PageHeader from '$lib/ui/PageHeader.svelte';
	import Select, { type SelectOption } from '$lib/ui/Select.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import ManageViews from '$lib/views/ManageViews.svelte';
	import ViewSheet from '$lib/views/ViewSheet.svelte';
	import ViewTabs from '$lib/views/ViewTabs.svelte';
	import { ViewStore } from '$lib/views/views.svelte';

	const views = new ViewStore('tickets');
	$effect(() => {
		void views.load();
	});

	const viewId = $derived(page.url.searchParams.get('view') ?? '');
	const view = $derived(views.byId(viewId));
	// An id with no view of this person's behind it (deleted, mistyped): All.
	const viewGone = $derived(!!viewId && views.loaded && !views.error && !view);
	// A linked view is listed once the views are read, so the first read
	// already carries its workshop and filters; while they cannot be read,
	// nothing is listed in its place, unless the view is known all the same
	// (one saved here since).
	const viewPending = $derived(!!viewId && !views.loaded);
	const viewFailed = $derived(!!viewId && views.loaded && !!views.error && !view);
	const viewWorkshop = $derived(view?.filters.workshop ?? '');
	const asked = $derived(page.url.searchParams.get('project') ?? '');
	// The view's workshop is gone, and no picked one stands in for it.
	const workshopGone = $derived(
		!!viewWorkshop &&
			fleet.updatedAt !== null &&
			!fleet.projectById.has(viewWorkshop) &&
			!fleet.projectById.has(asked)
	);
	const project = $derived(
		fleet.projectById.get(asked) ?? fleet.projectById.get(viewWorkshop) ?? fleet.projects[0]
	);
	const source = $derived(project?.ticketSource);
	const options = $derived<SelectOption[]>(
		fleet.projects.map((p) => ({ value: p.id, label: p.name }))
	);

	// A view naming a workshop opens on it; another tab keeps the workshop
	// picked, never the one shown for none (the first, or a view's own).
	const href = (id?: string) =>
		to.tickets({
			project: views.byId(id)?.filters.workshop ? undefined : asked || undefined,
			view: id
		});
	const go = (url: string) =>
		void goto(url, { replaceState: true, keepFocus: true, noScroll: true });

	function setProject(id: string) {
		go(to.tickets({ project: id, view: view?.id }));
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
	// The search the list shows, and what All lists as a view's filters: it
	// and the workshop picked (the first, shown when none is, is no choice).
	let search = $state('');
	const allFilters = $derived<ViewFilters>(
		tidy({ workshop: fleet.projectById.has(asked) ? asked : '', text: search }) ?? {}
	);
	const ondeleted = (id: string) => id === viewId && go(href());
</script>

<svelte:head><title>{t('page.tickets.title')}</title></svelte:head>

{#snippet newTicket(cls: string)}
	{#if project}
		<NewTicketLink {project} label={t('page.desk.newTicket')} cls="btn-primary {cls}" />
	{/if}
{/snippet}

<PageHeader
	crumbs={[
		{ label: t('nav.desk'), href: to.desk() },
		...(project ? [{ label: project.name, href: to.workshop(project.id) }] : []),
		{ label: t('page.tickets.title') }
	]}
	title={t('page.tickets.title')}
	accent={t('page.tickets.accent')}
>
	{#snippet meta()}
		{#if source}<span>{t('page.tickets.from', { name: source.name })}</span>{/if}
		<span class="wide-only">{t('page.tickets.meta')}</span>
	{/snippet}
	<!-- A phone has it at the list's filter row, beside Refresh. -->
	{#snippet actions()}{@render newTicket('btn-lg wide-only')}{/snippet}
</PageHeader>

<div class="page glass">
	{#if fleet.updatedAt === null && fleet.error}
		<ErrorCard
			cause={t('page.tickets.loadError')}
			detail={fleet.error}
			onretry={() => void fleet.refresh()}
		/>
	{:else if fleet.updatedAt === null}
		<Skeleton pane lines={6} />
	{:else if !project}
		<EmptyState title={t('page.tickets.noWorkshop')} text={t('page.tickets.noWorkshopText')}>
			<NewWorkshopLink label={t('page.tickets.newWorkshop')} />
		</EmptyState>
	{:else}
		<ViewTabs
			views={views.views}
			active={view?.id ?? ''}
			{href}
			onnew={() => openSheet()}
			onmanage={() => (manageOpen = true)}
			onedit={() => openSheet(view)}
			onsaveas={filtersEmpty('tickets', allFilters)
				? undefined
				: () => openSheet(undefined, allFilters)}
		/>
		{#if views.error && !viewFailed}
			<Callout hue="warning">{t('filters.viewsError', { error: views.error })}</Callout>
		{/if}
		{#if viewGone}
			<Callout hue="warning">{t('filters.viewGone')}</Callout>
		{:else if workshopGone}
			<Callout hue="warning">{t('filters.workshopGone', { name: project.name })}</Callout>
		{/if}
		{#if viewPending}
			<Skeleton pane lines={6} />
		{:else if viewFailed}
			<ErrorCard
				cause={t('filters.viewLoadError')}
				detail={views.error}
				onretry={() => void views.load()}
			/>
		{:else}
			<TicketList projectId={project.id} viewFilters={view?.filters} bind:search>
				{#snippet filters()}
					<span class="sel">
						<Select
							label={t('page.tickets.workshop')}
							{options}
							value={project.id}
							onchange={setProject}
						/>
					</span>
				{/snippet}
				{#snippet empty()}{@render newTicket('')}{/snippet}
				{#snippet action()}{@render newTicket('page-action phone-only')}{/snippet}
			</TicketList>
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
				<TicketFilterEditor {filters} {onchange} projectId={project.id} />
			{/snippet}
		</ViewSheet>
		<ManageViews store={views} bind:open={manageOpen} {ondeleted} />
	{/if}
</div>

<style>
	/* A phone: TicketList shares its filter row between this and its own. */
	.sel {
		display: inline-block;
		min-width: 160px;
	}
</style>
