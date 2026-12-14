<script lang="ts">
	// The ping card docked above the composer while the run waits on you
	// (DESIGN 4.11). PingCard draws its own solid sky; this only
	// docks it and says when earlier pings queue behind it.
	//
	// On a phone the card would cover the conversation: it docks as one bar,
	// the question's first line and Answer, which opens the card (and Hide
	// folds it back). The next ping comes in folded.
	import PingCard from '$lib/pings/PingCard.svelte';
	import { viewport } from '$lib/ui/viewport.svelte';
	import type { RunPing } from './derive';
	import type { FormContent } from '$lib/domain';
	import { t } from '$lib/i18n/index.svelte';

	let {
		ping,
		runId,
		queued,
		busy,
		onanswer
	}: {
		ping: RunPing;
		/** The run it belongs to: a manual card opens its workspace. */
		runId: string;
		/** Earlier pings of this run still waiting behind this one. */
		queued: number;
		busy: boolean;
		onanswer: (answer: string, note?: string, files?: string[], content?: FormContent) => void;
	} = $props();

	/** The ping whose card a phone opened. */
	let openFor = $state<string | null>(null);
	const folded = $derived(viewport.phone && openFor !== ping.id);
	const firstLine = $derived(
		ping.question
			.split('\n')
			.map((l) => l.replace(/^[#>*\-\s]+/, '').trim())
			.find(Boolean) ?? ''
	);
</script>

{#if folded}
	<div class="bar attention-card" role="group" aria-label={t('run.pingDock.waiting')}>
		<!-- No type pill: its tint is lost on the sky, and the card says it. -->
		<span class="bq truncate" title={ping.question}>{firstLine}</span>
		{#if queued > 0}<span class="more">+{queued}</span>{/if}
		<button class="btn-primary btn-sm" onclick={() => (openFor = ping.id)}
			>{t('run.pingDock.answer')}</button
		>
	</div>
{:else}
	<div class="dock">
		{#if queued > 0 || viewport.phone}
			<div class="queue">
				{#if queued > 0}<span>{t('run.pingDock.queued', { count: queued })}</span>{/if}
				{#if viewport.phone}
					<button class="linklike hide" onclick={() => (openFor = null)}
						>{t('run.pingDock.hide')}</button
					>
				{/if}
			</div>
		{/if}
		{#key ping.id}
			<PingCard {ping} {runId} {busy} {onanswer} compact />
		{/key}
	</div>
{/if}

<style>
	.dock {
		flex: none;
		margin: 0 calc(12px + var(--fab-clear, 0px)) 12px 12px;
		max-height: 60%;
		overflow: auto;
		overscroll-behavior: contain;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	.queue {
		display: flex;
		align-items: center;
		gap: 8px;
		font-size: var(--fs-help);
		color: var(--attention-text);
		padding: 0 6px;
	}
	.hide {
		margin-left: auto;
		font-size: var(--fs-label);
		font-weight: 600;
	}
	/* The phone's folded dock: one line over the composer, clear of the
	 * corner's button. */
	.bar {
		flex: none;
		display: flex;
		align-items: center;
		gap: 8px;
		margin: 0 calc(8px + var(--fab-clear, 0px)) 8px 8px;
		padding: 6px 6px 6px 14px;
		border-radius: var(--r-card);
		min-width: 0;
	}
	.bq {
		flex: 1;
		min-width: 0;
		font-size: var(--fs-label);
		font-weight: 600;
	}
	.more {
		flex: none;
		font-size: var(--fs-meta);
		font-weight: 600;
	}
	.bar > button {
		flex: none;
	}
</style>
