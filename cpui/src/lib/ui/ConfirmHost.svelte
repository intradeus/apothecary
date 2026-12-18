<script lang="ts">
	import { t } from '$lib/i18n/index.svelte';
	// Mounted once in the shell; renders whatever confirmDialog() asked. It
	// keeps the last dialog's content after it settles, so the close can play
	// out instead of the dialog vanishing mid-frame. It stacks over any open
	// sheet (a sheet's own Delete asks through it).
	import Checkbox from './Checkbox.svelte';
	import Modal from './Modal.svelte';
	import { confirmState, type ConfirmOptions } from './confirm.svelte';

	let shown = $state<ConfirmOptions | null>(null);
	let open = $state(false);
	// Where the question's checkbox is now: it starts where the asker put it.
	let checked = $state(false);
	$effect(() => {
		const c = confirmState.current;
		if (c) {
			shown = c;
			checked = c.check?.checked ?? false;
			open = true;
		} else open = false;
	});
	const body = $derived(checked && shown?.check?.body ? shown.check.body : shown?.body);
	// Focus rests on the action, the checkbox (a field) notwithstanding: Enter confirms.
	let action = $state<HTMLButtonElement>();
</script>

{#if shown}
	<Modal
		bind:open
		title={shown.title}
		icon={shown.tone === 'warn' ? '!' : '■'}
		tone={shown.tone ?? 'danger'}
		initial={() => action}
		confirm
		onclose={() => confirmState.settle(false, checked)}
	>
		<!-- trusted copy, see confirm.svelte.ts -->
		<!-- eslint-disable-next-line no-restricted-syntax -- bodies are trusted markup: see html.ts -->
		<p class="body">{@html body}</p>
		{#if shown.check}
			<div class="check">
				<Checkbox bind:checked label={shown.check.label} />
			</div>
		{/if}
		{#snippet footer()}
			<button class="btn-ghost" onclick={() => confirmState.settle(false, checked)}
				>{shown?.cancel ?? t('common.cancel')}</button
			>
			<button
				class="btn-danger-solid"
				bind:this={action}
				onclick={() => confirmState.settle(true, checked)}>{shown?.action}</button
			>
		{/snippet}
	</Modal>
{/if}

<style>
	.body {
		margin: 0;
	}
	.check {
		margin-top: 12px;
	}
</style>
