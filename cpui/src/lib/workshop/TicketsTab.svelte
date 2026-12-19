<script lang="ts">
	// Workshop tickets tab (DESIGN 7.6): the workshop's source, read live.
	// Tickets are written here only on the internal tracker; a remote one
	// takes new issues itself, so the tab links to it instead. The person's
	// saved views are tabs beside All (?tab=tickets&view=), the same views
	// as the Tickets page's: the page's workshop is the one read, whichever
	// a view names, and a view started here names it.
	import { page } from '$app/state';
	import { fleet } from '$lib/app/fleet.svelte';
	import { to } from '$lib/core/urls';
	import type { Project } from '$lib/domain';
	import type { ViewFilters } from '$lib/domain/view';
	import { t } from '$lib/i18n/index.svelte';
	import NewTicketLink from '$lib/tickets/NewTicketLink.svelte';
	import TicketFilterEditor from '$lib/tickets/TicketFilterEditor.svelte';
	import TicketList from '$lib/tickets/TicketList.svelte';
	import Callout from '$lib/ui/Callout.svelte';
	import HeaderAction from '$lib/ui/HeaderAction.svelte';
	import { ActiveView } from '$lib/views/activeView.svelte';
	import ManageViews from '$lib/views/ManageViews.svelte';
	import ViewGate from '$lib/views/ViewGate.svelte';
	import ViewSheet from '$lib/views/ViewSheet.svelte';
	import ViewTabs from '$lib/views/ViewTabs.svelte';

	let { project }: { project: Project } = $props();

	const active = new ActiveView(
		'tickets',
		() => page.url.searchParams.get('view') ?? '',
		(id) => to.workshop(project.id, 'tickets', { view: id })
	);
	const views = active.store;
	$effect(() => {
		void views.load();
	});

	const view = $derived(active.view);
	// This workshop is read: the view's own is left out, not set to this
	// one, so All stays a list with no filter.
	const viewFilters = $derived<ViewFilters>({ ...view?.filters, workshop: undefined });
	// Another workshop the view names, which this page reads in its place.
	const other = $derived(
		view?.filters.workshop && view.filters.workshop !== project.id ? view.filters.workshop : ''
	);
	// The search the list shows: on All, it saves as a view of this workshop.
	let search = $state('');
	const text = $derived(search.trim());
</script>

<!-- A phone has it at the list's filter row, beside Refresh. -->
<HeaderAction>
	<NewTicketLink {project} label={t('workshop.tickets.new')} cls="btn-primary btn-lg wide-only" />
</HeaderAction>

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
<ViewGate
	pending={active.pending}
	failed={active.failed}
	error={views.error}
	onretry={() => void views.load()}
>
	<TicketList projectId={project.id} {viewFilters} bind:search>
		{#snippet action()}
			<NewTicketLink
				{project}
				label={t('workshop.tickets.new')}
				cls="btn-primary page-action phone-only"
			/>
		{/snippet}
		{#snippet empty()}
			<NewTicketLink {project} label={t('workshop.tickets.new')} cls="btn-primary" />
		{/snippet}
	</TicketList>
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
		<TicketFilterEditor {filters} {onchange} projectId={project.id} />
	{/snippet}
</ViewSheet>
<ManageViews store={views} bind:open={active.manageOpen} ondeleted={active.ondeleted} />
