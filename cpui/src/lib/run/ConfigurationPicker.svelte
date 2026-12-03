<script lang="ts">
	// Which configuration a run starts on (plan "Starting a run"): the
	// workshop's configurations whose flow starts on the kinds asked for, each
	// with its flow and description, the item's default first and marked, one
	// with a problem dotted and its problem said under the field; "No
	// configuration" last, for a flow picked by hand. Given the item it opens
	// on (opensOn), it picks that item's default once the list is in: its
	// type's own, else the kind's any-type one — each skipped while its flow
	// starts on another kind, but kept, with its problem said, when its flow
	// is gone or no longer parses (as a start refuses it by name rather than
	// falling through) — else "No configuration": a workshop that set no
	// default has not said which configuration to use.
	import { untrack } from 'svelte';
	import { errorMessage } from '$lib/core/errors';
	import { api } from '$lib/api';
	import {
		defaultFor,
		type Configuration,
		type ConfigurationDefault,
		type DefaultKind
	} from '$lib/domain';
	import type { OperatesOn } from '$lib/domain/flowdoc';
	import { t } from '$lib/i18n/index.svelte';
	import Select, { type SelectOption } from '$lib/ui/Select.svelte';

	let {
		projectId,
		id,
		kinds,
		opensOn,
		value = $bindable(''),
		chosen = $bindable(undefined),
		loaded = $bindable(false),
		none = true,
		placeholder
	}: {
		projectId: string;
		id?: string;
		/** Only the configurations whose flow starts on one of these. */
		kinds: OperatesOn[];
		/** The item a start is made on: the picker opens on its default. */
		opensOn?: { kind: DefaultKind; type?: string };
		/** The configuration's id; '' = none (a flow by hand). */
		value?: string;
		/** Out: the configuration picked. */
		chosen?: Configuration;
		/** Out: the list is in (or could not be had). */
		loaded?: boolean;
		/** Offer "No configuration" last. */
		none?: boolean;
		/** Shown while the value names no entry. */
		placeholder?: string;
	} = $props();

	let list = $state<Configuration[]>([]);
	let fallback = $state<ConfigurationDefault | undefined>(undefined);
	let error = $state('');

	$effect(() => {
		const pid = projectId;
		const opening = opensOn;
		let live = true;
		untrack(() => {
			loaded = false;
			error = '';
		});
		Promise.all([
			api.configurations.list(pid),
			opening ? api.configurations.defaults(pid) : Promise.resolve([])
		]).then(
			([cs, ds]) => {
				if (!live) return;
				list = cs;
				fallback = opening
					? defaultFor(ds, opening.kind, opening.type ?? '', (id) =>
							cs.some((c) => c.id === id && (c.operatesOn === opening.kind || c.operatesOn === ''))
						)
					: undefined;
				if (opening) value = openingPick();
				loaded = true;
			},
			(e: unknown) => {
				if (!live) return;
				list = [];
				error = errorMessage(e);
				if (opening) value = '';
				loaded = true;
			}
		);
		return () => {
			live = false;
		};
	});

	/** The item's default when it fits, else none: no default is no pick. */
	function openingPick(): string {
		return fits.find((c) => c.id === fallback?.configurationId)?.id ?? '';
	}

	// A configuration whose flow is gone or broken starts on no kind: it is
	// listed only as the item's default, which a start would refuse by name.
	const fits = $derived(
		list
			.filter((c) =>
				c.operatesOn === '' ? c.id === fallback?.configurationId : kinds.includes(c.operatesOn)
			)
			.sort(
				(a, b) =>
					Number(b.id === fallback?.configurationId) - Number(a.id === fallback?.configurationId) ||
					kinds.indexOf(a.operatesOn as OperatesOn) - kinds.indexOf(b.operatesOn as OperatesOn) ||
					a.name.localeCompare(b.name)
			)
	);

	$effect(() => {
		const c = fits.find((x) => x.id === value);
		untrack(() => (chosen = c));
	});

	/** A configuration saved from here joins the list. */
	export function add(c: Configuration) {
		list = [...list.filter((x) => x.id !== c.id), c];
	}

	const detail = (c: Configuration) =>
		[
			c.flowName,
			c.description,
			kinds.length > 1 && c.operatesOn && c.operatesOn !== kinds[0]
				? t(`run.config.on.${c.operatesOn as OperatesOn}`)
				: '',
			c.id === fallback?.configurationId
				? fallback.type
					? t('run.config.defaultFor', { type: fallback.type })
					: t('run.config.default')
				: ''
		]
			.filter(Boolean)
			.join(' · ');

	// Nothing to show while loading: the placeholder says so.
	const options = $derived<SelectOption[]>(
		!loaded
			? []
			: [
					...fits.map((c) => ({
						value: c.id,
						label: c.name,
						detail: detail(c),
						...(c.problem ? { dot: 'danger' as const } : {})
					})),
					...(none ? [{ value: '', label: t('run.config.none') }] : [])
				]
	);
</script>

<div class="field">
	<label for={id}>{t('run.config.label')}</label>
	<Select
		{id}
		{options}
		bind:value
		disabled={!loaded}
		placeholder={loaded ? placeholder : t('run.config.loading')}
	/>
	{#if chosen?.problem}
		<span class="help hue-danger" role="alert"
			>{t('run.config.problem', { problem: chosen.problem })}</span
		>
	{:else if error}
		<span class="help hue-warning">{t('run.config.loadError', { error })}</span>
	{:else if loaded && !fits.length}
		<span class="help">{t('run.config.noneFit', { kind: t(`run.config.kind.${kinds[0]}`) })}</span>
	{/if}
</div>
