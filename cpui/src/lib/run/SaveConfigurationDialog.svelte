<script lang="ts">
	// "Save as a configuration…" from a start (plan phase 2): what the start
	// form holds — its flow, its values, its skillsets — kept under a name in
	// the workshop. A configuration lists only the workshop owner's
	// skillsets, so a start that added the starter's own (a starter who is
	// not the owner) is refused here, before the engine would.
	import { untrack } from 'svelte';
	import { errorMessage } from '$lib/core/errors';
	import { api } from '$lib/api';
	import type { Configuration } from '$lib/domain';
	import { I } from '$lib/design/icons';
	import { t } from '$lib/i18n/index.svelte';
	import Modal from '$lib/ui/Modal.svelte';

	let {
		open = $bindable(false),
		projectId,
		flowName,
		params,
		skillsets,
		foreign = 0,
		onsaved
	}: {
		open: boolean;
		projectId: string;
		flowName: string;
		/** The values it keeps: the layer's with this start's over them. */
		params: Record<string, string>;
		/** Skillset ids, in order. */
		skillsets: string[];
		/** How many of them are the starter's own and not the owner's. */
		foreign?: number;
		onsaved: (c: Configuration) => void;
	} = $props();

	let name = $state('');
	let description = $state('');
	let busy = $state(false);
	let error = $state('');

	$effect(() => {
		if (!open) return;
		untrack(() => {
			name = '';
			description = '';
			error = '';
		});
	});

	async function save() {
		if (!name.trim() || foreign || busy) return;
		busy = true;
		error = '';
		try {
			const c = await api.configurations.create(projectId, {
				name: name.trim(),
				description: description.trim(),
				flowName,
				params,
				skillsets
			});
			open = false;
			onsaved(c);
		} catch (e) {
			error = errorMessage(e);
		} finally {
			busy = false;
		}
	}
</script>

<Modal bind:open title={t('run.saveConfig.title')} icon={I.add} width={460}>
	<div class="f">
		<p class="lead">{t('run.saveConfig.lead', { flow: flowName })}</p>
		<div class="field">
			<label for="sc-name">{t('run.saveConfig.name')}</label>
			<input id="sc-name" bind:value={name} maxlength="120" required />
		</div>
		<div class="field">
			<label for="sc-desc">{t('run.saveConfig.description')}</label>
			<input id="sc-desc" bind:value={description} maxlength="200" />
			<span class="help wide-only">{t('run.saveConfig.descriptionHelp')}</span>
		</div>
		{#if foreign}
			<div class="error" role="alert">{t('run.saveConfig.foreign', { count: foreign })}</div>
		{/if}
		{#if error}<div class="error" role="alert">{error}</div>{/if}
	</div>
	{#snippet footer()}
		<button class="btn-ghost" onclick={() => (open = false)}>{t('common.cancel')}</button>
		<button
			class="btn-primary"
			disabled={!name.trim() || !!foreign || busy}
			aria-busy={busy}
			onclick={save}>{t('run.saveConfig.save')}</button
		>
	{/snippet}
</Modal>

<style>
	.f {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.lead {
		margin: 0;
		color: var(--text-muted);
	}
</style>
