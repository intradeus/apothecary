<script lang="ts">
	// Copy a flow within one's library.
	//
	// The copy is a NEW document with its own history from this moment:
	// editing it never reaches back. A built-in may be copied under its own
	// name — the copy then shadows it in every workshop of yours — or under
	// another; one's own flow needs a name it does not have yet.
	import { errorMessage } from '$lib/core/errors';
	import { api } from '$lib/api';
	import type { Flow } from '$lib/domain';
	import Modal from '$lib/ui/Modal.svelte';
	import { I } from '$lib/design/icons';
	import SlugField, { slugOk } from '$lib/flow/SlugField.svelte';
	import { untrack } from 'svelte';
	import { t } from '$lib/i18n/index.svelte';

	let {
		flow,
		taken = [],
		onclose,
		oncopied
	}: {
		flow: Flow;
		/** The names of one's own flows: a copy cannot take one. */
		taken?: string[];
		onclose: () => void;
		oncopied: (name: string) => void;
	} = $props();

	// Read once: the dialog mounts fresh per copy.
	let name = $state(untrack(() => (flow.builtin ? flow.name : `${flow.name}-copy`)));
	let busy = $state(false);
	let error = $state('');
	let open = $state(true);

	const trimmed = $derived(name.trim());
	const clash = $derived(taken.includes(trimmed) || (!flow.builtin && trimmed === flow.name));
	const badName = $derived(!!trimmed && !slugOk(trimmed));
	const shadows = $derived(flow.builtin && trimmed === flow.name);

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			// Under its own name a built-in is adopted: the engine takes no name.
			const copied = await api.flows.copy(flow.name, shadows ? undefined : trimmed);
			oncopied(copied.name);
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<Modal
	bind:open
	title={flow.builtin
		? t('copyflow.use', { name: flow.name })
		: t('copyflow.copy', { name: flow.name })}
	icon={I.copy}
	{onclose}
>
	<form id="copy-flow" class="cf" onsubmit={submit}>
		<p>{t('copyflow.intro')}</p>
		<SlugField
			id="cf-name"
			bind:value={name}
			conflict={clash ? t('copyflow.clash', { name: trimmed }) : ''}
			help={shadows ? t('copyflow.shadows') : t('copyflow.help')}
		/>
		{#if error}<div class="error">{error}</div>{/if}
	</form>
	{#snippet footer()}
		<button type="button" class="btn-ghost" onclick={onclose}>{t('common.cancel')}</button>
		<button
			class="btn-primary"
			type="submit"
			form="copy-flow"
			disabled={busy || !trimmed || clash || badName}
			aria-busy={busy}
		>
			{busy ? t('copyflow.copying') : t('copyflow.submit')}
		</button>
	{/snippet}
</Modal>

<style>
	.cf {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.cf p {
		margin: 0;
	}
</style>
