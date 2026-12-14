<script lang="ts">
	// Workshop automations tab: how runs begin without a person pressing
	// Start. The workshop's rules with what the watcher last did with each,
	// a pause toggle, and a form the server validates the way a firing
	// would be — so a refusal names what the watcher could not run.
	import { errorMessage } from '$lib/core/errors';
	import { t } from '$lib/i18n/index.svelte';
	import { api } from '$lib/api';
	import type {
		Automation,
		AutomationDraft,
		AutomationKind,
		Configuration,
		Integration,
		Project,
		TicketRecord,
		TicketRow
	} from '$lib/domain';
	import { projectCan } from '$lib/domain';
	import type { OperatesOn } from '$lib/domain/flowdoc';
	import { ago, fmtAbs } from '$lib/core/format';
	import { to } from '$lib/core/urls';
	import Modal from '$lib/ui/Modal.svelte';
	import Segmented from '$lib/ui/Segmented.svelte';
	import Select, { type SelectOption } from '$lib/ui/Select.svelte';
	import Toggle from '$lib/ui/Toggle.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import HeaderAction from '$lib/ui/HeaderAction.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import { confirmDialog } from '$lib/ui/confirm.svelte';
	import { toast } from '$lib/ui/toast.svelte';
	import { I } from '$lib/design/icons';
	import { ticketSourceLabel } from './form/TicketSourceSection.svelte';

	let { project, integrations }: { project: Project; integrations: Integration[] | null } =
		$props();

	/** Creating, editing (enabling too) and deleting need project:author. */
	const canWrite = $derived(projectCan(project, 'project:author'));
	const deny = $derived(canWrite ? undefined : t('common.needsPermission'));

	let rows = $state<Automation[] | null>(null);
	let error = $state('');
	async function load() {
		try {
			rows = await api.automations.list(project.id);
			error = '';
		} catch (e) {
			error = errorMessage(e);
		}
	}
	$effect(() => {
		void project.id;
		void load();
	});

	// The configurations an automation may start on (its only start setting).
	// Until they are read (or when reading them failed) the form keeps the
	// saved pick and does not save: an empty list must not clear it.
	let configurations = $state<Configuration[] | null>(null);
	let configurationsError = $state('');
	function loadConfigurations() {
		configurationsError = '';
		api.configurations.list(project.id).then(
			(list) => (configurations = list),
			(e) => (configurationsError = errorMessage(e))
		);
	}
	$effect(() => {
		void project.id;
		loadConfigurations();
	});
	const configurationName = (id: string) =>
		configurations?.find((c) => c.id === id)?.name ??
		t('workshop.automations.unknownConfiguration');

	// A cron fires one ticket, picked by its key from the workshop's open
	// live list: saving makes a remote issue's record when it has none
	// (best effort — without the list the picker says there are none).
	let tickets = $state<TicketRow[] | null>(null);
	$effect(() => {
		const id = project.id;
		api.projects.tickets(id, { done: 'open', limit: 100 }).then(
			(page) => (tickets = page.tickets),
			() => (tickets = [])
		);
	});

	// A saved cron's ticket, by its record: its title for the summary and its
	// key for the picker. Each id is read once; until then, or when it cannot
	// be read, the id stands in (and the next load asks again).
	const asked = new Set<string>();
	let records = $state<Record<string, TicketRecord>>({});
	$effect(() => {
		for (const a of rows ?? []) {
			const id = a.ticketId;
			if (a.kind !== 'cron' || !id || asked.has(id)) continue;
			asked.add(id);
			api.tickets.get(id).then(
				(r) => (records[id] = r),
				() => asked.delete(id)
			);
		}
	});

	// A tracker query polls the workshop's own source.
	const source = $derived((integrations ?? []).find((i) => i.id === project.ticketSourceId));
	const sourceName = $derived(
		source ? ticketSourceLabel(source) : t('workshop.automations.theSource')
	);
	const ticketTitle = (id: string) => records[id]?.ticket.title ?? id;
	const kindLabel = (k: AutomationKind) =>
		k === 'cron'
			? t('workshop.automations.kindCron')
			: k === 'merge_request'
				? t('workshop.automations.kindMR')
				: t('workshop.automations.kindTracker');
	const KINDS = $derived<{ value: AutomationKind; label: string }[]>([
		{ value: 'tracker_query', label: t('workshop.automations.kindTracker') },
		{ value: 'cron', label: t('workshop.automations.kindCron') },
		{ value: 'merge_request', label: t('workshop.automations.kindMR') }
	]);
	// The repositories a merge_request automation may watch: the primary, then
	// the extras by name.
	const repoNames = $derived(['', ...(project.repos ?? []).map((r) => r.name)]);
	const repoLabel = (r: string) => (r ? r : t('workshop.automations.repoPrimary'));
	// '' is the primary repository (draft.repo unset).
	const repoOptions = $derived<SelectOption[]>(
		repoNames.map((r) => ({ value: r, label: repoLabel(r) }))
	);

	// --- the form ---
	let open = $state(false);
	let editing = $state<Automation | null>(null);
	let draft = $state<AutomationDraft>(blank());
	// What a schedule's runs are started on: a ticket picked here, or
	// nothing — a flow whose runs need none (operates_on: nothing).
	let cronOn = $state<'ticket' | 'nothing'>('ticket');
	const CRON_ON = $derived<{ value: 'ticket' | 'nothing'; label: string }[]>([
		{ value: 'ticket', label: t('workshop.automations.cronOnTicket') },
		{ value: 'nothing', label: t('workshop.automations.cronOnNothing') }
	]);
	const onNothing = $derived(draft.kind === 'cron' && cronOn === 'nothing');
	let busy = $state(false);
	let formError = $state('');
	// A configuration fits when its flow starts on what the kind's runs work on.
	const fitsOn = $derived<OperatesOn>(
		draft.kind === 'merge_request' ? 'merge_request' : onNothing ? 'nothing' : 'ticket'
	);
	const fitting = $derived((configurations ?? []).filter((c) => c.operatesOn === fitsOn));
	const configurationOptions = $derived<SelectOption[]>([
		{ value: '', label: t('workshop.automations.choose') },
		...fitting.map((c) => ({ value: c.id, label: c.name }))
	]);
	/** The pick, while it still fits the kind; the saved one until the list is read. */
	const configurationId = $derived(
		!configurations || fitting.some((c) => c.id === draft.configurationId)
			? draft.configurationId
			: ''
	);
	const fitsHelp = $derived(
		fitsOn === 'merge_request'
			? t('workshop.automations.fitsMR')
			: fitsOn === 'nothing'
				? t('workshop.automations.fitsNothing')
				: t('workshop.automations.fitsTicket')
	);

	// The ticket the edited rule fires now: picking it again keeps its record.
	const saved = $derived(editing?.ticketId ? records[editing.ticketId] : undefined);
	const ticketOptions = $derived.by<SelectOption[]>(() => {
		const opts: SelectOption[] = [
			{ value: '', label: '—' },
			...(tickets ?? []).map((tk) => ({ value: tk.key, label: `${tk.key} · ${tk.title}` }))
		];
		// No longer open, it is still the rule's.
		if (saved && !opts.some((o) => o.value === saved.key))
			opts.push({ value: saved.key, label: `${saved.key} · ${saved.ticket.title}` });
		return opts;
	});
	const ticketPick = $derived(draft.ticketKey ?? (draft.ticketId && saved ? saved.key : ''));
	function pickTicket(key: string) {
		if (saved && key === saved.key) {
			draft.ticketId = editing?.ticketId;
			draft.ticketKey = undefined;
		} else {
			draft.ticketId = undefined;
			draft.ticketKey = key || undefined;
		}
	}

	function blank(): AutomationDraft {
		return { name: '', kind: 'tracker_query', configurationId: '', enabled: true };
	}
	function startNew() {
		editing = null;
		draft = blank();
		cronOn = 'ticket';
		formError = '';
		open = true;
	}
	function startEdit(a: Automation) {
		editing = a;
		draft = {
			name: a.name,
			kind: a.kind,
			query: a.query,
			schedule: a.schedule,
			ticketId: a.ticketId,
			repo: a.repo,
			configurationId: a.configurationId,
			enabled: a.enabled
		};
		cronOn = a.kind === 'cron' && !a.ticketId ? 'nothing' : 'ticket';
		formError = '';
		open = true;
	}
	function draftOf(a: Automation, enabled: boolean): AutomationDraft {
		return {
			name: a.name,
			kind: a.kind,
			query: a.query,
			schedule: a.schedule,
			ticketId: a.ticketId,
			repo: a.repo,
			configurationId: a.configurationId,
			enabled
		};
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		if (!configurations) return;
		busy = true;
		formError = '';
		// Without a configuration it cannot be switched on.
		const d: AutomationDraft = {
			...draft,
			configurationId,
			enabled: draft.enabled && !!configurationId
		};
		// Only what the kind takes travels.
		if (d.kind !== 'tracker_query') d.query = undefined;
		if (d.kind !== 'cron') d.schedule = undefined;
		if (d.kind !== 'cron' || onNothing) {
			d.ticketId = undefined;
			d.ticketKey = undefined;
		}
		if (d.kind !== 'merge_request') d.repo = undefined;
		try {
			const saved = editing
				? await api.automations.update(project.id, editing.id, d)
				: await api.automations.create(project.id, d);
			open = false;
			toast(t('workshop.automations.saved', { name: saved.name }));
			await load();
		} catch (err) {
			formError = errorMessage(err);
		} finally {
			busy = false;
		}
	}

	async function toggle(a: Automation, enabled: boolean) {
		try {
			await api.automations.update(project.id, a.id, draftOf(a, enabled));
			await load();
		} catch (err) {
			toast(errorMessage(err));
		}
	}

	async function remove(a: Automation) {
		const ok = await confirmDialog({
			title: t('workshop.automations.deleteTitle', { name: a.name }),
			body: t('workshop.automations.deleteBody'),
			action: t('workshop.automations.deleteAction')
		});
		if (!ok) return;
		try {
			await api.automations.remove(project.id, a.id);
			toast(t('workshop.automations.deleted', { name: a.name }));
			await load();
		} catch (err) {
			toast(errorMessage(err));
		}
	}
</script>

<HeaderAction>
	<button
		class="btn-primary btn-lg page-action"
		disabled={!canWrite}
		title={deny}
		onclick={startNew}
		>{I.add} <span class="page-action-label">{t('workshop.automations.new')}</span></button
	>
</HeaderAction>

<p class="lede wide-only">{t('workshop.automations.lede')}</p>

{#if error && !rows}
	<ErrorCard cause={t('workshop.automations.loadError')} detail={error} onretry={load} />
{:else if !rows}
	<Skeleton pane lines={4} />
{:else if !rows.length}
	<EmptyState
		compact
		title={t('workshop.automations.emptyTitle')}
		text={t('workshop.automations.emptyText')}
	>
		<button class="btn-primary" disabled={!canWrite} title={deny} onclick={startNew}
			>{I.add} {t('workshop.automations.new')}</button
		>
	</EmptyState>
{:else}
	<section class="pane">
		<div class="rows">
			<div class="r head ar">
				<span>{t('workshop.automations.colName')}</span><span
					>{t('workshop.automations.colFires')}</span
				><span>{t('workshop.automations.colRuns')}</span><span class="num"
					>{t('workshop.automations.colLast')}</span
				><span></span>
			</div>
			{#each rows as a (a.id)}
				<div class="r ar" class:dim={!a.enabled}>
					<span class="nm">
						<Toggle
							checked={a.enabled}
							disabled={!canWrite || !a.configurationId}
							title={deny ??
								(!a.configurationId
									? t('workshop.automations.needsConfiguration')
									: a.enabled
										? t('workshop.automations.enabled')
										: t('workshop.automations.disabled'))}
							onchange={(v) => toggle(a, v)}
						/>
						<span class="name">{a.name}</span>
						<span class="pill sm tint-muted">{kindLabel(a.kind)}</span>
					</span>
					<span class="mono small fires">
						{#if a.kind === 'cron'}
							{a.schedule} · {a.ticketId
								? ticketTitle(a.ticketId)
								: t('workshop.automations.cronNoTicket')}
						{:else if a.kind === 'merge_request'}
							{t('workshop.automations.mrSummary', { repo: repoLabel(a.repo ?? '') })}
						{:else}
							{sourceName}{a.query ? ` · ${a.query}` : ''}
						{/if}
					</span>
					<!-- A phone shows the configuration only when it is missing. -->
					<span class="small cfg" class:wide-only={!!a.configurationId}>
						{#if a.configurationId}
							{configurationName(a.configurationId)}
						{:else}
							<span class="hue-warning">{t('workshop.automations.noConfiguration')}</span>
						{/if}
					</span>
					<span class="num small last">
						{#if a.lastFiredAt}
							<span class="wide-only" title={fmtAbs(a.lastFiredAt)}
								>{t('workshop.automations.fired', { ago: ago(a.lastFiredAt) })}</span
							>
						{:else if a.lastPolledAt}
							<span class="wide-only" title={fmtAbs(a.lastPolledAt)}
								>{t('workshop.automations.polled', { ago: ago(a.lastPolledAt) })}</span
							>
						{:else}
							<span class="faint wide-only">{t('workshop.automations.never')}</span>
						{/if}
						{#if a.lastError}<span class="hue-warning err-line" title={a.lastError}
								>{a.lastError}</span
							>{/if}
					</span>
					<span class="acts">
						<button class="btn-sm" disabled={!canWrite} title={deny} onclick={() => startEdit(a)}
							>{t('workshop.automations.edit')}</button
						>
						<button class="btn-sm" disabled={!canWrite} title={deny} onclick={() => remove(a)}
							>{t('workshop.automations.delete')}</button
						>
					</span>
				</div>
			{/each}
		</div>
	</section>
{/if}

{#if open}
	<Modal
		bind:open
		title={editing
			? t('workshop.automations.formEdit', { name: editing.name })
			: t('workshop.automations.formNew')}
		width={640}
		onclose={() => (open = false)}
	>
		<form id="automation-form" class="af" onsubmit={save}>
			<div class="field">
				<label for="au-name">{t('workshop.automations.name')}</label>
				<input
					id="au-name"
					bind:value={draft.name}
					required
					autocomplete="off"
					enterkeyhint="next"
				/>
			</div>
			<div class="field">
				<span class="caption">{t('workshop.automations.kind')}</span>
				<Segmented
					options={KINDS}
					value={draft.kind}
					size="sm"
					glass={false}
					label={t('workshop.automations.kind')}
					onchange={(v) => (draft.kind = v)}
				/>
			</div>
			{#if draft.kind === 'tracker_query'}
				<div class="field">
					<label for="au-query">{t('workshop.automations.query')}</label>
					<input
						id="au-query"
						class="mono"
						bind:value={draft.query}
						autocapitalize="off"
						autocomplete="off"
						spellcheck="false"
					/>
					<span class="help"
						>{t('workshop.automations.polls', { source: sourceName })}
						{t('workshop.automations.queryHelp')}</span
					>
				</div>
			{:else if draft.kind === 'merge_request'}
				<div class="field">
					<label for="au-repo">{t('workshop.automations.repo')}</label>
					<Select
						id="au-repo"
						options={repoOptions}
						value={draft.repo ?? ''}
						onchange={(v) => (draft.repo = v || undefined)}
					/>
					<span class="help">{t('workshop.automations.repoHelp')}</span>
				</div>
			{:else}
				<div class="field">
					<label for="au-schedule">{t('workshop.automations.schedule')}</label>
					<input
						id="au-schedule"
						class="mono"
						bind:value={draft.schedule}
						placeholder="0 9 * * 1-5"
						autocapitalize="off"
						autocomplete="off"
						spellcheck="false"
					/>
					<span class="help">{t('workshop.automations.scheduleHelp')}</span>
				</div>
				<div class="field">
					<span class="caption">{t('workshop.automations.cronOn')}</span>
					<Segmented
						options={CRON_ON}
						value={cronOn}
						size="sm"
						glass={false}
						label={t('workshop.automations.cronOn')}
						onchange={(v) => (cronOn = v)}
					/>
					{#if onNothing}
						<span class="help">{t('workshop.automations.cronOnNothingHelp')}</span>
					{/if}
				</div>
				{#if !onNothing}
					<div class="field">
						<label for="au-ticket">{t('workshop.automations.ticket')}</label>
						{#if ticketOptions.length > 1}
							<Select
								id="au-ticket"
								options={ticketOptions}
								value={ticketPick}
								onchange={pickTicket}
							/>
						{:else}
							<div class="help hue-warning">{t('workshop.automations.noTickets')}</div>
						{/if}
						<span class="help wide-only">{t('workshop.automations.ticketHelp')}</span>
					</div>
				{/if}
			{/if}
			<div class="field">
				<label for="au-configuration">{t('workshop.automations.configuration')}</label>
				{#if configurationsError}
					<div class="help hue-warning" role="alert">
						{t('workshop.automations.configurationsError', { error: configurationsError })}
						<button type="button" class="btn-ghost btn-sm" onclick={loadConfigurations}
							>{t('ui.error.retry')}</button
						>
					</div>
				{:else if configurations && !fitting.length}
					<div class="help hue-warning">
						{t('workshop.automations.noneFits')}
						<a href={to.workshop(project.id, 'configurations')}
							>{t('page.workshops.configurations')}</a
						>
					</div>
				{:else}
					<Select
						id="au-configuration"
						options={configurationOptions}
						value={configurationId}
						disabled={!configurations}
						placeholder={configurations
							? undefined
							: t('workshop.automations.configurationsLoading')}
						onchange={(v) => (draft.configurationId = v)}
					/>
				{/if}
				<span class="help wide-only">{fitsHelp}</span>
				{#if editing && !editing.configurationId && !configurationId}
					<div class="help hue-warning">{t('workshop.automations.noConfiguration')}</div>
				{/if}
			</div>
			<Toggle
				checked={draft.enabled && !!configurationId}
				disabled={!configurationId}
				title={configurationId ? undefined : t('workshop.automations.needsConfiguration')}
				label={t('workshop.automations.startEnabled')}
				onchange={(v) => (draft.enabled = v)}
			/>
			{#if formError}<div class="error">{formError}</div>{/if}
		</form>
		{#snippet footer()}
			<button type="button" class="btn-ghost" onclick={() => (open = false)}
				>{t('common.cancel')}</button
			>
			<button
				class="btn-primary"
				type="submit"
				form="automation-form"
				disabled={busy || !draft.name.trim() || !configurations}
				aria-busy={busy}
				>{busy
					? t('workshop.automations.saving')
					: editing
						? t('workshop.automations.save')
						: t('workshop.automations.create')}</button
			>
		{/snippet}
	</Modal>
{/if}

<style>
	.ar {
		grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr) minmax(0, 1fr) 170px auto;
	}
	.nm {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}
	.nm .name {
		font-weight: 600;
		color: var(--text);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.fires {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.dim {
		opacity: var(--o-dim);
	}
	.last {
		display: flex;
		flex-direction: column;
		align-items: flex-end;
		gap: 2px;
	}
	.err-line {
		display: block;
		max-width: 170px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.acts {
		display: flex;
		gap: 6px;
		justify-content: flex-end;
	}
	.af {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.caption {
		display: block;
		margin-bottom: 6px;
	}
	/* A phone: the rule (its switch, name and kind) and its buttons, what it
	   fires on under them; a missing configuration and the last error stay,
	   the column heads and the last time go. */
	@media (max-width: 760px) {
		.ar {
			grid-template-columns: minmax(0, 1fr) auto;
			row-gap: 4px;
		}
		.head.ar {
			display: none;
		}
		.nm {
			grid-column: 1;
			grid-row: 1;
		}
		.acts {
			grid-column: 2;
			grid-row: 1;
		}
		.fires,
		.cfg,
		.last {
			grid-column: 1 / -1;
		}
		.last {
			align-items: flex-start;
		}
		.last:not(:has(.err-line)) {
			display: none;
		}
		/* No tooltip under a finger: the error wraps, whole. */
		.err-line {
			max-width: none;
			white-space: normal;
		}
	}
	@media (pointer: coarse) {
		.acts {
			gap: 8px;
		}
	}
</style>
