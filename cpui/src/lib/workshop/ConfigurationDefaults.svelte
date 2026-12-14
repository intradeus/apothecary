<script lang="ts">
	// The workshop's defaults: which configuration a start opens on, and what
	// a start that names none gets. One line per kind of work item — tickets
	// have "any ticket" and a line per change type given its own — each
	// picking among the configurations whose flow starts on that kind. A
	// default whose configuration no longer fits is skipped and says why.
	import { errorMessage } from '$lib/core/errors';
	import { api } from '$lib/api';
	import {
		projectCan,
		TICKET_CHANGE_TYPES,
		type Configuration,
		type ConfigurationDefault,
		type DefaultKind,
		type Project
	} from '$lib/domain';
	import Select, { type SelectOption } from '$lib/ui/Select.svelte';
	import SectionHeader from '$lib/ui/SectionHeader.svelte';
	import { t } from '$lib/i18n/index.svelte';

	let {
		project,
		configurations,
		defaults,
		onchanged
	}: {
		project: Project;
		configurations: Configuration[];
		defaults: ConfigurationDefault[];
		/** A default was set or removed: read them again. */
		onchanged: () => unknown;
	} = $props();

	/** Setting a default needs project:author. */
	const canWrite = $derived(projectCan(project, 'project:author'));
	const deny = $derived(canWrite ? undefined : t('common.needsPermission'));

	type ChangeType = (typeof TICKET_CHANGE_TYPES)[number];
	interface Line {
		kind: DefaultKind;
		type: string;
		label: string;
	}

	// Types given a line here and not set yet: the line waits for a pick.
	let added = $state<string[]>([]);
	let busy = $state<string | null>(null);
	let errors = $state<Record<string, string>>({});

	const key = (l: { kind: DefaultKind; type: string }) => `${l.kind}:${l.type}`;
	const typeLabel = (type: string) =>
		t('workshop.configurations.defaults.typeLine', {
			label: t(`workshop.configurations.defaults.type.${type as ChangeType}`),
			type
		});
	const typed = $derived(
		TICKET_CHANGE_TYPES.filter(
			(ty) => added.includes(ty) || defaults.some((d) => d.kind === 'ticket' && d.type === ty)
		)
	);
	const ticketLines = $derived<Line[]>([
		{ kind: 'ticket', type: '', label: t('workshop.configurations.defaults.anyTicket') },
		...typed.map((type) => ({ kind: 'ticket' as const, type, label: typeLabel(type) }))
	]);
	const otherLines: Line[] = $derived([
		{
			kind: 'merge_request',
			type: '',
			label: t('workshop.configurations.defaults.merge_request')
		},
		{ kind: 'nothing', type: '', label: t('workshop.configurations.defaults.nothing') }
	]);
	const addable = $derived<SelectOption[]>(
		TICKET_CHANGE_TYPES.filter((ty) => !typed.includes(ty)).map((ty) => ({
			value: ty,
			label: typeLabel(ty)
		}))
	);

	const current = (l: Line) => defaults.find((d) => d.kind === l.kind && d.type === l.type);
	const byId = $derived(new Map(configurations.map((c) => [c.id, c])));

	function options(l: Line): SelectOption[] {
		const d = current(l);
		const fit = configurations.filter((c) => c.operatesOn === l.kind);
		const out: SelectOption[] = fit.map((c) => ({
			value: c.id,
			label: c.name,
			detail: c.flowName
		}));
		// A default that no longer fits stays shown as what it is.
		if (d && !fit.some((c) => c.id === d.configurationId))
			out.push({ value: d.configurationId, label: d.configurationName, disabled: true });
		if (d) out.unshift({ value: '', label: t('workshop.configurations.defaults.none') });
		return out;
	}

	async function act(l: Line, run: () => Promise<unknown>) {
		const k = key(l);
		busy = k;
		errors = { ...errors, [k]: '' };
		try {
			await run();
			await onchanged();
		} catch (e) {
			errors = { ...errors, [k]: errorMessage(e) };
		} finally {
			busy = null;
		}
	}

	const pick = (l: Line, id: string) =>
		act(l, () =>
			id
				? api.configurations.setDefault(project.id, l.kind, l.type, id)
				: api.configurations.removeDefault(project.id, l.kind, l.type)
		);

	async function removeType(l: Line) {
		if (!current(l)) {
			added = added.filter((ty) => ty !== l.type);
			return;
		}
		await act(l, () => api.configurations.removeDefault(project.id, l.kind, l.type));
		added = added.filter((ty) => ty !== l.type);
	}
</script>

{#snippet line(l: Line)}
	{@const d = current(l)}
	{@const opts = options(l)}
	{@const k = key(l)}
	<div class="r dl">
		<span class="lbl" class:typed={!!l.type}>{l.label}</span>
		<span class="pick">
			<Select
				size="sm"
				label={l.label}
				options={opts}
				value={d?.configurationId}
				placeholder={opts.length
					? t('workshop.configurations.defaults.none')
					: t('workshop.configurations.defaults.noneFits')}
				disabled={!canWrite || !opts.length || busy === k}
				title={deny}
				onchange={(v) => pick(l, v)}
			/>
		</span>
		<span class="flow wide-only">
			{#if d}
				{@const c = byId.get(d.configurationId)}
				{#if c}<span class="tag">{c.flowName}</span>{/if}
			{:else}
				<span class="faint small">{t('workshop.configurations.defaults.notSet')}</span>
			{/if}
		</span>
		<span class="acts">
			{#if l.type}
				<button
					class="btn-sm btn-ghost"
					disabled={!canWrite || busy === k}
					title={deny ?? t('workshop.configurations.defaults.removeTitle')}
					aria-label="{t('workshop.configurations.defaults.remove')} {l.label}"
					onclick={() => removeType(l)}>{t('workshop.configurations.defaults.remove')}</button
				>
			{/if}
		</span>
		{#if d?.problem}
			<span class="note-line help hue-warning"
				>{t('workshop.configurations.defaults.skipped', { problem: d.problem })}</span
			>
		{/if}
		{#if errors[k]}<span class="note-line error" role="alert">{errors[k]}</span>{/if}
	</div>
{/snippet}

<section class="col">
	<SectionHeader
		title={t('workshop.configurations.defaults.title')}
		sub={t('workshop.configurations.defaults.sub')}
	/>
	{#if !defaults.length}
		<p class="faint small">{t('workshop.configurations.defaults.empty')}</p>
	{/if}
	<div class="pane rows">
		{#each ticketLines as l (key(l))}{@render line(l)}{/each}
		{#if canWrite && addable.length}
			<div class="r add">
				<Select
					size="sm"
					inline
					label={t('workshop.configurations.defaults.addType')}
					placeholder="+ {t('workshop.configurations.defaults.addType')}"
					options={addable}
					value={undefined}
					onchange={(ty) => (added = [...added, ty])}
				/>
			</div>
		{/if}
		{#each otherLines as l (key(l))}{@render line(l)}{/each}
	</div>
</section>

<style>
	.dl {
		grid-template-columns: 160px minmax(0, 1fr) auto 80px;
		align-items: center;
	}
	.lbl {
		font-weight: 600;
	}
	.lbl.typed {
		padding-left: 14px;
		font-weight: 400;
	}
	.pick {
		min-width: 0;
	}
	.acts {
		display: flex;
		justify-content: flex-end;
	}
	.note-line {
		grid-column: 2 / -1;
	}
	.add {
		padding-left: 14px;
	}
	@media (max-width: 760px) {
		.dl {
			grid-template-columns: minmax(0, 1fr) auto;
			row-gap: 6px;
		}
		.lbl,
		.pick,
		.note-line {
			grid-column: 1 / -1;
		}
	}
</style>
