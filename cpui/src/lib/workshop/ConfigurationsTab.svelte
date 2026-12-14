<script lang="ts">
	// Workshop → Configurations: the defaults on top, then the workshop's
	// configurations grouped by flow. "Configure a flow" picks one of the
	// owner's flows (read through the workshop) and opens the sheet; a row is
	// edited, duplicated under a new name, or deleted with the defaults that
	// name it. Without project:author it is read-only.
	import { errorMessage } from '$lib/core/errors';
	import { api } from '$lib/api';
	import {
		projectCan,
		type Configuration,
		type ConfigurationDefault,
		type Flow,
		type Project
	} from '$lib/domain';
	import type { OperatesOn } from '$lib/domain/flowdoc';
	import { to } from '$lib/core/urls';
	import { t } from '$lib/i18n/index.svelte';
	import { I } from '$lib/design/icons';
	import ConfigurationDefaults from './ConfigurationDefaults.svelte';
	import ConfigurationSheet from './ConfigurationSheet.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import HeaderAction from '$lib/ui/HeaderAction.svelte';
	import Modal from '$lib/ui/Modal.svelte';
	import SectionHeader from '$lib/ui/SectionHeader.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import { toast } from '$lib/ui/toast.svelte';

	let {
		project,
		configurations,
		defaults,
		error,
		onreload
	}: {
		project: Project;
		/** null while loading (or when it failed: see error). */
		configurations: Configuration[] | null;
		defaults: ConfigurationDefault[] | null;
		error: string;
		onreload: () => unknown;
	} = $props();

	/** Changing configurations and defaults needs project:author. */
	const canWrite = $derived(projectCan(project, 'project:author'));
	const deny = $derived(canWrite ? undefined : t('common.needsPermission'));

	const groups = $derived.by(() => {
		const by = new Map<string, Configuration[]>();
		for (const c of [...(configurations ?? [])].sort((a, b) => a.name.localeCompare(b.name))) {
			by.set(c.flowName, [...(by.get(c.flowName) ?? []), c]);
		}
		return [...by.entries()]
			.sort(([a], [b]) => a.localeCompare(b))
			.map(([flowName, rows]) => ({ flowName, rows, head: rows[0] }));
	});

	const kindLabel = (k: OperatesOn | '' | undefined) =>
		k ? t(`workshop.configurations.kind.${k}`) : t('workshop.configurations.kind.unknown');
	const origin = (builtin: boolean) =>
		builtin
			? t('workshop.configurations.builtin')
			: project.ownerHandle
				? t('workshop.configurations.owners', { handle: project.ownerHandle })
				: t('workshop.configurations.yours');
	const what = (d: ConfigurationDefault) =>
		d.kind === 'ticket'
			? d.type
				? t('workshop.configurations.what.ticketType', { type: d.type })
				: t('workshop.configurations.what.ticketAny')
			: t(`workshop.configurations.what.${d.kind}`);
	const defaultsOf = (c: Configuration) =>
		(defaults ?? []).filter((d) => d.configurationId === c.id);

	// --- Configure a flow: pick the flow, then the sheet.
	let picking = $state(false);
	let pickOpen = $state(false);
	let flows = $state<Flow[] | null>(null);
	let flowsError = $state('');
	async function startPick() {
		picking = true;
		pickOpen = true;
		flows = null;
		flowsError = '';
		try {
			flows = await api.flows.inWorkshop(project.id);
		} catch (e) {
			flowsError = errorMessage(e);
		}
	}

	let sheet = $state<{ flowName: string; configuration?: Configuration; copy?: string } | null>(
		null
	);
	function pickFlow(f: Flow) {
		picking = false;
		sheet = { flowName: f.name };
	}
	// A duplicate's name: "<name> copy", numbered past the names taken.
	function copyName(c: Configuration) {
		const taken = new Set((configurations ?? []).map((x) => x.name));
		const base = t('workshop.configurations.copyName', { name: c.name });
		let name = base;
		for (let n = 2; taken.has(name); n++) name = `${base} ${n}`;
		return name;
	}

	// --- Delete, with the defaults that go with it.
	let deleting = $state<Configuration | null>(null);
	let delOpen = $state(false);
	let delBusy = $state(false);
	let delError = $state('');
	function askDelete(c: Configuration) {
		deleting = c;
		delOpen = true;
		delError = '';
	}
	async function remove() {
		const c = deleting;
		if (!c) return;
		delBusy = true;
		delError = '';
		try {
			await api.configurations.remove(project.id, c.id);
			deleting = null;
			toast(t('workshop.configurations.deleted', { name: c.name }));
			await onreload();
		} catch (e) {
			// Refused while an automation names it: the server says which.
			delError = errorMessage(e);
		} finally {
			delBusy = false;
		}
	}
</script>

<HeaderAction>
	<button
		class="btn-primary btn-lg page-action"
		disabled={!canWrite}
		title={deny}
		onclick={startPick}
		>{I.add} <span class="page-action-label">{t('workshop.configurations.configure')}</span></button
	>
</HeaderAction>

<p class="lede">{t('workshop.configurations.lede')}</p>

{#if error && !configurations}
	<ErrorCard cause={t('workshop.configurations.loadError')} detail={error} onretry={onreload} />
{:else if !configurations}
	<Skeleton pane lines={5} />
{:else}
	<div class="sections">
		<ConfigurationDefaults
			{project}
			{configurations}
			defaults={defaults ?? []}
			onchanged={onreload}
		/>

		<section class="col">
			<SectionHeader title={t('workshop.configurations.title')} count={configurations.length} />
			{#if !configurations.length}
				<EmptyState
					compact
					title={t('workshop.configurations.emptyTitle')}
					text={t('workshop.configurations.emptyText')}
				>
					<button class="btn-primary" disabled={!canWrite} title={deny} onclick={startPick}
						>{I.add} {t('workshop.configurations.configure')}</button
					>
				</EmptyState>
			{:else}
				{#each groups as g (g.flowName)}
					<div class="pane rows" role="group" aria-label={g.flowName}>
						<div class="r head gh">
							<a
								class="mono"
								href={to.workshopFlow(project.id, g.flowName)}
								title={t('workshop.configurations.flowTitle')}>{g.flowName}</a
							>
							<span class="pill sm tint-muted">{kindLabel(g.head.operatesOn)}</span>
							<span class="pill sm wide-only" class:tint-brand={!g.head.flowBuiltin}
								>{origin(g.head.flowBuiltin)}</span
							>
						</div>
						{#each g.rows as c (c.id)}
							{@const ds = defaultsOf(c)}
							<div class="r cr">
								<div class="body">
									<span class="nm">{c.name}</span>
									{#if c.description}<span class="faint">{c.description}</span>{/if}
									<span class="chips wide-only">
										{#each c.skillsetNames as s, i (c.skillsets[i] ?? s)}<span class="tag">{s}</span
											>{:else}<span class="faint small"
												>{t('workshop.configurations.noSkillsets')}</span
											>{/each}
									</span>
									{#if ds.length}
										<span class="small hue-brand"
											>{t('workshop.configurations.defaultFor', {
												what: ds.map(what).join(', ')
											})}</span
										>
									{/if}
									{#if c.problem}
										<span class="small hue-warning"
											>{t('workshop.configurations.problem', { problem: c.problem })}</span
										>
									{/if}
								</div>
								<span class="acts">
									<button
										class="btn-sm"
										disabled={!canWrite}
										title={deny}
										onclick={() => (sheet = { flowName: c.flowName, configuration: c })}
										>{t('workshop.configurations.edit')}</button
									>
									<button
										class="btn-sm"
										disabled={!canWrite}
										title={deny}
										onclick={() =>
											(sheet = { flowName: c.flowName, configuration: c, copy: copyName(c) })}
										>{t('workshop.configurations.duplicate')}</button
									>
									<button
										class="btn-sm btn-danger"
										disabled={!canWrite}
										title={deny}
										onclick={() => askDelete(c)}>{t('workshop.configurations.delete')}</button
									>
								</span>
							</div>
						{/each}
					</div>
				{/each}
			{/if}
		</section>
	</div>
{/if}

{#if picking}
	<Modal
		bind:open={pickOpen}
		title={t('workshop.configurations.pick.title')}
		width={520}
		onclose={() => (picking = false)}
	>
		<p class="intro">{t('workshop.configurations.pick.intro')}</p>
		{#if flowsError}
			<ErrorCard
				cause={t('workshop.configurations.pick.loadError')}
				detail={flowsError}
				onretry={startPick}
			/>
		{:else if !flows}
			<Skeleton lines={4} />
		{:else if !flows.length}
			<p class="faint">{t('workshop.configurations.pick.none')}</p>
		{:else}
			<div class="flows">
				{#each flows as f (f.name)}
					<button class="rowbtn" onclick={() => pickFlow(f)}>
						<span class="mono">{f.name}</span>
						<span class="pill sm tint-muted">{kindLabel(f.operatesOn)}</span>
						<span class="pill sm" class:tint-brand={!f.builtin}>{origin(f.builtin)}</span>
					</button>
				{/each}
			</div>
		{/if}
	</Modal>
{/if}

{#if sheet}
	<ConfigurationSheet
		{project}
		flowName={sheet.flowName}
		configuration={sheet.configuration}
		copy={sheet.copy}
		onclose={() => (sheet = null)}
		onsaved={(c) => {
			sheet = null;
			toast(t('workshop.configurations.saved', { name: c.name }));
			void onreload();
		}}
	/>
{/if}

{#if deleting}
	{@const ds = defaultsOf(deleting)}
	<Modal
		bind:open={delOpen}
		title={t('workshop.configurations.del.title', { name: deleting.name })}
		tone="danger"
		onclose={() => (deleting = null)}
	>
		<div class="del">
			{#if ds.length}
				<p>{t('workshop.configurations.del.defaults', { what: ds.map(what).join(', ') })}</p>
			{/if}
			<p class="faint">{t('workshop.configurations.del.runs')}</p>
			{#if delError}<div class="error" role="alert">{delError}</div>{/if}
		</div>
		{#snippet footer()}
			<span class="grow"></span>
			<button type="button" class="btn-ghost" onclick={() => (deleting = null)}
				>{t('common.cancel')}</button
			>
			<button class="btn-danger-solid" disabled={delBusy} aria-busy={delBusy} onclick={remove}
				>{delBusy
					? t('workshop.configurations.del.deleting')
					: t('workshop.configurations.del.action')}</button
			>
		{/snippet}
	</Modal>
{/if}

<style>
	.gh {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.gh .mono {
		font-size: var(--fs-ui);
		font-weight: 600;
	}
	.cr {
		grid-template-columns: minmax(0, 1fr) auto;
		align-items: start;
	}
	.body {
		display: flex;
		flex-direction: column;
		gap: 3px;
		min-width: 0;
	}
	.nm {
		font-weight: 600;
		color: var(--text);
	}
	.acts {
		display: flex;
		gap: 6px;
		justify-content: flex-end;
	}
	.intro,
	.del p {
		margin: 0 0 10px;
	}
	.flows {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	.rowbtn {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	@media (max-width: 760px) {
		.cr {
			grid-template-columns: minmax(0, 1fr);
			row-gap: 6px;
		}
		.acts {
			justify-content: flex-start;
			flex-wrap: wrap;
		}
	}
	@media (pointer: coarse) {
		.acts {
			gap: 8px;
		}
	}
</style>
