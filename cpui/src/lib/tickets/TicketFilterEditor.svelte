<script lang="ts" module>
	import { uniqueValues } from '$lib/domain/view';
	import type { ChoiceOption } from '$lib/ui/RadioGroup.svelte';

	let seq = 0;

	/** A source's list as checkbox options, plus whatever is picked that it
	 *  no longer lists. */
	const choiceOptions = (have: string[], picked?: string[]): ChoiceOption<string>[] =>
		uniqueValues([...have, ...(picked ?? [])]).map((v) => ({ value: v, label: v }));
</script>

<script lang="ts">
	// The filters of a tickets view, as the view sheet's body: the workshop
	// it reads (the page's picker when unset), the tracker's project, the
	// assignee, the statuses, types and labels from the source's own lists,
	// whether done tickets show, and free text. A change goes out through
	// onchange as a whole new ViewFilters; nothing is kept here. The lists
	// are the source's at the time: a value picked earlier that the source
	// no longer lists stays an option, so it can be taken off.
	import { api } from '$lib/api';
	import { fleet } from '$lib/app/fleet.svelte';
	import { errorMessage } from '$lib/core/errors';
	import { tidy, type TicketFilter, type ViewFilters } from '$lib/domain/view';
	import { t } from '$lib/i18n/index.svelte';
	import CheckboxGroup from '$lib/ui/CheckboxGroup.svelte';
	import Segmented, { type SegOption } from '$lib/ui/Segmented.svelte';
	import Select, { type SelectOption } from '$lib/ui/Select.svelte';
	import TagInput from '$lib/ui/TagInput.svelte';
	import UserMatchField from '$lib/views/UserMatchField.svelte';

	let {
		filters,
		onchange,
		projectId = ''
	}: {
		filters: ViewFilters;
		onchange: (f: ViewFilters) => void;
		/** The page's workshop: whose source the lists come from while the
		 *  filters name none. */
		projectId?: string;
	} = $props();

	type Done = 'open' | 'done' | 'any';
	type Known = { statuses: string[]; types: string[]; labels: string[] };
	const none: Known = { statuses: [], types: [], labels: [] };

	const uid = `tfe-${++seq}`;
	const tf = $derived<TicketFilter>(filters.tickets ?? {});
	const source = $derived(filters.workshop || projectId);
	let known = $state<Known>(none);
	let loadError = $state('');
	// A later workshop's lists win over an earlier one's landing late.
	let reads = 0;

	async function read(id: string) {
		const mine = ++reads;
		loadError = '';
		if (!id) {
			known = none;
			return;
		}
		const [s, ty, l] = await Promise.allSettled([
			api.projects.ticketStatuses(id),
			api.projects.ticketTypes(id),
			api.projects.ticketLabels(id)
		]);
		if (mine !== reads) return;
		known = {
			statuses: s.status === 'fulfilled' ? uniqueValues(s.value.statuses.map((x) => x.name)) : [],
			types: ty.status === 'fulfilled' ? uniqueValues(ty.value.map((x) => x.name)) : [],
			labels: l.status === 'fulfilled' ? uniqueValues(l.value) : []
		};
		const failed = [s, ty, l].find((r) => r.status === 'rejected');
		loadError = failed?.status === 'rejected' ? errorMessage(failed.reason) : '';
	}

	$effect(() => {
		void read(source);
	});

	const workshops = $derived<SelectOption[]>([
		{ value: '', label: t('filters.workshop.page') },
		...fleet.projects.map((p) => ({ value: p.id, label: p.name }))
	]);
	const doneOptions: SegOption<Done>[] = [
		{ value: 'open', label: t('filters.ticket.open') },
		{ value: 'done', label: t('filters.ticket.done') },
		{ value: 'any', label: t('filters.ticket.any') }
	];
	const statusOptions = $derived(choiceOptions(known.statuses, tf.statuses));
	const typeOptions = $derived(choiceOptions(known.types, tf.types));
	const labelSuggestions = $derived<SelectOption[]>(
		known.labels.filter((l) => !tf.labels?.includes(l)).map((l) => ({ value: l, label: l }))
	);

	function set(patch: Partial<ViewFilters>) {
		onchange(tidy({ ...filters, ...patch }) ?? {});
	}
	function setTickets(patch: Partial<TicketFilter>) {
		set({ tickets: tidy({ ...tf, ...patch }) });
	}
	const addLabel = (l: string) => setTickets({ labels: uniqueValues([...(tf.labels ?? []), l]) });
	// With the tracker's labels known, a label is one of them; without, any.
	const knownLabel = (v: string) =>
		known.labels.length && !known.labels.includes(v) ? t('filters.labels.unknown') : null;
</script>

<div class="fe">
	<div class="field">
		<label for="{uid}-ws">{t('filters.workshop')}</label>
		<Select
			id="{uid}-ws"
			options={workshops}
			value={filters.workshop ?? ''}
			onchange={(v) => set({ workshop: v })}
		/>
	</div>

	<div class="field">
		<label for="{uid}-text">{t('filters.text')}</label>
		<input
			id="{uid}-text"
			type="search"
			enterkeyhint="done"
			autocomplete="off"
			value={filters.text ?? ''}
			onchange={(e) => set({ text: e.currentTarget.value.trim() })}
		/>
	</div>

	<div class="field">
		<span class="field-label">{t('filters.ticket.state')}</span>
		<Segmented
			glass={false}
			label={t('filters.ticket.state')}
			options={doneOptions}
			value={filters.done || 'any'}
			onchange={(v) => set({ done: v === 'any' ? '' : v })}
		/>
	</div>

	<UserMatchField
		label={t('filters.ticket.assignee')}
		value={tf.assignee}
		allowNone
		onchange={(v) => setTickets({ assignee: v })}
	/>

	<div class="field">
		<label for="{uid}-project">{t('filters.ticket.project')}</label>
		<input
			id="{uid}-project"
			class="mono"
			autocapitalize="off"
			autocomplete="off"
			spellcheck="false"
			value={tf.project ?? ''}
			onchange={(e) => setTickets({ project: e.currentTarget.value.trim() })}
		/>
		<span class="help wide-only">{t('filters.ticket.projectHelp')}</span>
	</div>

	{#if loadError}
		<div class="error">{t('filters.ticket.listsError', { error: loadError })}</div>
	{/if}

	<fieldset class="field">
		<legend>{t('filters.ticket.statuses')}</legend>
		{#if statusOptions.length}
			<CheckboxGroup
				row
				options={statusOptions}
				value={tf.statuses ?? []}
				onchange={(v) => setTickets({ statuses: v })}
			/>
		{:else}
			<span class="help">{t('filters.ticket.noStatuses')}</span>
		{/if}
	</fieldset>

	<fieldset class="field">
		<legend>{t('filters.ticket.types')}</legend>
		{#if typeOptions.length}
			<CheckboxGroup
				row
				options={typeOptions}
				value={tf.types ?? []}
				onchange={(v) => setTickets({ types: v })}
			/>
		{:else}
			<span class="help">{t('filters.ticket.noTypes')}</span>
		{/if}
	</fieldset>

	<div class="field">
		<span class="field-label">{t('filters.labels')}</span>
		<TagInput
			mono={false}
			words
			placeholder={t('filters.labels.type')}
			validate={knownLabel}
			bind:values={() => tf.labels ?? [], (v) => setTickets({ labels: v })}
		/>
		{#if labelSuggestions.length}
			<Select
				label={t('filters.labels.add')}
				placeholder={t('filters.labels.add')}
				options={labelSuggestions}
				searchable
				bind:value={() => undefined, (v) => v && addLabel(v)}
			/>
		{/if}
		<span class="help wide-only">{t('filters.labels.help')}</span>
	</div>
</div>

<style>
	.fe {
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
</style>
