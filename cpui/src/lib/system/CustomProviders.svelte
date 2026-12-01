<script lang="ts">
	// Custom model providers (System → Model providers, admin): the
	// OpenAI-compatible endpoints the instance adds beside the built-in
	// providers — a self-hosted Ollama, vLLM, llama.cpp. Everyone then adds a
	// credential for one like for any other provider; opencode and omp run on
	// it. Each card tests the endpoint from the engine (its model list, with
	// no key), opens its edit form, or removes it — refused while a
	// credential uses it.
	import { errorMessage } from '$lib/core/errors';
	import { onMount } from 'svelte';
	import { api } from '$lib/api';
	import type { CustomProvider, CustomProviderTest } from '$lib/domain';
	import { confirmDialog } from '$lib/ui/confirm.svelte';
	import { toast } from '$lib/ui/toast.svelte';
	import ConfigCard from '$lib/ui/ConfigCard.svelte';
	import CheckChip from '$lib/ui/CheckChip.svelte';
	import SectionHeader from '$lib/ui/SectionHeader.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import AddCard from './AddCard.svelte';
	import CustomProviderForm from './CustomProviderForm.svelte';
	import { t } from '$lib/i18n/index.svelte';

	let {
		onchanged
	}: {
		/** A provider was added, changed or removed: the providers list moved. */
		onchanged: () => void;
	} = $props();

	let list = $state<CustomProvider[]>([]);
	let loaded = $state(false);
	let loadError = $state('');
	let adding = $state(false);
	let editing = $state('');
	let testing = $state('');
	let results = $state<Record<string, CustomProviderTest>>({});
	let errors = $state<Record<string, string>>({});

	const refresh = async () => {
		try {
			list = await api.customProviders.list();
			loaded = true;
			loadError = '';
		} catch (e) {
			loadError = errorMessage(e);
		}
	};
	onMount(refresh);

	const saved = () => {
		adding = false;
		editing = '';
		void refresh();
		onchanged();
	};

	async function test(c: CustomProvider) {
		testing = c.id;
		try {
			results[c.id] = await api.customProviders.test(c.id);
		} catch (e) {
			results[c.id] = { ok: false, error: errorMessage(e), models: [] };
		} finally {
			testing = '';
		}
	}

	async function remove(c: CustomProvider) {
		const ok = await confirmDialog({
			title: t('providers.custom.deleteTitle', { name: c.name }),
			body: t('providers.custom.deleteBody'),
			action: t('providers.delete')
		});
		if (!ok) return;
		errors[c.id] = '';
		try {
			await api.customProviders.remove(c.id);
			toast(t('providers.deleted', { name: c.name }));
			void refresh();
			onchanged();
		} catch (e) {
			errors[c.id] = errorMessage(e);
		}
	}

	const chip = (r: CustomProviderTest) =>
		!r.ok
			? { tone: 'bad' as const, label: r.error ?? '' }
			: r.warning
				? { tone: 'warn' as const, label: t('providers.okUnverified') }
				: { tone: 'ok' as const, label: t('providers.custom.models', { count: r.models.length }) };
	const summary = (c: CustomProvider) => [
		{ k: t('providers.custom.id'), v: c.id },
		{ k: t('providers.custom.baseUrl'), v: c.baseUrl },
		{
			k: t('providers.key'),
			v: c.keyRequired ? t('providers.custom.keyNeeded') : t('providers.custom.keyNone')
		}
	];
</script>

<section class="col">
	<SectionHeader
		title={t('providers.custom.section')}
		count={loaded ? list.length : undefined}
		sub={t('providers.custom.sectionSub')}
	>
		{#snippet actions()}
			<button class="btn-sm" class:btn-sel={adding} onclick={() => (adding = !adding)}
				>{t('providers.custom.add')}</button
			>
		{/snippet}
	</SectionHeader>

	{#if adding}
		<AddCard title={t('providers.custom.addTitle')}>
			<CustomProviderForm onsaved={saved} oncancel={() => (adding = false)} />
		</AddCard>
	{/if}

	{#if loadError}
		<ErrorCard cause={t('providers.custom.loadError')} detail={loadError} onretry={refresh} />
	{:else if list.length}
		<div class="card-grid">
			{#each list as c (c.id)}
				{@const r = results[c.id]}
				<ConfigCard
					title={c.name}
					kind={t('providers.custom.kind')}
					summary={summary(c)}
					error={errors[c.id] ?? ''}
					open={editing === c.id}
					sub={r?.ok && r.models.length ? r.models.join(', ') : (r?.warning ?? '')}
				>
					{#snippet status()}
						{#if testing === c.id}
							<CheckChip tone="live" label={t('providers.testing')} />
						{:else if r}
							{@const ch = chip(r)}
							<CheckChip tone={ch.tone} label={ch.label} title={r.error ?? r.warning ?? ''} />
						{:else}
							<CheckChip tone="none" label={t('providers.notTested')} />
						{/if}
					{/snippet}
					{#snippet actions()}
						<button
							class="btn-sm"
							onclick={() => test(c)}
							disabled={testing === c.id}
							aria-busy={testing === c.id}>{t('providers.test')}</button
						>
						<button
							class="btn-sm"
							class:btn-sel={editing === c.id}
							aria-pressed={editing === c.id}
							onclick={() => (editing = editing === c.id ? '' : c.id)}
							>{t('providers.custom.edit')}</button
						>
						<span class="spacer"></span>
						<button class="btn-danger btn-sm" onclick={() => remove(c)}
							>{t('providers.delete')}</button
						>
					{/snippet}
					{#if editing === c.id}
						<CustomProviderForm editing={c} onsaved={saved} oncancel={() => (editing = '')} />
					{/if}
				</ConfigCard>
			{/each}
		</div>
	{:else if loaded && !adding}
		<EmptyState inline title={t('providers.custom.none')} text={t('providers.custom.noneText')} />
	{/if}
</section>

<style>
	.card-grid {
		--min: 340px;
	}
</style>
