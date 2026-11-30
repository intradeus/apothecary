<!-- One artifact through a workshop's Artifacts tab, read in the file viewer. -->
<script lang="ts">
	import { page } from '$app/state';
	import { t } from '$lib/i18n/index.svelte';
	import ArtifactPage from '$lib/review/ArtifactPage.svelte';

	// The layout keys the page on the workshop. Not keyed on the id: previous
	// / next keep the pages loaded and what was read; the page follows the id.
	const projectId = page.params.workshop ?? '';
	const id = $derived(page.params.snapshotId ?? '');
</script>

<svelte:head><title>{t('page.artifacts.title')}</title></svelte:head>

<ArtifactPage {id} project={projectId} />
