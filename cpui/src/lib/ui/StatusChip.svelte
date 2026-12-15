<script lang="ts">
	import { t } from '$lib/i18n/index.svelte';
	// Run state chip (DESIGN 3.1). The workspace has its own badge: never merge
	// the two axes into one chip.
	import type { RunState } from '$lib/domain';
	import { stateHueClass, stateLabel } from '$lib/core/format';

	let {
		state,
		/** Show the lore suffix ("· brewing", "· batch spoiled"). */
		suffix = false,
		size = 'md',
		/** Just the dot (8px) with the state in a tooltip, for dense rows. */
		compact = false,
		/** The run is filed away: its outcome chip gets an "archived" marker. */
		archived = false,
		/** A provisioning run waiting for room on the cluster for its sandbox. */
		capacityWait = false
	}: {
		state: RunState;
		suffix?: boolean;
		size?: 'sm' | 'md';
		compact?: boolean;
		archived?: boolean;
		capacityWait?: boolean;
	} = $props();

	const waiting = $derived(capacityWait && state === 'provisioning');

	// DESIGN 3.1: a tinted .pill per state; waiting is the solid sky .t-hot.
	const tone = $derived(
		waiting
			? 'tint-warning'
			: (
					{
						pending: 'tint-muted',
						provisioning: 'tint-running',
						running: 'tint-running',
						waiting_on_human: 'tint-hot',
						in_review: 'tint-accent',
						paused: 'tint-muted',
						completed: 'tint-success',
						abandoned: 'tint-warning',
						failed: 'tint-danger'
					} as const
				)[state]
	);
	const live = $derived(
		state === 'running' || state === 'provisioning' || state === 'waiting_on_human'
	);
	const aside = $derived(
		!suffix
			? ''
			: state === 'running'
				? t('ui.status.brewing')
				: state === 'failed'
					? t('ui.status.spoiled')
					: ''
	);
	const label = $derived(waiting ? t('ui.status.capacityWait') : stateLabel[state]);
	const name = $derived(archived ? t('ui.status.archivedTitle', { state: label }) : label);
</script>

{#if compact}
	<span
		class="live-dot {stateHueClass[state]}"
		class:flat={archived || state === 'pending' || state === 'paused'}
		class:dashed={archived}
		class:pulse={live}
		title={name}
		role="img"
		aria-label={name}
	></span>
{:else}
	<span class="pill sc {tone}" class:dense={size === 'sm'} title={state}>
		{#if state === 'completed'}
			<span class="g">✓</span>
		{:else if state === 'failed'}
			<span class="g">✕</span>
		{:else if state === 'paused'}
			<!-- Drawn, at the dot's size: the ❚❚ character fills the whole line
			     and outweighed the label. -->
			<span class="pz" aria-hidden="true"></span>
		{:else}
			<!-- Only the running/provisioning dot glows; waiting's ink dot just pulses. -->
			<span class="live-dot" class:flat={tone !== 'tint-running'} class:pulse={live}></span>
		{/if}
		{label}
		{#if aside}<span class="display aside">· {aside}</span>{/if}
	</span>
	{#if archived}
		<span class="pill sc archived" class:dense={size === 'sm'}>{t('ui.status.archived')}</span>
	{/if}
{/if}

<style>
	/* .pill at DESIGN 3.1's metrics (12px); size sm keeps .pill's 11px. */
	.sc {
		font-size: var(--fs-label);
		line-height: 1.35;
		padding: 3px 11px 3px 9px;
	}
	.sc.dense {
		font-size: var(--fs-meta);
		font-weight: 700;
		padding: 1px 8px;
		gap: 5px;
	}
	.sc.dense .aside {
		font-size: inherit;
	}
	.sc.dense .live-dot {
		width: 6px;
		height: 6px;
	}
	.g {
		font-size: var(--fs-id);
	}
	/* Paused: two bars in the dot's 7px box. */
	.pz {
		flex: none;
		width: 7px;
		height: 8px;
		box-sizing: border-box;
		border-inline: 2.5px solid currentColor;
	}
	.sc.dense .pz {
		width: 6px;
		height: 7px;
		border-inline-width: 2px;
	}
	.aside {
		font-size: var(--fs-aside);
		opacity: 0.85;
	}
	/* The archived marker beside the outcome: faint and dashed, filed away. */
	.archived {
		margin-left: 4px;
		background: transparent;
		color: var(--text-faint);
		border: 1px dashed var(--line-strong);
	}
</style>
