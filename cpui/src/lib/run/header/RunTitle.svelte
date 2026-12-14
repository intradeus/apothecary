<script lang="ts">
	// The title block of the run's top bar: breadcrumb, a small title, a status
	// line. Context only; the windows hold the information.
	import { to } from '$lib/core/urls';
	import { fleet } from '$lib/app/fleet.svelte';
	import { t } from '$lib/i18n/index.svelte';
	import { ago, fmtAbs, fmtClockDuration, fmtCost, shortId } from '$lib/core/format';
	import { I } from '$lib/design/icons';
	import Breadcrumbs, { type Crumb } from '$lib/ui/Breadcrumbs.svelte';
	import StatusChip from '$lib/ui/StatusChip.svelte';
	import { configurationLabel } from '../configurationLabel';
	import { accentSplit } from '../derive';
	import type { RunStore } from '../store.svelte';

	let { rs }: { rs: RunStore } = $props();

	const run = $derived(rs.run!);
	const project = $derived(run.projectId ? fleet.projectById.get(run.projectId) : undefined);
	const sid = $derived(shortId(run.id));
	const [plain, accent] = $derived(accentSplit(run.title));
	const ticketKey = $derived(rs.ticket?.ticket.sourceKey || run.ticketKey);
	const crumbs = $derived<Crumb[]>([
		{ label: t('nav.desk'), href: to.desk() },
		...(run.projectId
			? [
					{
						label: project?.name ?? (rs.projectName || t('run.header.workshopFallback')),
						href: to.workshop(run.projectId)
					}
				]
			: []),
		{ label: sid, mono: true }
	]);
	// How long the batch has brewed: ticking while the run lives, stopped at
	// its last word once it ends (updatedAt for runs that never said one).
	const END = new Set(['run_completed', 'run_failed', 'run_abandoned']);
	const endedAt = $derived(
		rs.terminal ? (rs.events.findLast((e) => END.has(e.type))?.ts ?? run.updatedAt) : undefined
	);
	const brewed = $derived(
		fmtClockDuration(
			(endedAt ? new Date(endedAt).getTime() : rs.now) - new Date(run.createdAt).getTime()
		)
	);
	const active = $derived(!rs.terminal);
	// A manual stage hands the workspace over as surely as a hold does.
	const handed = $derived(rs.pendingPings.find((p) => p.type === 'manual'));
	const since = $derived(run.hold?.since ?? handed?.raisedAt ?? run.updatedAt);
</script>

<div class="title">
	<div class="crow">
		<Breadcrumbs {crumbs} />
		{#if run.ticketId}
			<span class="dot-sep">·</span>
			<a class="link" href={rs.ticketHref} title={rs.ticket?.ticket.title}
				>{ticketKey || t('run.header.ticket')} {I.external}</a
			>
		{/if}
		{#if run.adopted && run.projectId && !run.ticketId}
			<!-- Started on a merge request: that is its work item, not a ticket. -->
			<span class="dot-sep">·</span>
			<a
				class="link"
				href={to.mergeRequest(
					run.projectId,
					run.adopted.iid,
					run.adopted.repo && run.adopted.repo !== 'repo' ? run.adopted.repo : undefined
				)}
				title={run.adopted.title}>!{run.adopted.iid}</a
			>
		{/if}
		{#if run.ticketUrl}
			<a class="link wide-only" href={run.ticketUrl} target="_blank" rel="noreferrer"
				>{t('run.header.tracker')} {I.external}</a
			>
		{/if}
	</div>
	<!-- On a phone the status shares the title's line when both fit. -->
	<div class="trow">
		<h1 title={run.title}>
			{plain}{#if accent}{' '}<span class="accent">{accent}</span>{/if}
		</h1>
		<div class="status">
			<StatusChip
				state={run.state}
				archived={!!run.archivedAt}
				size="sm"
				suffix={run.state === 'failed'}
				capacityWait={!!run.capacityWait}
			/>
			{#if run.capacityWait && run.state === 'provisioning'}
				<!-- The scheduler's word on why: a desk's extra, the chip says enough on a phone. -->
				<span
					class="cw hue-warning truncate wide-only"
					title={t('ui.status.capacityWaitTitle', { message: run.capacityWait.message })}
					>{run.capacityWait.message}</span
				>
			{/if}
			{#if (run.hold || handed) && !rs.terminal}
				<span
					class="pill sm tint-attention"
					title={t('run.header.heldTitle', { ago: ago(since, rs.now) })}
					><span class="live-dot sm pulse hue-attention"></span>{t('run.header.held')}<span
						class="wide-only"
					>
						· <span class="tick">{fmtClockDuration(rs.now - new Date(since).getTime())}</span></span
					></span
				>
			{/if}
			<!-- On a phone the state says enough: no clock, cost, turns or setup. -->
			<span class="mono stats tick wide-only">
				<span
					class:hue-running={active}
					title={t('run.header.started', {
						at: fmtAbs(run.createdAt),
						ago: ago(run.createdAt, rs.now)
					})}>{brewed}</span
				>
				· {fmtCost(rs.totals.cost)} · {t('run.header.turns', { count: rs.totals.turns })}
			</span>
			{#if run.configuration}
				<span
					class="pill sm tint-accent wide-only"
					title={t('run.config.title', { name: run.configuration.name })}
					>{configurationLabel(run.configuration)}</span
				>
			{/if}
			{#if run.skillsets?.length}
				<span class="wide-only"
					><span class="sk" title={t('run.header.skillsets')}
						>{#each run.skillsets as p (p.id)}<span class="pill sm tint-muted"
								>{p.name} <span class="mono">v{p.seq}</span></span
							>{/each}</span
					></span
				>
			{/if}
		</div>
	</div>
</div>

<style>
	.title {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 3px;
	}
	.crow {
		display: flex;
		align-items: center;
		gap: 6px;
		min-width: 0;
		font-size: var(--fs-help);
		white-space: nowrap;
	}
	.crow :global(.bc) {
		flex: 0 1 auto;
		font-size: var(--fs-help);
	}
	.crow :global(.bc > *) {
		flex: 0 1 auto;
		min-width: 0;
	}
	.crow :global(.bc > .sep) {
		flex: none;
	}
	.dot-sep {
		color: var(--text-faint);
	}
	.crow .link {
		flex: none;
	}
	h1 {
		min-width: 0;
		font-size: var(--fs-mark);
		letter-spacing: var(--tr-run);
		line-height: 1.15;
		text-wrap: nowrap;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.trow {
		display: contents;
	}
	.status {
		display: flex;
		align-items: center;
		gap: 10px;
		min-width: 0;
		white-space: nowrap;
		overflow: hidden;
	}
	.stats {
		color: var(--text-muted);
	}
	.cw {
		min-width: 0;
		font-size: var(--fs-help);
	}
	.sk {
		display: inline-flex;
		gap: 4px;
	}
	/* Container queries on the run page's own width (the desk beside the
	 * sidebar), at the shared breakpoints. */
	@container runpage (max-width: 1000px) {
		.title {
			flex-basis: 100%;
		}
	}
	@container runpage (max-width: 760px) {
		h1 {
			white-space: normal;
			text-wrap: balance;
			display: -webkit-box;
			-webkit-box-orient: vertical;
			-webkit-line-clamp: 3;
			line-clamp: 3;
		}
		.status {
			flex-wrap: wrap;
			row-gap: 4px;
		}
	}
	/* A phone: the title and its state on one line when they fit, the state
	 * under the title when not; the crumbs stay one line above. */
	@media (max-width: 760px) {
		.title {
			gap: 2px;
		}
		.trow {
			display: flex;
			flex-wrap: wrap;
			align-items: center;
			gap: 4px 8px;
			min-width: 0;
		}
		h1 {
			flex: 0 1 auto;
		}
		.status {
			flex: none;
			max-width: 100%;
		}
	}
</style>
