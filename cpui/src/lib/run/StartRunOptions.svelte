<script lang="ts">
	// What a start may change for this run only, over the layer it starts
	// from (a configuration, the run a rerun comes from, or the flow's own
	// defaults for a flow picked by hand): the merge request it is started on,
	// for a flow whose runs are (operates_on: merge_request), then, under a
	// closed "Customize", the skillsets and the parameters. The layer's
	// skillsets show by name, ticked until unticked; the starter's own can be
	// added. The list travels only once touched (`skillsets` stays undefined
	// until then): absent means the layer's. A pill counts the changes. The
	// component reads the flow's declaration itself, so a form only carries a
	// flow name and the layer.
	import { untrack, type Snippet } from 'svelte';
	import { errorMessage } from '$lib/core/errors';
	import { api } from '$lib/api';
	import type { Flow, Model, OpenMergeRequest, ParamDecl, SkillsetRef } from '$lib/domain';
	import SkillsetPicker from '$lib/skills/SkillsetPicker.svelte';
	import { KNOWN_PARAMS } from '$lib/domain/flowdoc';
	import ParamFields from '$lib/flow/ParamFields.svelte';
	import { modelHarnessKinds } from '$lib/flow/paramValues';
	import { t } from '$lib/i18n/index.svelte';
	import CheckboxGroup from '$lib/ui/CheckboxGroup.svelte';
	import Select, { type SelectOption } from '$lib/ui/Select.svelte';

	let {
		projectId,
		flowName,
		params = $bindable({}),
		mr = $bindable(0),
		askMR = true,
		skillsets = $bindable(undefined),
		baseSkillsets = [],
		under = {},
		layer = 'configuration',
		layerId = '',
		open = false,
		ready = $bindable(true),
		declared = $bindable(undefined),
		idPrefix = 'sro',
		top,
		bottom
	}: {
		projectId: string;
		/** The flow the run will use; '' = none yet (only `top` shows). */
		flowName: string;
		/** Overrides for this run only; empty values never travel. */
		params: Record<string, string>;
		/** The merge request to start the run on (0 = none picked), asked for
		 *  when the flow's runs are started on one. None is preselected. */
		mr?: number;
		/** Ask which merge request (not on a merge request's own page). */
		askMR?: boolean;
		/** The skillsets to install; undefined until the person touches them
		 *  (the layer's then apply). */
		skillsets?: SkillsetRef[];
		/** The layer's own skillsets, by name. */
		baseSkillsets?: { id: string; name: string }[];
		/** The layer's parameter values: what applies when a field is empty. */
		under?: Record<string, string>;
		/** What the layer is: a configuration, the run a rerun comes from, or
		 *  only the flow's defaults (a flow picked by hand). */
		layer?: 'configuration' | 'run' | 'flow';
		/** Which one of its kind the layer is (a configuration's id): another
		 *  starts untouched again, even with the same skillsets. */
		layerId?: string;
		/** Open Customize by itself (a configuration with a problem, a flow
		 *  picked by hand). */
		open?: boolean;
		/** Out: false while a merge request is still to be picked. */
		ready?: boolean;
		/** Out: the names of the parameters the flow declares, once it is
		 *  read (undefined before, or when it cannot be). */
		declared?: string[];
		idPrefix?: string;
		/** Inside Customize, first: the flow picker of a start by hand. */
		top?: Snippet;
		/** Inside Customize, last: "Save as a configuration…". */
		bottom?: Snippet;
	} = $props();

	let flow = $state<Flow | null>(null);
	let harnesses = $state<{ kind: string; label: string; id: string }[]>([]);
	let modelsByKind = $state<Record<string, Model[]>>({});
	let loadError = $state('');
	let expanded = $state(false);
	$effect(() => {
		if (open) expanded = true;
	});

	// A flow whose runs are started on a merge request someone opened: the
	// form asks which, with none picked for the person.
	const onMR = $derived(askMR && flow?.operatesOn === 'merge_request');
	let openMRs = $state<OpenMergeRequest[] | null>(null);
	let mrError = $state('');
	$effect(() => {
		ready = !onMR || mr !== 0;
	});
	$effect(() => {
		if (!onMR || !projectId) {
			openMRs = null;
			mr = 0;
			return;
		}
		let live = true;
		api.projects.mergeRequests(projectId).then(
			(rows) => {
				if (!live) return;
				const list = rows.map((r) => r.mr);
				openMRs = list;
				mrError = '';
				if (!list.some((m) => m.iid === mr)) mr = 0;
			},
			(e: unknown) => {
				if (!live) return;
				openMRs = [];
				mrError = errorMessage(e);
			}
		);
		return () => {
			live = false;
		};
	});

	const known = $derived(
		KNOWN_PARAMS.map((n) => flow?.parameters.find((p) => p.name === n)).filter(
			(p): p is ParamDecl => !!p
		)
	);
	const own = $derived((flow?.parameters ?? []).filter((p) => !p.known));
	const overridden = $derived(Object.values(params).filter((v) => v.trim() !== '').length);
	// The harness kinds the flow's model parameters run on, as the form
	// stands: this run's overrides over the layer underneath.
	const neededKinds = $derived(modelHarnessKinds(flow?.parameters ?? [], [params, under]));

	$effect(() => {
		const pid = projectId;
		const name = flowName;
		if (!pid || !name) {
			flow = null;
			declared = undefined;
			loadError = '';
			return;
		}
		let live = true;
		Promise.all([
			api.flows.getInWorkshop(pid, name),
			api.projects.harnesses(pid).catch(() => [])
		]).then(
			([f, hs]) => {
				if (!live) return;
				flow = f;
				declared = f.parameters.map((d) => d.name);
				harnesses = hs.map((h) => ({ kind: h.kind, label: `${h.kind} · ${h.name}`, id: h.id }));
				loadError = '';
				// Overrides of parameters this flow does not declare are dropped.
				const names = new Set(declared);
				const kept = Object.fromEntries(Object.entries(params).filter(([k]) => names.has(k)));
				if (Object.keys(kept).length !== Object.keys(params).length) params = kept;
			},
			(e: unknown) => {
				if (!live) return;
				flow = null;
				declared = undefined;
				loadError = errorMessage(e);
			}
		);
		return () => {
			live = false;
		};
	});

	// Each model field suggests what its harness lists — best effort: a
	// harness that cannot list leaves the field free text. Fetched once per
	// kind.
	const asked = new Set<string>();
	$effect(() => {
		for (const kind of neededKinds) {
			const h = harnesses.find((x) => x.kind === kind);
			if (!h || asked.has(kind)) continue;
			asked.add(kind);
			api.projects.harnessModels(projectId, h.id).then(
				(m) => (modelsByKind = { ...modelsByKind, [kind]: m }),
				() => (modelsByKind = { ...modelsByKind, [kind]: [] })
			);
		}
	});

	function set(name: string, value: string) {
		const next = { ...params };
		if (value.trim()) next[name] = value;
		else delete next[name];
		params = next;
	}

	// Overrides belong to the layer they were typed over: another layer —
	// another configuration, even of the same flow — starts with none, so
	// one choice's values never travel with the next. The overrides a form
	// mounts with stay.
	let layerKey = untrack(() => `${layer} ${layerId}`);
	$effect(() => {
		const key = `${layer} ${layerId}`;
		if (key === layerKey) return;
		layerKey = key;
		untrack(() => {
			if (Object.keys(params).length) params = {};
		});
	});

	// Skillsets: the layer's still ticked, then the starter's own added. A
	// new layer — another configuration, even one listing the same sets —
	// starts untouched again.
	let kept = $state<string[]>([]);
	let added = $state<SkillsetRef[]>([]);
	const baseKey = $derived(baseSkillsets.map((s) => s.id).join(' '));
	$effect(() => {
		void layer;
		void layerId;
		const ids = baseKey ? baseKey.split(' ') : [];
		untrack(() => {
			kept = ids;
			added = [];
			skillsets = undefined;
		});
	});
	function touch() {
		const picked: SkillsetRef[] = kept.map((id) => ({ id }));
		for (const r of added) if (!kept.includes(r.id)) picked.push(r);
		skillsets = picked;
	}
	const skillsetChanges = $derived(
		skillsets === undefined
			? 0
			: baseSkillsets.length - kept.length + added.filter((r) => !kept.includes(r.id)).length
	);
	const changes = $derived(overridden + skillsetChanges);
	const baseOptions = $derived(
		baseSkillsets.map((s) => ({ value: s.id, label: s.name, detail: t(`run.start.from.${layer}`) }))
	);

	// iids are numbers; the picker's values are strings.
	const mrOptions = $derived<SelectOption[]>(
		(openMRs ?? []).map((m) => ({
			value: String(m.iid),
			label: `!${m.iid} · ${m.title} — ${m.author}${m.draft ? ` · ${t('run.start.mrDraft')}` : ''}${
				m.fork ? ` · ${t('run.start.mrFork')}` : ''
			}`
		}))
	);
</script>

{#if flow && onMR}
	<div class="field">
		<label for="{idPrefix}-mr">{t('run.start.mr')}</label>
		{#if openMRs === null}
			<span class="help">{t('run.start.mrLoading')}</span>
		{:else if openMRs.length}
			<Select
				id="{idPrefix}-mr"
				options={mrOptions}
				value={String(mr)}
				onchange={(v) => (mr = Number(v))}
				placeholder={t('run.start.mrPick')}
			/>
			<span class="help wide-only">{t('run.start.mrHelp')}</span>
		{:else}
			<span class="help hue-warning">{mrError || t('run.start.mrNone')}</span>
		{/if}
	</div>
{/if}
<details class="card-in adv" bind:open={expanded}>
	<summary>
		{t('run.start.customize')}
		<span class="faint wide-only">{t('run.start.customizeWhat')}</span>
		{#if changes}<span class="pill sm tint-brand">{t('run.start.changes', { count: changes })}</span
			>{/if}
	</summary>
	<div class="body">
		{@render top?.()}
		{#if flow}
			<p class="help wide-only">{t(`run.start.help.${layer}`)}</p>
			<div class="field">
				<span class="field-label">{t('run.start.skillsets')}</span>
				{#if baseOptions.length}
					<CheckboxGroup
						options={baseOptions}
						value={kept}
						onchange={(v) => {
							kept = v;
							touch();
						}}
						label={t('run.start.skillsetsLayer')}
					/>
					<span class="field-label sub">{t('run.start.addYours')}</span>
				{/if}
				<SkillsetPicker
					bind:value={
						() => added,
						(v) => {
							added = v;
							touch();
						}
					}
					{idPrefix}
				/>
			</div>
			<ParamFields
				params={known}
				all={flow.parameters}
				values={params}
				{under}
				underLabel={layer === 'run' ? 'run' : 'configuration'}
				{harnesses}
				{modelsByKind}
				idPrefix={`${idPrefix}-p`}
				onchange={set}
			/>
			{#if own.length}
				<ParamFields
					params={own}
					all={flow.parameters}
					values={params}
					{under}
					underLabel={layer === 'run' ? 'run' : 'configuration'}
					{harnesses}
					{modelsByKind}
					idPrefix={`${idPrefix}-p`}
					onchange={set}
				/>
			{/if}
			{@render bottom?.()}
		{:else if loadError}
			<div class="help hue-warning">{t('run.start.loadError', { error: loadError })}</div>
		{/if}
	</div>
</details>

<style>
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
	.body p {
		margin: 0;
	}
	.sub {
		margin-top: 6px;
	}
</style>
