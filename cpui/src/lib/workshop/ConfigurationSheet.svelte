<script lang="ts">
	// A configuration of the workshop: a name, a line of description, values
	// for the flow's parameters and the skillsets its runs install. The flow's
	// document stays as it is and its defaults fill what is left empty; a
	// start may still override any value. The flow, the harnesses and the
	// skillsets are read through the workshop (its owner's), so a maintainer
	// who is not the owner sees what the configuration may use. Saving runs
	// the server's checks; a refusal shows here and the sheet stays.
	import { errorMessage } from '$lib/core/errors';
	import { api } from '$lib/api';
	import {
		projectCan,
		type Configuration,
		type Flow,
		type Model,
		type ParamDecl,
		type Project,
		type ProjectHarness,
		type SkillsetRef
	} from '$lib/domain';
	import { KNOWN_PARAMS } from '$lib/domain/flowdoc';
	import ParamFields from '$lib/flow/ParamFields.svelte';
	import { modelHarnessKinds } from '$lib/flow/paramValues';
	import SkillsetPicker from '$lib/skills/SkillsetPicker.svelte';
	import { statusParams } from './statusParams';
	import Modal from '$lib/ui/Modal.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import { t } from '$lib/i18n/index.svelte';
	import { onMount } from 'svelte';

	let {
		project,
		flowName,
		configuration,
		copy,
		onclose,
		onsaved
	}: {
		project: Project;
		/** The flow it configures, read through the workshop. */
		flowName: string;
		/** What the form starts from: the one edited, or the one duplicated. */
		configuration?: Configuration;
		/** A duplicate's name: saving creates a new configuration. */
		copy?: string;
		onclose: () => void;
		onsaved: (c: Configuration) => void;
	} = $props();

	const editing = $derived(configuration && copy === undefined ? configuration : undefined);
	/** Saving a configuration needs project:author. */
	const canWrite = $derived(projectCan(project, 'project:author'));
	const deny = $derived(canWrite ? undefined : t('common.needsPermission'));

	let open = $state(true);
	let flow = $state<Flow | null>(null);
	let name = $state('');
	let description = $state('');
	let values = $state<Record<string, string>>({});
	let skillsets = $state<SkillsetRef[]>([]);
	let stale = $state<string[]>([]);
	let projectHarnesses = $state<ProjectHarness[]>([]);
	let modelsByKind = $state<Record<string, Model[]>>({});
	let statusNames = $state<string[]>([]);
	let readsStatus = $state<string[]>([]);
	let loading = $state(true);
	let busy = $state(false);
	let error = $state('');

	const parameters = $derived(flow?.parameters ?? []);
	// The engine-known names first, in their fixed order; then the flow's own.
	const known = $derived(
		KNOWN_PARAMS.map((n) => parameters.find((p) => p.name === n)).filter((p): p is ParamDecl => !!p)
	);
	const own = $derived(parameters.filter((p) => !p.known));
	const harnesses = $derived(
		projectHarnesses.map((h) => ({ kind: h.kind, label: `${h.kind} · ${h.name}`, id: h.id }))
	);
	// The harness kinds the flow's model parameters run on, as the sheet
	// stands: each model field suggests its own harness's models.
	const neededKinds = $derived(modelHarnessKinds(parameters, [values]));
	// The workshop secrets the document reads, as the server finds them.
	const secrets = $derived([
		...new Set([...(flow?.yaml ?? '').matchAll(/\$\{secrets\.([^}]*)\}/g)].map((m) => m[1]))
	]);
	const needsSecrets = $derived(secrets.length > 0 && !projectCan(project, 'project:secrets'));
	// The names of the sets it already installs, should the list not hold one.
	const names = $derived.by(() => {
		const c = configuration;
		return Object.fromEntries((c?.skillsets ?? []).map((id, i) => [id, c?.skillsetNames[i] ?? id]));
	});

	onMount(async () => {
		const from = configuration;
		name = copy ?? from?.name ?? '';
		description = from?.description ?? '';
		skillsets = (from?.skillsets ?? []).map((id) => ({ id }));
		try {
			const [f, hs] = await Promise.all([
				api.flows.getInWorkshop(project.id, flowName),
				api.projects.harnesses(project.id).catch(() => [] as ProjectHarness[])
			]);
			flow = f;
			projectHarnesses = hs;
			const declared = new Set(f.parameters.map((p) => p.name));
			const next: Record<string, string> = {};
			const gone: string[] = [];
			for (const [k, v] of Object.entries(from?.params ?? {})) {
				if (declared.has(k)) next[k] = v;
				else gone.push(k);
			}
			values = next;
			stale = gone.sort();
			void loadStatuses(f);
		} catch (e) {
			error = errorMessage(e);
		} finally {
			loading = false;
		}
	});

	// The status parameters and the source's statuses they suggest — best
	// effort: without them the field is plain text. Read through the
	// workshop: its source is its owner's.
	async function loadStatuses(f: Flow) {
		try {
			readsStatus = statusParams(f.yaml, await api.system.actions());
			if (!readsStatus.length) return;
			const list = await api.projects.ticketStatuses(project.id);
			statusNames = [...list.statuses].sort((a, b) => a.position - b.position).map((x) => x.name);
		} catch {
			// Suggestions only.
		}
	}

	// Each model field suggests what its harness lists — best effort: a
	// harness that cannot list leaves the field free text. Fetched once per
	// kind, through the workshop.
	const asked = new Set<string>();
	$effect(() => {
		for (const kind of neededKinds) {
			const h = harnesses.find((x) => x.kind === kind);
			if (!h || asked.has(kind)) continue;
			asked.add(kind);
			api.projects.harnessModels(project.id, h.id).then(
				(m) => (modelsByKind = { ...modelsByKind, [kind]: m }),
				() => (modelsByKind = { ...modelsByKind, [kind]: [] })
			);
		}
	});

	async function save(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		const input = {
			name: name.trim(),
			description: description.trim(),
			flowName,
			// An empty value is not stored: the flow's default applies.
			params: Object.fromEntries(Object.entries(values).filter(([, v]) => v !== '')),
			skillsets: skillsets.map((r) => r.id)
		};
		try {
			onsaved(
				editing
					? await api.configurations.update(project.id, editing.id, input)
					: await api.configurations.create(project.id, input)
			);
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<Modal
	bind:open
	title={t('workshop.configurations.sheet.title', { name: flowName })}
	width={640}
	{onclose}
>
	<form id="configuration-sheet" class="cs" onsubmit={save}>
		<p class="wide-only">{t('workshop.configurations.sheet.intro')}</p>
		<div class="grid2">
			<div class="field">
				<label for="cs-name">{t('workshop.configurations.sheet.name')}</label>
				<input id="cs-name" bind:value={name} required autocomplete="off" />
			</div>
			<div class="field">
				<label for="cs-desc">{t('workshop.configurations.sheet.description')}</label>
				<input id="cs-desc" bind:value={description} autocomplete="off" />
				<span class="help wide-only">{t('workshop.configurations.sheet.descriptionHelp')}</span>
			</div>
		</div>
		{#if loading}
			<Skeleton lines={5} />
		{:else if flow}
			{#if stale.length}
				<div class="help hue-warning">
					{t('workshop.configurations.sheet.stale', { names: stale.join(', ') })}
				</div>
			{/if}
			<h3>{t('workshop.configurations.sheet.known')}</h3>
			<ParamFields
				params={known}
				all={parameters}
				{values}
				{harnesses}
				{modelsByKind}
				statusParams={readsStatus}
				statuses={statusNames}
				idPrefix="cs"
				onchange={(n, v) => (values[n] = v)}
			/>
			<h3>{t('workshop.configurations.sheet.own')}</h3>
			{#if own.length}
				<ParamFields
					params={own}
					all={parameters}
					{values}
					{harnesses}
					{modelsByKind}
					statusParams={readsStatus}
					statuses={statusNames}
					idPrefix="cs"
					onchange={(n, v) => (values[n] = v)}
				/>
			{:else}
				<p class="faint">{t('workshop.configurations.sheet.none')}</p>
			{/if}
			<h3>
				{t('workshop.configurations.sheet.skillsets')}
				<span class="faint wide-only">· {t('workshop.configurations.sheet.skillsetsNote')}</span>
			</h3>
			<SkillsetPicker bind:value={skillsets} workshop={project.id} {names} idPrefix="cs" />
			{#if secrets.length}
				<h3>{t('workshop.configurations.sheet.secrets')}</h3>
				<div class="chips">
					{#each secrets as s (s)}<span class="tag">{s}</span>{/each}
				</div>
				{#if needsSecrets}
					<div class="help hue-warning">{t('workshop.configurations.sheet.secretsNotice')}</div>
				{/if}
			{/if}
		{/if}
		{#if error}<div class="error" role="alert">{error}</div>{/if}
	</form>
	{#snippet footer()}
		<span class="grow"></span>
		<button type="button" class="btn-ghost" onclick={onclose}>{t('common.cancel')}</button>
		<button
			class="btn-primary"
			type="submit"
			form="configuration-sheet"
			disabled={!canWrite || needsSecrets || busy || loading || !flow || !name.trim()}
			title={deny ?? (needsSecrets ? t('workshop.configurations.sheet.secretsNotice') : undefined)}
			aria-busy={busy}
			>{busy
				? t('workshop.configurations.sheet.saving')
				: t('workshop.configurations.sheet.save')}</button
		>
	{/snippet}
</Modal>

<style>
	.cs {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.cs p {
		margin: 0;
	}
	.cs h3 {
		margin: 6px 0 0;
		font-size: var(--fs-ui);
	}
	.cs h3 .faint {
		font-weight: 400;
	}
</style>
