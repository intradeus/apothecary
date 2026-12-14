<script lang="ts">
	// Flow picker (DESIGN 4.14): the flows the workshop reads (its owner's,
	// then the built-ins the owner has not adopted; both run as-is) — only
	// those whose runs are started on what the caller starts them on, when it
	// says. With a fallbackLabel, '' comes first and means what the label
	// says; without one, every entry is a flow. If the list cannot be loaded
	// it degrades to free text.
	import { api } from '$lib/api';
	import type { Flow } from '$lib/domain';
	import type { OperatesOn } from '$lib/domain/flowdoc';
	import { t } from '$lib/i18n/index.svelte';
	import Select, { type SelectOption } from '$lib/ui/Select.svelte';

	let {
		projectId,
		value = $bindable(''),
		fallbackLabel,
		id,
		operatesOn,
		exclude
	}: {
		projectId: string;
		value?: string;
		/** What '' means here, e.g. "Same as this run (builder)"; left out,
		 *  there is no '' entry and a flow is always picked. */
		fallbackLabel?: string;
		id?: string;
		/** Only the flows whose runs are started on this (operates_on). */
		operatesOn?: OperatesOn;
		/** Not the flows whose runs are started on this: beside a ticket, a
		 *  flow that starts on nothing could never be started. */
		exclude?: OperatesOn;
	} = $props();

	let flows = $state<Flow[] | null>(null);
	let failed = $state(false);

	$effect(() => {
		const pid = projectId;
		if (!pid) return;
		flows = null;
		failed = false;
		api.flows
			.inWorkshop(pid)
			.then((fs) => {
				if (pid === projectId) flows = fs;
			})
			.catch(() => {
				if (pid === projectId) failed = true;
			});
	});

	const fits = $derived(
		(flows ?? []).filter(
			(f) => (!operatesOn || f.operatesOn === operatesOn) && (!exclude || f.operatesOn !== exclude)
		)
	);
	const owned = $derived(
		fits.filter((f) => !f.builtin).sort((a, b) => a.name.localeCompare(b.name))
	);
	const templates = $derived(
		fits.filter((f) => f.builtin).sort((a, b) => a.name.localeCompare(b.name))
	);
	// A choice the list does not hold moves to one it does: the fallback,
	// else the first flow.
	$effect(() => {
		if (!flows) return;
		const ok = value === '' ? fallbackLabel !== undefined : fits.some((f) => f.name === value);
		if (!ok) value = fallbackLabel !== undefined ? '' : ((owned[0] ?? templates[0])?.name ?? '');
	});
	const options = $derived<SelectOption[]>(
		!flows
			? []
			: [
					...(fallbackLabel !== undefined ? [{ value: '', label: fallbackLabel }] : []),
					...owned.map((f) => ({
						value: f.name,
						label: `${f.name}${f.shadowsBuiltin ? t('flowselect.customised') : ''}`,
						group: t('flowselect.workshopFlows')
					})),
					...templates.map((f) => ({
						value: f.name,
						label: f.name,
						group: t('flowselect.templates')
					}))
				]
	);
</script>

{#if failed}
	<div class="fs">
		<input
			autocapitalize="off"
			autocomplete="off"
			spellcheck="false"
			{id}
			bind:value
			placeholder={fallbackLabel}
			class="mono"
		/>
		<span class="help">{t('flowselect.failed')}</span>
	</div>
{:else}
	<Select
		{id}
		{options}
		bind:value
		mono
		disabled={!flows}
		placeholder={flows ? undefined : t('flowselect.loading')}
	/>
{/if}

<style>
	.fs {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
</style>
