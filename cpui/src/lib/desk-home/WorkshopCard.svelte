<script lang="ts">
	// A workshop on the desk (DESIGN 7.2/7.3): its live runs (state dot, title
	// over "state · stage", stage-type chip, elapsed over cost), its last
	// finished runs with their MR, and a way to its tickets (read live from
	// its source, so not counted here). Rows slide into their new
	// places on the spring when the list reorders.
	import { flip } from 'svelte/animate';
	import { t } from '$lib/i18n/index.svelte';
	import { to } from '$lib/core/urls';
	import { fmtCost, fmtDuration } from '$lib/core/format';
	import type { Project, Run } from '$lib/domain';
	import StageChip from '$lib/ui/StageChip.svelte';
	import { ms, spring } from '$lib/ui/motion';
	import RunRow from '$lib/run/RunRow.svelte';
	import WorkshopName from '$lib/app/WorkshopName.svelte';
	import NewTicketLink from '$lib/tickets/NewTicketLink.svelte';
	import { runFacts, stageType } from '$lib/run/runfacts.svelte';
	import { viewport } from '$lib/ui/viewport.svelte';

	let {
		project,
		live,
		finished = [],
		liveTotal,
		pings = 0,
		now
	}: {
		project: Project;
		/** Live runs to show (after the desk filter). */
		live: Run[];
		/** The last finished runs (completed / failed). */
		finished?: Run[];
		/** All live runs of the workshop, for the head summary. */
		liveTotal: number;
		pings?: number;
		now: number;
	} = $props();

	const stageLine = (r: Run) =>
		r.state === 'provisioning'
			? t('deskhome.card.starting')
			: r.state === 'pending'
				? t('deskhome.card.queued')
				: (r.currentStage ?? '—');
	// The attempt is a desk's extra: a phone says the state and the stage.
	const detail = (r: Run, attempt: number | undefined) =>
		stageLine(r) +
		(attempt && !viewport.phone ? ` · ${t('deskhome.card.attempt', { n: attempt })}` : '');
	const move = { duration: ms('--dur-spring', 450), easing: spring };
</script>

<article class="wc glass pane">
	<header class="head">
		<span class="nm"><WorkshopName projectId={project.id} idle={liveTotal === 0} link /></span>
		<span class="sum">
			{liveTotal
				? t('deskhome.card.live', { count: liveTotal })
				: t('deskhome.card.idle')}{#if pings}{' · '}<span class="hue-attention"
					>{t('deskhome.card.pings', { count: pings })}</span
				>{/if}
		</span>
	</header>

	{#each live as r (r.id)}
		{@const f = runFacts(r)}
		{@const st = stageType(r)}
		<div animate:flip={move}>
			<RunRow run={r} detail={detail(r, f.attempt)}>
				{#snippet trailing()}
					<!-- The stage's kind, elapsed and cost: the state says enough on a phone. -->
					<span class="tr wide-only">
						{#if st}<StageChip type={st} />{/if}
						<span class="nums">
							<span>{fmtDuration(now - new Date(r.createdAt).getTime())}</span>
							<span class="faint">{fmtCost(f.cost)}</span>
						</span>
					</span>
				{/snippet}
			</RunRow>
		</div>
	{/each}

	{#if finished.length}
		<div class="pane-sub">{t('deskhome.card.lastFinished')}</div>
		{#each finished as r (r.id)}
			<div animate:flip={move}><RunRow run={r} variant="finished" /></div>
		{/each}
	{/if}

	<footer class="pane-foot">
		<a class="tk" href={to.tickets({ project: project.id })}>{t('deskhome.card.tickets')}</a>
		<span class="spacer"></span>
		<NewTicketLink {project} label={t('deskhome.card.newTicket')} cls="btn-sm" />
	</footer>
</article>

<style>
	.wc {
		display: flex;
		flex-direction: column;
		min-width: 0;
		height: 100%;
	}
	.head {
		display: flex;
		align-items: center;
		gap: 9px;
		padding: 11px 14px;
	}
	.nm {
		flex: 1;
		min-width: 0;
		display: flex;
	}
	/* The workshop's name is the card's title. */
	.nm :global(.wn) {
		font-size: var(--fs-body);
		font-weight: 600;
		color: var(--text);
	}
	.sum {
		font-size: var(--fs-meta);
		color: var(--text-muted);
		white-space: nowrap;
	}
	.tr {
		display: flex;
		align-items: center;
		gap: 10px;
	}
	.nums {
		font-family: var(--font-code);
		font-size: var(--fs-id);
		color: var(--text-muted);
		text-align: right;
		white-space: nowrap;
		display: flex;
		flex-direction: column;
		line-height: 1.3;
	}
	.pane-foot {
		margin-top: auto;
		padding: 8px 10px 8px 14px;
		font-size: var(--fs-label);
	}
	.pane-foot > a:first-child {
		color: var(--text-muted);
	}
	@media (pointer: coarse) {
		.tk {
			display: inline-flex;
			align-items: center;
			min-height: var(--hit);
		}
	}
</style>
