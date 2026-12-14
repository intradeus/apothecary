<script lang="ts">
	// The graph on a phone (frontend-standards "Desktop-only tools"): the
	// flow as its stages in order, each chain under its heading, read
	// top to bottom like the run's recipe list. Nothing here wires or
	// arranges; a stage, a chain or the flow's own settings opens in the
	// inspector (`onselect`), which the page shows in a sheet.
	import { I } from '$lib/design/icons';
	import {
		DONE,
		showsSections,
		triggerLabel,
		type DocPhase,
		type DocStage,
		type FlowDoc
	} from '$lib/domain/flowdoc';
	import type { Selection } from '$lib/flow/graph/selection';
	import { stageDetail } from '$lib/flow/stageDetail';
	import { t } from '$lib/i18n/index.svelte';
	import StageChip from '$lib/ui/StageChip.svelte';

	let { doc, onselect }: { doc: FlowDoc; onselect: (sel: Selection) => void } = $props();

	/** The chains, each with its stages; one unheaded group when there is
	 *  only one chain to tell apart. */
	const groups = $derived.by((): { phase?: DocPhase; stages: DocStage[] }[] =>
		showsSections(doc)
			? doc.phases!.map((phase) => ({
					phase,
					stages: doc.stages.filter((s) => s.phase === phase.id)
				}))
			: [{ stages: doc.stages }]
	);
	const heading = (ph: DocPhase) =>
		ph.kind === 'main'
			? t('flow.graph.mainLabel', {
					on: t(`flow.graph.operatesOn.${doc.operates_on ?? 'ticket'}`)
				})
			: ph.kind === 'outcome'
				? t('flow.graph.outcomeLabel', {
						phase: ph.id,
						trigger: triggerLabel(ph.on),
						then: ph.then ?? DONE
					})
				: t('flow.graph.beginLabel', { phase: ph.id, trigger: triggerLabel(ph.on) });
</script>

<section class="fl-list" aria-label={t('flow.list.label')}>
	<p class="note">{t('flow.list.note')}</p>

	<button class="rowbtn settings card-in" onclick={() => onselect(null)}>
		<span class="glyph" aria-hidden="true">{I.system}</span>
		<span class="txt">
			<span class="st">{t('flow.list.settings')}</span>
			<span class="sub faint">{t('flow.list.settingsSub')}</span>
		</span>
	</button>

	{#if !doc.stages.length}
		<div class="empty-line">{t('flow.list.empty')}</div>
	{/if}

	{#each groups as g (g.phase?.id ?? '')}
		<section class="chain">
			{#if g.phase}
				{@const ph = g.phase}
				<button class="rowbtn ph mono" onclick={() => onselect({ kind: 'phase', id: ph.id })}
					><span class="truncate">{heading(ph)}</span></button
				>
			{/if}
			<ol class="stages">
				{#each g.stages as s, i (s.id)}
					{@const d = stageDetail(s, doc.sequences ?? [])}
					<li class="vrow">
						<span class="rail" aria-hidden="true">
							<span class="dot"></span>
							<span class="vconn" class:last={i === g.stages.length - 1}></span>
						</span>
						<button
							class="rowbtn stage card-in"
							onclick={() => onselect({ kind: 'stage', id: s.id })}
						>
							<span class="top">
								<StageChip type={s.type} />
								<span class="id mono truncate">{s.id}</span>
							</span>
							<span class="what truncate" class:unset={d.unset}>{d.text}</span>
							{#if s.description}<span class="desc faint">{s.description}</span>{/if}
						</button>
					</li>
				{/each}
			</ol>
		</section>
	{/each}
</section>

<style>
	.fl-list {
		display: flex;
		flex-direction: column;
		gap: 10px;
		height: 100%;
		padding: 12px;
		overflow-y: auto;
		overscroll-behavior: contain;
	}
	.note {
		margin: 0;
	}
	.settings {
		gap: 10px;
		padding: 10px 12px;
		border-radius: var(--r-btn);
	}
	.glyph {
		flex: none;
		color: var(--text-muted);
	}
	.txt {
		display: flex;
		flex-direction: column;
		min-width: 0;
	}
	.st {
		font-weight: 600;
	}
	.sub {
		font-size: var(--fs-meta);
	}
	.chain {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	.ph {
		font-size: var(--fs-meta);
		color: var(--text-muted);
		padding-inline: 4px;
	}
	.stages {
		margin: 0;
		padding: 0;
		list-style: none;
	}
	.vrow {
		display: flex;
		gap: 10px;
		align-items: stretch;
	}
	.rail {
		flex: none;
		width: 14px;
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: 4px;
		padding-top: 14px;
	}
	.dot {
		width: 8px;
		aspect-ratio: 1;
		border-radius: 50%;
		background: var(--line-strong);
	}
	.vconn {
		flex: 1;
		width: 1px;
		min-height: 8px;
		background: var(--line-strong);
	}
	.vconn.last {
		background: transparent;
	}
	.stage {
		flex-direction: column;
		align-items: stretch;
		gap: 3px;
		margin-bottom: 8px;
		padding: 8px 12px;
		border-radius: var(--r-btn);
	}
	.top {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}
	.id {
		font-weight: 600;
		color: var(--text);
	}
	.what {
		font-size: var(--fs-label);
		color: var(--text-muted);
	}
	.what.unset {
		color: var(--text-faint);
		font-style: italic;
	}
	.desc {
		font-size: var(--fs-meta);
		display: -webkit-box;
		-webkit-line-clamp: 2;
		line-clamp: 2;
		-webkit-box-orient: vertical;
		overflow: hidden;
	}
</style>
