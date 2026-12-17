<script lang="ts">
	// One workshop's tickets, read live from its source a page at a time:
	// the active view's filters (or none, on All) sent to the tracker as its
	// own query, a search (sent on Enter, in place of the view's text), a
	// refresh that reads the tracker now rather than the cached copy, and
	// "Load more" while the tracker has another page. A filter the source
	// could not apply is named above the list, which shows what was.
	import type { Snippet } from 'svelte';
	import { untrack } from 'svelte';
	import { api } from '$lib/api';
	import type { TicketRow } from '$lib/domain';
	import { filtersEmpty, ticketParams, type Unapplied, type ViewFilters } from '$lib/domain/view';
	import { errorMessage } from '$lib/core/errors';
	import { I } from '$lib/design/icons';
	import { t } from '$lib/i18n/index.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import SearchInput from '$lib/ui/SearchInput.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import UnappliedNotice from '$lib/views/UnappliedNotice.svelte';
	import TicketTable, { type TicketCol } from './TicketTable.svelte';

	let {
		projectId,
		viewFilters = {},
		cols,
		filters,
		action,
		empty,
		search = $bindable('')
	}: {
		projectId: string;
		/** The active view's filters; none on All, which shows everything the
		 *  source covers, done tickets too. */
		viewFilters?: ViewFilters;
		cols?: TicketCol[];
		/** More of the page's filter row (a workshop picker), before the list's own. */
		filters?: Snippet;
		/** What to do about an empty source (write a ticket, open the tracker). */
		empty?: Snippet;
		/** The page's main action, at the row's end beside Refresh where the
		 * header leaves it out (a phone: mark it .phone-only). */
		action?: Snippet;
		/** The search the list shows (sent on Enter): the page reads it, to
		 *  save as a view what the list was filtered on. */
		search?: string;
	} = $props();

	let tickets = $state<TicketRow[] | null>(null);
	let next = $state('');
	let warnings = $state<Unapplied[]>([]);
	let error = $state('');
	let busy = $state<'' | 'load' | 'more'>('');
	let q = $state('');
	// A later load wins: an earlier answer landing after it is dropped.
	let seq = 0;

	const params = $derived(ticketParams({ ...viewFilters, text: search || viewFilters.text }));
	// What is read, as a value: a view handed over again unchanged reads nothing.
	const asked = $derived(JSON.stringify([projectId, params]));
	const filtered = $derived(!!search || !filtersEmpty('tickets', viewFilters));

	async function load(more = false, refresh = false) {
		const mine = ++seq;
		busy = more ? 'more' : 'load';
		error = '';
		try {
			const page = await api.projects.tickets(projectId, {
				...params,
				cursor: more ? next : undefined,
				refresh: refresh || undefined
			});
			if (mine !== seq) return;
			tickets = more ? [...(tickets ?? []), ...page.tickets] : page.tickets;
			next = page.next;
			warnings = page.warnings;
		} catch (e) {
			if (mine === seq) error = errorMessage(e);
		} finally {
			if (mine === seq) busy = '';
		}
	}

	// A new workshop, view, filter or search starts the list over.
	$effect(() => {
		void asked;
		untrack(() => {
			tickets = null;
			next = '';
			warnings = [];
			void load();
		});
	});
	// Clearing the box shows everything again without an Enter.
	$effect(() => {
		if (!q.trim()) untrack(() => (search = ''));
	});
</script>

<div class="filters">
	{@render filters?.()}
	<SearchInput
		bind:value={q}
		placeholder={t('tickets.list.search')}
		label={t('tickets.list.search')}
		onenter={(v) => (search = v.trim())}
	/>
	<span class="spacer"></span>
	<!-- A phone: its glyph alone, a square at the row's height. -->
	<button
		class="btn-sm refresh"
		aria-label={t('tickets.refresh')}
		title={t('tickets.refreshHelp')}
		disabled={busy !== ''}
		aria-busy={busy === 'load' && tickets !== null}
		onclick={() => load(false, true)}
		><span aria-hidden="true">{I.retry}</span>
		<span class="refresh-label">{t('tickets.refresh')}</span></button
	>
	{@render action?.()}
</div>

{#if error && !tickets}
	<ErrorCard cause={t('tickets.list.loadError')} detail={error} onretry={() => load()} />
{:else if !tickets}
	<Skeleton pane lines={6} />
{:else if tickets.length === 0 && !next && !filtered}
	<EmptyState title={t('filters.tickets.empty')} text={t('filters.tickets.emptyText')}>
		{@render empty?.()}
	</EmptyState>
{:else}
	<UnappliedNotice {warnings} />
	{#if tickets.length}
		<section class="pane">
			<TicketTable {projectId} {tickets} {cols} />
		</section>
	{:else if next}
		<!-- A page the tracker filtered to nothing is no answer yet: the
		     next one may match. -->
		<EmptyState
			compact
			title={t('tickets.list.noMatchYet')}
			text={t('tickets.list.noMatchYetText')}
		/>
	{:else}
		<EmptyState compact title={t('tickets.list.noMatch')} text={t('filters.tickets.noMatchText')} />
	{/if}
	{#if error}<ErrorCard
			cause={t('tickets.list.loadError')}
			detail={error}
			ondismiss={() => (error = '')}
		/>{/if}
	{#if next}
		<div class="more">
			<button disabled={busy !== ''} aria-busy={busy === 'more'} onclick={() => load(true)}
				>{t('tickets.list.more')}</button
			>
		</div>
	{/if}
{/if}

<style>
	.more {
		display: flex;
		justify-content: center;
	}
	/* A phone: two rows. The search alone first, then the page's selects (a
	   workshop picker, a .sel of its own) sharing the width, Refresh as its
	   glyph and the page's action at the end. */
	@media (max-width: 760px) {
		.filters > :global(.si) {
			order: -1;
		}
		.filters > :global(.sel) {
			flex: 1 1 0;
			min-width: 0;
		}
		.spacer {
			display: none;
		}
		.refresh {
			flex: none;
			width: var(--filter-h);
			padding: 0;
			font-size: var(--fs-title);
		}
		.refresh-label {
			position: absolute;
			width: 1px;
			height: 1px;
			margin: -1px;
			overflow: hidden;
			clip-path: inset(50%);
			white-space: nowrap;
		}
	}
</style>
