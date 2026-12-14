<!-- The artifacts library: every file the person's runs produced, across
     workshops. -->
<script lang="ts">
	import { to } from '$lib/core/urls';
	import { t } from '$lib/i18n/index.svelte';
	import PageHeader from '$lib/ui/PageHeader.svelte';
	import ArtifactsLibrary from '$lib/review/ArtifactsLibrary.svelte';
</script>

<svelte:head><title>{t('page.artifacts.title')}</title></svelte:head>

<PageHeader
	crumbs={[{ label: t('nav.desk'), href: to.desk() }, { label: t('page.artifacts.title') }]}
	title={t('page.artifacts.title')}
	accent={t('page.artifacts.accent')}
>
	{#snippet meta()}<span class="wide-only">{t('page.artifacts.sub')}</span>{/snippet}
</PageHeader>

<div class="page glass">
	<ArtifactsLibrary />
</div>
