<script lang="ts">
	// "New run from this…" (DESIGN 4.5; plan "The other places a run
	// starts"): the same work item as a fresh run — new workspace, new branch
	// — with direction for the attempt, files, and what it runs on: "As the
	// original ran" (sends nothing: the engine carries the original's values,
	// skillsets and configuration forward, its flow as that name reads now),
	// a configuration that fits the original's work item as it is now, or a
	// flow by hand over the original's values. Skillsets travel only when the
	// person changes them. The current run is untouched.
	import { errorMessage } from '$lib/core/errors';
	import { api } from '$lib/api';
	import { fleet } from '$lib/app/fleet.svelte';
	import { shortId } from '$lib/core/format';
	import Modal from '$lib/ui/Modal.svelte';
	import RadioGroup from '$lib/ui/RadioGroup.svelte';
	import { I } from '$lib/design/icons';
	import AttachFiles from '$lib/artifacts-ui/AttachFiles.svelte';
	import { attachmentIds } from '$lib/artifacts-ui/attach';
	import FlowSelect from '$lib/flow/FlowSelect.svelte';
	import StartRunOptions from './StartRunOptions.svelte';
	import type { RunStore } from './store.svelte';
	import { t, th } from '$lib/i18n/index.svelte';
	import { untrack } from 'svelte';
	import type { Attachable, Configuration, SkillsetRef } from '$lib/domain';
	import type { OperatesOn } from '$lib/domain/flowdoc';

	let {
		rs,
		open = $bindable(false),
		onstarted
	}: { rs: RunStore; open: boolean; onstarted: (runId: string) => void } = $props();

	/** The choice of a flow by hand (configuration ids are ULIDs). */
	const BY_HAND = '#flow';

	let goal = $state('');
	/** '' = as the original ran; a configuration's id; or BY_HAND. */
	let choice = $state('');
	let flow = $state('');
	let params = $state<Record<string, string>>({});
	/** undefined until touched: the original's (or the configuration's). */
	let skillsets = $state<SkillsetRef[] | undefined>(undefined);
	let files = $state<Attachable[]>([]);
	let configurations = $state<Configuration[]>([]);
	let busy = $state(false);
	let error = $state('');

	const run = $derived(rs.run);
	/** What the original was started on, which its configurations fit. */
	const item = $derived<OperatesOn>(
		run?.ticketId ? 'ticket' : run?.adopted ? 'merge_request' : 'nothing'
	);
	const fits = $derived(configurations.filter((c) => c.operatesOn === item));
	const chosen = $derived(fits.find((c) => c.id === choice));
	const byHand = $derived(choice === BY_HAND);

	// Each opening starts as the original ran, with no overrides and no old
	// failure. What was typed or attached stays: a cancel shouldn't throw
	// that work away.
	$effect(() => {
		if (!open) return;
		untrack(() => {
			choice = '';
			flow = '';
			error = '';
			params = {};
			skillsets = undefined;
		});
		const pid = untrack(() => rs.run?.projectId);
		if (!pid) return;
		let live = true;
		api.configurations.list(pid).then(
			(cs) => {
				if (live) configurations = cs;
			},
			() => {
				if (live) configurations = [];
			}
		);
		return () => {
			live = false;
		};
	});

	const options = $derived([
		{
			value: '',
			label: t('run.rerun.asRan'),
			detail: run?.configuration
				? t('run.rerun.asRanNamed', { name: run.configuration.name, flow: run.flowName })
				: t('run.rerun.asRanDetail', { flow: run?.flowName ?? '' })
		},
		...fits.map((c) => ({
			value: c.id,
			label: c.name,
			detail: [c.flowName, c.description, c.problem].filter(Boolean).join(' · ')
		})),
		{ value: BY_HAND, label: t('run.rerun.byHand') }
	]);

	const flowName = $derived(
		chosen ? chosen.flowName : byHand ? flow.trim() : (run?.flowName ?? '')
	);
	const baseSkillsets = $derived(
		chosen
			? chosen.skillsets.map((id, i) => ({ id, name: chosen.skillsetNames[i] || id }))
			: (run?.skillsets ?? []).map((p) => ({ id: p.id, name: p.name }))
	);

	async function start() {
		error = '';
		busy = true;
		try {
			const ids = files.length ? await attachmentIds(files) : undefined;
			const id = await api.runs.rerun(rs.runId, {
				...(chosen ? { configuration: chosen.id } : {}),
				...(byHand || !run?.projectId ? { flow: flow.trim() || undefined } : {}),
				goal: goal.trim() || undefined,
				attachmentIds: ids,
				params: Object.keys(params).length ? params : undefined,
				skillsets
			});
			void fleet.refresh();
			open = false;
			goal = '';
			files = [];
			onstarted(id);
		} catch (e) {
			error = errorMessage(e);
		} finally {
			busy = false;
		}
	}
</script>

<Modal bind:open title={t('run.rerun.title', { id: shortId(rs.runId) })} icon={I.retry} width={520}>
	<div class="f">
		<p class="lead">
			{@html th('run.rerun.lead')}
		</p>
		<div class="field">
			<label for="nr-goal">{t('run.rerun.direction')}</label>
			<textarea id="nr-goal" bind:value={goal} rows="3" placeholder={t('run.rerun.directionPh')}
			></textarea>
			<span class="help wide-only">{t('run.rerun.directionHelp')}</span>
		</div>
		<AttachFiles bind:files label={t('run.rerun.attach')} compact workshop={run?.projectId} />
		{#if run?.projectId}
			<div class="field">
				<span class="field-label">{t('run.rerun.runsOn')}</span>
				<RadioGroup {options} bind:value={choice} label={t('run.rerun.runsOn')} />
			</div>
			<StartRunOptions
				projectId={run.projectId}
				{flowName}
				bind:params
				bind:skillsets
				askMR={false}
				{baseSkillsets}
				under={chosen ? chosen.params : (run.params ?? {})}
				layer={chosen ? 'configuration' : 'run'}
				layerId={chosen?.id ?? ''}
				open={byHand || !!chosen?.problem}
				idPrefix="nr"
			>
				{#snippet top()}
					{#if byHand}
						<div class="field">
							<label for="nr-flow">{t('run.rerun.flow')}</label>
							<FlowSelect
								id="nr-flow"
								projectId={run.projectId ?? ''}
								bind:value={flow}
								exclude={run.ticketId || run.adopted ? 'nothing' : undefined}
							/>
						</div>
					{/if}
				{/snippet}
			</StartRunOptions>
			<span class="help">{t('run.rerun.skillsetsNote')}</span>
		{:else}
			<div class="field">
				<label for="nr-flow">{t('run.rerun.flow')}</label>
				<input
					id="nr-flow"
					class="mono"
					autocomplete="off"
					autocapitalize="off"
					spellcheck="false"
					bind:value={flow}
					placeholder={run?.flowName}
				/>
			</div>
		{/if}
		{#if error}<div class="error">{error}</div>{/if}
	</div>
	{#snippet footer()}
		<button class="btn-ghost" onclick={() => (open = false)}>{t('common.cancel')}</button>
		<button
			class="btn-primary"
			disabled={busy || (byHand && !flow.trim())}
			aria-busy={busy}
			onclick={start}>{t('run.rerun.start')}</button
		>
	{/snippet}
</Modal>

<style>
	.f {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.lead {
		margin: 0;
		color: var(--text-muted);
		text-wrap: pretty;
	}
	.lead :global(b) {
		color: var(--text);
		font-weight: 600;
	}
</style>
