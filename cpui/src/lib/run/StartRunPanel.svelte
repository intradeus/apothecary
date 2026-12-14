<script lang="ts">
	// "Start a run" beside a work item (DESIGN 7.6; plan "Starting a run"),
	// top to bottom: what the item brings (`before`: a ticket's direction),
	// the configuration — opened on the item's default, so a ticket whose
	// type has one starts in two clicks — the merge request when the flow
	// starts on one, "Customize" (closed unless the configuration has a
	// problem or there is none: then the flow is picked by hand there), "This
	// run" (closed: the item's own per-attempt fields, `thisRun`), the run in
	// the way when the item already has one going — with a way to stop it —
	// and Start. "Save as a configuration…" keeps what Customize holds under a
	// name, for those who may author the workshop.
	import { errorMessage } from '$lib/core/errors';
	import type { Snippet } from 'svelte';
	import { api } from '$lib/api';
	import { fleet } from '$lib/app/fleet.svelte';
	import { session } from '$lib/app/session.svelte';
	import { shortId } from '$lib/core/format';
	import { to } from '$lib/core/urls';
	import type { Configuration, SkillsetRef } from '$lib/domain';
	import { t, th } from '$lib/i18n/index.svelte';
	import FlowSelect from '$lib/flow/FlowSelect.svelte';
	import TransportIcon from '$lib/ui/TransportIcon.svelte';
	import { confirmWithCheck } from '$lib/ui/confirm.svelte';
	import { toast } from '$lib/ui/toast.svelte';
	import ConfigurationPicker from './ConfigurationPicker.svelte';
	import SaveConfigurationDialog from './SaveConfigurationDialog.svelte';
	import StartRunOptions from './StartRunOptions.svelte';

	let {
		projectId,
		kind,
		changeType = '',
		configuration = $bindable(''),
		flow = $bindable(''),
		params = $bindable({}),
		skillsets = $bindable(undefined),
		mr = $bindable(0),
		busyRun = $bindable(''),
		busyText,
		starting,
		disabled = false,
		onstart,
		onerror,
		idPrefix,
		before,
		thisRun,
		thisRunCount = 0
	}: {
		projectId: string;
		/** The kind of item the page is: its configurations are offered (a
		 *  ticket's page offers merge request ones too). */
		kind: 'ticket' | 'merge_request';
		/** The item's type, for the default it opens on ('' = any). */
		changeType?: string;
		/** The configuration picked; '' = none (a flow by hand). */
		configuration?: string;
		/** The flow picked by hand, with no configuration. */
		flow?: string;
		params?: Record<string, string>;
		/** undefined until Customize's skillsets are touched. */
		skillsets?: SkillsetRef[];
		/** The merge request a flow started on one runs on (0 = none). */
		mr?: number;
		/** The run in the way, when a start was refused for it ('' = none). */
		busyRun?: string;
		/** What the item says of that run. */
		busyText: (id: string) => string;
		starting: boolean;
		disabled?: boolean;
		onstart: () => void;
		/** A stop that failed. */
		onerror: (message: string) => void;
		idPrefix: string;
		before?: Snippet;
		/** The item's fields for this attempt only, under a closed "This run". */
		thisRun?: Snippet;
		/** How many files this run is given, counted on "This run". */
		thisRunCount?: number;
	} = $props();

	/** Starting a run in a workshop needs run:operate there. */
	const canOperate = $derived(fleet.can(projectId, 'run:operate'));
	/** Saving a configuration needs project:author. */
	const canAuthor = $derived(fleet.can(projectId, 'project:author'));
	const project = $derived(fleet.projectById.get(projectId));
	/** A configuration lists the owner's skillsets: the starter's own are
	 *  the owner's only when the starter is the owner. */
	const isOwner = $derived(
		project?.access.role === 'owner' || (!!session.user && project?.ownerId === session.user.id)
	);

	let chosen = $state<Configuration | undefined>(undefined);
	let loaded = $state(false);
	let ready = $state(true);
	let declared = $state<string[] | undefined>(undefined);
	let picker = $state<ReturnType<typeof ConfigurationPicker> | undefined>(undefined);
	const byHand = $derived(loaded && !configuration);
	const flowName = $derived(chosen?.flowName ?? (byHand ? flow.trim() : ''));
	const baseSkillsets = $derived(
		(chosen?.skillsets ?? []).map((id, i) => ({ id, name: chosen?.skillsetNames[i] || id }))
	);
	const canStart = $derived(loaded && ready && !!flowName);

	// What "Save as a configuration…" keeps: this start's values over the
	// configuration's, and its skillsets as they stand. A value for a
	// parameter the flow no longer declares is not kept: a start ignores it,
	// and a save refuses it. An empty field is the layer's value.
	let saving = $state(false);
	const savedParams = $derived.by(() => {
		const names = new Set(declared ?? []);
		const merged = {
			...(chosen?.params ?? {}),
			...Object.fromEntries(Object.entries(params).filter(([, v]) => v !== ''))
		};
		return declared
			? Object.fromEntries(Object.entries(merged).filter(([k]) => names.has(k)))
			: merged;
	});
	const savedSkillsets = $derived(skillsets?.map((s) => s.id) ?? chosen?.skillsets ?? []);
	const foreign = $derived(
		isOwner ? 0 : savedSkillsets.filter((id) => !chosen?.skillsets.includes(id)).length
	);
	function saved(c: Configuration) {
		picker?.add(c);
		configuration = c.id;
		params = {};
		toast(t('run.saveConfig.saved', { name: c.name }));
	}

	const canStopBusy = $derived(
		fleet.can(fleet.runById.get(busyRun ?? '')?.projectId ?? projectId, 'run:operate')
	);

	async function abortBusy() {
		const id = busyRun;
		// The run in the way is live: one with no workspace id listed may be
		// provisioning one, or not be listed at all, so the dialog then says
		// what becomes of any workspace it has.
		const env = fleet.runById.get(id)?.envId;
		const { ok, checked } = await confirmWithCheck({
			title: t('run.stop.title', { id: shortId(id) }),
			body: `${th('run.stop.lead')} ${
				env ? th('run.stop.envUp', { env }) : t('run.stop.envKeptUnknown')
			} ${t('run.stop.kept')}`,
			action: t('run.stop.action'),
			check: {
				label: t('run.stop.alsoArchive'),
				checked: true,
				body: `${th('run.stop.leadArchive')} ${
					env ? th('run.archive.envDestroyed', { env }) : th('run.stop.envDestroyedUnknown')
				} ${t('run.stop.kept')}`
			}
		});
		if (!ok) return;
		try {
			await api.runs.abort(id, { archive: checked });
			busyRun = '';
			void fleet.refresh();
		} catch (e) {
			onerror(errorMessage(e));
		}
	}
</script>

<aside class="start glass pane">
	<div class="pane-head"><h2>{t('page.ticket.startRun')}</h2></div>
	<div class="pane-body sb">
		{@render before?.()}
		<ConfigurationPicker
			bind:this={picker}
			id="{idPrefix}-config"
			{projectId}
			kinds={kind === 'ticket' ? ['ticket', 'merge_request'] : ['merge_request']}
			opensOn={{ kind, type: changeType }}
			bind:value={configuration}
			bind:chosen
			bind:loaded
		/>
		{#if loaded}
			<StartRunOptions
				{projectId}
				{flowName}
				bind:params
				bind:mr
				bind:skillsets
				bind:ready
				bind:declared
				askMR={kind !== 'merge_request'}
				{baseSkillsets}
				under={chosen?.params ?? {}}
				layer={chosen ? 'configuration' : 'flow'}
				layerId={chosen?.id ?? ''}
				open={byHand || !!chosen?.problem}
				{idPrefix}
			>
				{#snippet top()}
					{#if byHand}
						<div class="field">
							<label for="{idPrefix}-flow">{t('page.ticket.flow')}</label>
							<FlowSelect
								id="{idPrefix}-flow"
								{projectId}
								operatesOn={kind === 'merge_request' ? 'merge_request' : undefined}
								exclude={kind === 'ticket' ? 'nothing' : undefined}
								bind:value={flow}
							/>
						</div>
					{/if}
				{/snippet}
				{#snippet bottom()}
					{#if canAuthor}
						<button class="btn-sm save" onclick={() => (saving = true)}
							>{t('run.saveConfig.open')}</button
						>
					{/if}
				{/snippet}
			</StartRunOptions>
		{/if}
		{#if thisRun}
			<details class="card-in adv">
				<summary>
					{t('run.start.thisRun')}
					<span class="faint wide-only">{t('run.start.thisRunWhat')}</span>
					{#if thisRunCount}<span class="pill sm tint-brand"
							>{t('run.start.files', { count: thisRunCount })}</span
						>{/if}
				</summary>
				<div class="body">{@render thisRun()}</div>
			</details>
		{/if}
		{#if busyRun}
			<div class="busy tint-warning" role="alert">
				<span>{busyText(shortId(busyRun))}</span>
				<a class="btn btn-sm" href={to.run(busyRun)}>{t('page.ping.openRun')}</a>
				<button
					class="btn-sm btn-danger"
					onclick={abortBusy}
					disabled={!canStopBusy}
					title={canStopBusy ? undefined : t('common.needsPermission')}
					>{t('run.stop.action')}</button
				>
			</div>
		{/if}
		<button
			class="btn-primary btn-lg go"
			onclick={onstart}
			disabled={disabled || !canOperate || !canStart}
			title={canOperate ? undefined : t('common.needsPermission')}
			aria-busy={starting}
		>
			<TransportIcon kind="play" />
			{starting ? t('run.start.starting') : t('page.ticket.startRunBtn')}
		</button>
	</div>
</aside>

<SaveConfigurationDialog
	bind:open={saving}
	{projectId}
	{flowName}
	params={savedParams}
	skillsets={savedSkillsets}
	{foreign}
	onsaved={saved}
/>

<style>
	.start {
		border-radius: var(--r-group);
	}
	.start .pane-head {
		border-bottom-color: var(--glass-line);
	}
	.sb {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.go {
		align-self: stretch;
		margin-top: 2px;
	}
	.save {
		align-self: flex-start;
	}
	.adv {
		padding: 8px 12px;
	}
	.adv summary {
		cursor: pointer;
		display: flex;
		align-items: center;
		gap: 8px;
		color: var(--text-muted);
		font-size: var(--fs-ui);
	}
	.adv[open] summary {
		margin-bottom: 8px;
	}
	.body {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.busy {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 8px;
		padding: 8px 10px;
		border-width: 1px;
		border-style: solid;
		border-radius: var(--r-sm);
	}
</style>
