<script lang="ts">
	// One run as a compact row inside a card (DESIGN 7.2): a state dot (or a
	// ✓/✕ mark once finished), the title over "state · stage", and a trailing
	// slot (id and age by default; MR for finished runs). The whole row opens
	// the run; links in the trailing slot stay clickable above it.
	import type { Snippet } from 'svelte';
	import type { Run } from '$lib/domain';
	import { to } from '$lib/core/urls';
	import { age, ago, fmtAbs, shortId, stateHueClass, stateLabel } from '$lib/core/format';
	import { t } from '$lib/i18n/index.svelte';
	import StatusChip from '$lib/ui/StatusChip.svelte';
	import { I } from '$lib/design/icons';
	import StatusMark from '$lib/ui/StatusMark.svelte';
	import MrLink from './MrLink.svelte';

	let {
		run,
		variant = 'live',
		/** Replaces the stage on the second line ("build · attempt 2"). */
		detail,
		trailing
	}: {
		run: Run;
		variant?: 'live' | 'finished';
		detail?: string;
		trailing?: Snippet;
	} = $props();

	const mark = $derived(
		run.state === 'completed' ? 'ok' : run.state === 'failed' ? 'bad' : ('muted' as const)
	);
	const said = $derived(
		run.archivedAt
			? t('ui.status.archivedTitle', { state: stateLabel[run.state] })
			: stateLabel[run.state]
	);
</script>

<div class="rr rowlink">
	{#if variant === 'finished'}
		<!-- An abandoned run was stopped: ■, not the bare "–" of a mark with no
		     glyph, which read as a stray dash. -->
		<StatusMark
			tone={mark}
			glyph={run.state === 'abandoned' ? I.stop : undefined}
			size="sm"
			title={said}
		/>
	{:else}
		<StatusChip state={run.state} archived={!!run.archivedAt} compact />
	{/if}
	<span class="mid">
		<a class="t truncate stretch" href={to.run(run.id)}>{run.title || t('run.row.untitled')}</a>
		<span class="s truncate"
			><span class={stateHueClass[run.state]}>{stateLabel[run.state]}</span
			>{#if run.archivedAt}{' · '}<span class="faint">{t('ui.status.archived')}</span>{/if}
			{#if variant === 'finished'}
				· <span title={fmtAbs(run.updatedAt)}>{ago(run.updatedAt)}</span>
			{:else if detail ?? run.currentStage}
				· <span class="mono">{detail ?? run.currentStage}</span>
			{/if}{#if run.hold && variant !== 'finished'}
				{' · '}<span class="hue-attention">{t('run.row.held')}</span>
			{/if}</span
		>
	</span>
	<span class="end over-stretch">
		{#if trailing}
			{@render trailing()}
		{:else if variant === 'finished'}
			<!-- Only a link: no merge request is nothing here, not a "—". -->
			{#if run.mrs.length || run.mrUrl}<MrLink {run} />{/if}
		{:else}
			<span class="mono faint id wide-only">{shortId(run.id)}</span>
			<span class="mono faint" title={fmtAbs(run.updatedAt)}>{age(run.updatedAt)}</span>
		{/if}
	</span>
</div>

<style>
	.rr {
		position: relative;
		display: grid;
		grid-template-columns: 15px minmax(0, 1fr) auto;
		gap: 10px;
		align-items: center;
		padding: 8px 14px;
		border-top: 1px solid var(--glass-line);
	}
	.rr:hover {
		background: var(--fill-1);
	}
	.rr:active {
		background: var(--fill-3);
	}
	.mid {
		display: flex;
		flex-direction: column;
		gap: 1px;
		min-width: 0;
	}
	.t {
		font-size: var(--fs-ui);
		font-weight: 500;
		color: var(--text);
	}
	.t:hover {
		text-decoration: none;
	}
	.s {
		font-size: var(--fs-meta);
		color: var(--text-muted);
	}
	.s .mono {
		font-size: var(--fs-id);
	}
	.end {
		display: flex;
		flex-direction: column;
		align-items: flex-end;
		gap: 1px;
		font-size: var(--fs-id);
		white-space: nowrap;
	}
	.id {
		font-size: var(--fs-id);
	}
</style>
