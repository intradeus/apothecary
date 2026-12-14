<script lang="ts">
	// Flow editor (DESIGN 7.8): header, then the canvas beside a 450px
	// inspector. All document logic lives in flowdoc / FlowEditor / FlowGraph /
	// FlowInspector; this page wires them up.
	import { onMount, untrack } from 'svelte';
	import { beforeNavigate } from '$app/navigation';
	import { api } from '$lib/api';
	import { errorMessage } from '$lib/core/errors';
	import { I } from '$lib/design/icons';
	import { offerPage } from '$lib/assistant/assistant.svelte';
	import FillMark from '$lib/assistant/FillMark.svelte';
	import { FillGuard } from '$lib/assistant/fillGuard.svelte';
	import { takeFlowFill } from '$lib/assistant/handoff';
	import { flowFill } from '$lib/domain';
	import AgentsPage from '$lib/flow/AgentsPage.svelte';
	import FlowGraph from '$lib/flow/FlowGraph.svelte';
	import FlowHeader from '$lib/flow/FlowHeader.svelte';
	import FlowInspector from '$lib/flow/FlowInspector.svelte';
	import FlowStageList from '$lib/flow/FlowStageList.svelte';
	import FlowVersions from '$lib/flow/FlowVersions.svelte';
	import NameFlowDialog from '$lib/flow/NameFlowDialog.svelte';
	import SequencePane from '$lib/flow/SequencePane.svelte';
	import { FlowEditor } from '$lib/flow/flowEditor.svelte';
	import type { Selection } from '$lib/flow/graph/selection';
	import { t, th } from '$lib/i18n/index.svelte';
	import Callout from '$lib/ui/Callout.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import Sheet from '$lib/ui/Sheet.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import { slide } from '$lib/ui/motion';
	import { viewport } from '$lib/ui/viewport.svelte';
	import { to } from '$lib/core/urls';

	let {
		name,
		workshop = ''
	}: {
		name: string;
		/** Read through this workshop, read-only ('' = one's own library). */
		workshop?: string;
	} = $props();

	const ed = new FlowEditor(
		() => name,
		() => workshop
	);
	const { panels } = ed;
	// What an assistant's fill goes through: into the YAML tab, with undo
	// and the click before overwriting newer edits.
	const flowGuard = new FillGuard<string>(ed.currentYAML, ed.applyYAML, flowFill);
	// Loaded, saved or replaced by a version: no fill left to undo.
	$effect(() => {
		void ed.replaced;
		untrack(() => flowGuard.settle());
	});
	// Once loaded whole, a change the assistant proposed from a run (handed
	// off) fills the editor; the fill button's mark offers its Undo. A load
	// that fails leaves it held: Retry loads the flow and then fills it.
	let handoffTaken = false;
	$effect(() => {
		if (ed.loaded === 0) return;
		untrack(() => {
			if (handoffTaken) return;
			handoffTaken = true;
			const yaml = takeFlowFill('', name);
			if (yaml !== null) flowGuard.applyNow({ yaml });
		});
	});
	// One's own flow offers itself to the assistant's page mode, with no
	// workshop (a flow is the person's, not a workshop's): it fills the YAML.
	// The engine tells the assistant which configurations name it.
	offerPage(() =>
		ed.flow?.name && ed.canWrite
			? {
					kind: 'flow',
					subject: ed.flow.name,
					name: ed.flow.name,
					guard: flowGuard,
					pageState: () => ({
						yaml: ed.currentYAML(),
						errors: ed.validation?.ok === false ? (ed.validation.errors ?? []) : []
					})
				}
			: null
	);

	// The parser's verdict for the YAML tab's lint: its errors only.
	const checkYaml = async (text: string) => (await api.flows.validate(text)).errors ?? [];

	let inspector = $state<ReturnType<typeof FlowInspector> | null>(null);
	let side = $state<HTMLElement | null>(null);
	// A new selection opens its panel from the top, wherever the last one
	// was scrolled to (the flow panel's agent and sequence chips sit low) —
	// but an edge opens its stage on the route it picked, which the
	// inspector scrolls to.
	$effect(() => {
		if (panels.selection?.kind === 'edge') return;
		untrack(() => side?.scrollTo({ top: 0 }));
	});

	onMount(ed.load);

	$effect(() => {
		void panels.paneKey;
		untrack(() => panels.resetSequenceLayout());
	});
	// Opening or closing the pane resizes the flow's canvas: it fits again.
	let wasOpen = false;
	$effect(() => {
		const isOpen = panels.levels.length > 0;
		if (isOpen === wasOpen) return;
		wasOpen = isOpen;
		untrack(() => ed.mainRefit++);
	});

	beforeNavigate(ed.beforeLeave);

	// A phone has no canvas to wire (frontend-standards "Desktop-only
	// tools"): the graph is the flow's list of stages, and what one picks
	// opens in the inspector, in a sheet. Another tab closes it (an agent
	// opened from it shows in Agents).
	const phone = $derived(viewport.phone);
	let sheetOpen = $state(false);
	$effect(() => {
		void ed.tab;
		untrack(() => (sheetOpen = false));
	});
	const pick = (sel: Selection) => {
		panels.select(sel);
		sheetOpen = true;
	};

	function keydown(e: KeyboardEvent) {
		const mod = e.metaKey || e.ctrlKey;
		if (mod && e.key.toLowerCase() === 's') {
			e.preventDefault();
			void ed.save();
			return;
		}
		const el = e.target as HTMLElement | null;
		if (
			e.key === 'Escape' &&
			panels.levels.length &&
			!el?.closest('input, textarea, select, [role="combobox"]')
		) {
			panels.select(null);
			return;
		}
		if (e.key !== 'Delete' && e.key !== 'Backspace') return;
		if (el?.closest('input, textarea, select, [contenteditable], [role="combobox"]')) return;
		if (ed.tab === 'graph' && panels.selection) {
			e.preventDefault();
			inspector?.deleteSelection();
		}
	}
</script>

<svelte:window onkeydown={keydown} />

<FlowHeader {ed} />

{#if ed.workshop && ed.flow}
	<div class="strip glass">
		<Callout glyph={I.info}>{t('page.flow.readOnly')}</Callout>
	</div>
{:else if ed.flow?.builtin}
	<div class="strip glass wide-only">
		<Callout glyph={I.workshop}>
			{@html th('page.flow.builtinCallout')}
		</Callout>
	</div>
{/if}
{#if ed.problems.length}
	<div class="strip glass">
		<Callout hue="attention" glyph={I.info} ondismiss={() => (ed.problems = [])}>
			<p class="ptitle">{t('page.flow.problems', { count: ed.problems.length })}</p>
			<ul class="problems">
				{#each ed.problems as p (p.configurationId)}
					<li>
						<a href={to.workshop(p.projectId, 'configurations')}>{p.projectName} / {p.name}</a>
						— {p.problem}
					</li>
				{/each}
			</ul>
		</Callout>
	</div>
{/if}
{#if ed.notice}
	<div class="strip glass">
		<Callout
			hue={ed.notice.tone === 'ok' ? 'success' : 'attention'}
			glyph={ed.notice.tone === 'ok' ? I.ok : I.info}
			ondismiss={() => (ed.notice = null)}>{ed.notice.text}</Callout
		>
	</div>
{/if}
{#if ed.error}
	<div class="strip glass">
		<ErrorCard
			cause={t('page.flow.wrong')}
			detail={ed.error}
			onretry={ed.flow ? undefined : ed.load}
		/>
	</div>
{/if}

<div class="fe">
	{#if !ed.flow && !ed.error}
		<div class="canvas glass"><Skeleton pane lines={6} /></div>
	{:else if ed.flow}
		<div
			class="canvas glass"
			class:yaml={ed.tab === 'yaml'}
			class:agents={ed.tab === 'agents'}
			hidden={phone && ed.showVersions}
		>
			{#if ed.tab === 'agents' && ed.doc}
				<AgentsPage
					doc={ed.doc}
					bind:selected={ed.agentOpen}
					onchange={ed.markChanged}
					onopenstage={(r) => {
						ed.switchTab('graph');
						panels.select({ kind: 'stage', id: r.id, sequence: r.sequence });
					}}
					onopenmcp={(name) => {
						ed.switchTab('graph');
						panels.select({ kind: 'mcp', name });
					}}
				/>
			{:else if ed.tab === 'graph' && ed.doc && phone}
				<FlowStageList doc={ed.doc} onselect={pick} />
			{:else if ed.tab === 'graph' && ed.doc}
				<div class="split">
					<div class="half">
						<FlowGraph
							doc={ed.doc}
							layout={ed.layout}
							rev={ed.rev}
							onselect={panels.select}
							onmove={ed.onmove}
							onlink={ed.onlink}
							onarrange={ed.autoArrange}
							onmeasured={ed.onmeasured}
							agents={ed.doc?.agents ?? []}
							actions={ed.actions}
							refit={ed.mainRefit}
						/>
						<div class="hint faint">
							{@html th('page.flow.hint')}
						</div>
					</div>
					{#if panels.open && panels.sequenceDoc}
						<section
							class="half seq"
							aria-label={t('page.flow.sequencePane', { sequence: panels.open.sequence.id })}
							in:slide={{ from: 'right', distance: 32 }}
						>
							<SequencePane
								{panels}
								open={panels.open}
								doc={panels.sequenceDoc}
								actions={ed.actions}
							/>
						</section>
					{/if}
				</div>
			{:else}
				<!-- Loaded with the tab: the graph never pays for the editor. -->
				{#await import('$lib/flow/YamlEditor.svelte') then { default: YamlEditor }}
					<YamlEditor
						bind:value={ed.yaml}
						schema={ed.flowSchema}
						check={checkYaml}
						label={t('page.flow.yamlLabel')}
					/>
				{:catch e}
					<ErrorCard cause={t('page.flow.editorFailed')} detail={errorMessage(e)} />
				{/await}
			{/if}
			<!-- What the assistant's last fill did floats bottom-left, beside
			     the graph's controls: the top right is the assistant's. -->
			{#if flowGuard.changed.length || flowGuard.pending}
				<div class="fill-at island" class:graph={ed.tab === 'graph' && !phone}>
					<FillMark guard={flowGuard} />
				</div>
			{/if}
		</div>

		{#if ed.showVersions}
			<aside class="side glass" in:slide={{ from: 'right', distance: 24 }}>
				<FlowVersions
					flow={ed.flow}
					versions={ed.versions}
					onload={ed.loadVersion}
					onclose={() => (ed.showVersions = false)}
				/>
			</aside>
		{:else if ed.tab === 'graph' && ed.doc && phone}
			<Sheet bind:open={sheetOpen} side="bottom" label={t('flow.list.sheet')}>
				<div class="sheet-body island" bind:this={side}>
					<div class="sheet-head">
						<button
							class="btn-icon"
							aria-label={t('flow.list.close')}
							onclick={() => (sheetOpen = false)}>{I.close}</button
						>
					</div>
					<FlowInspector
						doc={ed.doc}
						selection={panels.selection}
						agents={ed.doc?.agents ?? []}
						actions={ed.actions}
						signals={ed.signals}
						harnessSpecs={ed.harnessSpecs}
						onchange={ed.markChanged}
						onselect={panels.replace}
						onopen={panels.openPanel}
						back={panels.trail.length ? panels.trail[panels.trail.length - 1] : undefined}
						onback={panels.goBack}
					/>
				</div>
			</Sheet>
		{:else if ed.tab === 'graph' && ed.doc}
			<aside class="side glass" bind:this={side} in:slide={{ from: 'right', distance: 24 }}>
				<FlowInspector
					bind:this={inspector}
					doc={ed.doc}
					selection={panels.selection}
					agents={ed.doc?.agents ?? []}
					actions={ed.actions}
					signals={ed.signals}
					harnessSpecs={ed.harnessSpecs}
					onchange={ed.markChanged}
					onselect={panels.replace}
					onopen={panels.openPanel}
					back={panels.trail.length ? panels.trail[panels.trail.length - 1] : undefined}
					onback={panels.goBack}
				/>
			</aside>
		{/if}
	{/if}
</div>

{#if ed.cloning && ed.flow}
	<NameFlowDialog
		title={t('page.flow.cloneTitle', { name: ed.flow.name })}
		initial="{ed.flow.name}-copy"
		action={t('page.flow.cloneAction')}
		taken={[ed.flow.name]}
		onsubmit={ed.clone}
		onclose={() => (ed.cloning = false)}
	>
		<p>
			{ed.dirty ? t('page.flow.cloneHelpDirty') : t('page.flow.cloneHelp')}
		</p>
	</NameFlowDialog>
{/if}

<style>
	.strip {
		margin: var(--shell-gap) var(--shell-gap) 0;
		border-radius: var(--r-btn);
	}
	.ptitle {
		margin: 0;
	}
	.problems {
		margin: 4px 0 0;
		padding-left: 18px;
	}
	.fe {
		flex: 1;
		min-height: 0;
		display: flex;
		gap: var(--desk-gap);
		padding: var(--shell-gap);
	}
	.canvas {
		position: relative;
		flex: 1;
		min-width: 0;
		border-radius: var(--r-pane);
		overflow: hidden;
	}
	/* The flow, and — while a sequence stage is selected — the sequence it
	 * runs, side by side. */
	.split {
		display: flex;
		height: 100%;
	}
	.half {
		position: relative;
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
	}
	.half :global(.graph-wrap) {
		flex: 1;
		min-height: 0;
	}
	.half.seq {
		flex: 0 0 55%;
		border-left: 1px solid var(--glass-line);
	}
	.canvas.yaml,
	.canvas.agents {
		background: var(--glass-bg);
		backdrop-filter: var(--glass-filter);
		-webkit-backdrop-filter: var(--glass-filter);
	}
	.hint {
		position: absolute;
		right: 14px;
		top: 10px;
		font-size: var(--fs-meta);
		pointer-events: none;
	}
	/* Keys mean nothing to a finger. */
	@media (pointer: coarse) {
		.hint {
			display: none;
		}
	}
	.fill-at {
		position: absolute;
		left: 14px;
		bottom: 14px;
		z-index: var(--z-float);
		max-width: calc(100% - 28px);
		padding: 4px;
		border-radius: var(--r-btn);
	}
	/* Beside the graph's controls, which stack at its bottom-left. */
	.fill-at.graph {
		left: 56px;
		max-width: calc(100% - 70px);
	}
	/* Wider than a form's side column: the inspector edits whole agents —
	 * prompts included — and sequences. */
	.side {
		flex: none;
		width: 450px;
		border-radius: var(--r-pane);
		overflow: auto;
	}
	.sheet-body {
		flex: 1;
		min-width: 0;
		overflow-y: auto;
		overscroll-behavior: contain;
		padding: 8px 14px 16px;
		border-radius: var(--r-pane) var(--r-pane) 0 0;
	}
	.sheet-head {
		display: flex;
		justify-content: flex-end;
	}
	@media (max-width: 1000px) {
		.fe {
			flex-direction: column;
		}
		.canvas {
			min-height: 420px;
		}
		.side {
			width: 100%;
		}
		.split {
			flex-direction: column;
		}
		.half.seq {
			flex-basis: 50%;
			border-left: none;
			border-top: 1px solid var(--glass-line);
		}
	}
	/* A phone: the list (or the YAML, the agents) fills the page and scrolls
	 * in itself; versions take its place, one at a time. */
	@media (max-width: 760px) {
		.canvas {
			min-height: 0;
		}
		.canvas[hidden] {
			display: none;
		}
		.side {
			flex: 1;
			min-height: 0;
		}
	}
</style>
