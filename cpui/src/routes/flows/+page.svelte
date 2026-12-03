<script lang="ts">
	// Flows: one's flow library beside Skills. FlowLibrary lists it; its main
	// action rides this header.
	import { to } from '$lib/core/urls';
	import FlowLibrary from '$lib/flow/FlowLibrary.svelte';
	import { t } from '$lib/i18n/index.svelte';
	import PageHeader from '$lib/ui/PageHeader.svelte';
	import { provideHeaderSlot } from '$lib/ui/headerSlot.svelte';

	const slot = provideHeaderSlot();
</script>

<PageHeader
	crumbs={[{ label: t('nav.desk'), href: to.desk() }, { label: t('nav.flows') }]}
	title={t('page.flows.title')}
	accent={t('page.flows.accent')}
>
	{#snippet meta()}<span>{t('page.flows.sub')}</span>{/snippet}
	{#snippet actions()}{@render slot.action?.()}{/snippet}
</PageHeader>

<div class="page glass">
	<div class="inner readable"><FlowLibrary /></div>
</div>

<style>
	.inner {
		min-height: 100%;
		display: flex;
		flex-direction: column;
		gap: var(--shell-gap);
	}
</style>
