<script lang="ts">
	// Who a person filter matches: anyone, me (whoever is signed in when
	// the list loads, resolved by the engine), someone by their username on
	// the tracker or the repository host, or (an assignee filter on
	// tickets) nobody. Picking "Someone" keeps an empty name until one is
	// typed; an empty name filters on no one in particular.
	import type { UserMatch } from '$lib/domain/view';
	import { t } from '$lib/i18n/index.svelte';
	import Segmented, { type SegOption } from '$lib/ui/Segmented.svelte';

	let {
		label,
		value = $bindable(),
		allowNone = false,
		onchange
	}: {
		/** The field's name ("Assignee"). */
		label: string;
		/** undefined = anyone. */
		value?: UserMatch;
		/** Offer "Unassigned" (tickets' assignee). */
		allowNone?: boolean;
		onchange?: (v: UserMatch | undefined) => void;
	} = $props();

	type Mode = 'any' | 'me' | 'named' | 'none';

	const mode = $derived<Mode>(
		value?.me ? 'me' : value?.none ? 'none' : value?.name !== undefined ? 'named' : 'any'
	);

	const options = $derived<SegOption<Mode>[]>([
		{ value: 'any', label: t('views.user.any') },
		{ value: 'me', label: t('views.user.me') },
		{ value: 'named', label: t('views.user.named') },
		...(allowNone ? [{ value: 'none' as const, label: t('views.user.none') }] : [])
	]);

	function set(v: UserMatch | undefined) {
		value = v;
		onchange?.(v);
	}

	function pick(m: Mode) {
		set(
			m === 'me'
				? { me: true }
				: m === 'none'
					? { none: true }
					: m === 'named'
						? { name: value?.name ?? '' }
						: undefined
		);
	}
</script>

<fieldset class="field">
	<legend>{label}</legend>
	<div class="row">
		<Segmented {options} value={mode} onchange={pick} glass={false} {label} />
		{#if mode === 'named'}
			<input
				type="text"
				aria-label={t('views.user.name')}
				placeholder={t('views.user.name')}
				autocomplete="off"
				autocapitalize="off"
				spellcheck="false"
				enterkeyhint="done"
				value={value?.name}
				oninput={(e) => set({ name: e.currentTarget.value })}
			/>
		{/if}
	</div>
</fieldset>

<style>
	.row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 8px;
	}
	input {
		flex: 1;
		min-width: 140px;
	}
</style>
