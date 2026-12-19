<script lang="ts">
	// The list's place on a page opened on a view: a skeleton while the
	// views are read, an error with a retry when they cannot be (never All
	// in its place), else the list.
	import type { Snippet } from 'svelte';
	import { t } from '$lib/i18n/index.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';

	let {
		pending,
		failed,
		error,
		onretry,
		children
	}: {
		/** The view linked waits for the views to be read. */
		pending: boolean;
		/** The views could not be read, and the view linked is not known. */
		failed: boolean;
		/** Why the views could not be read. */
		error: string;
		onretry: () => void;
		children: Snippet;
	} = $props();
</script>

{#if pending}
	<Skeleton pane lines={6} />
{:else if failed}
	<ErrorCard cause={t('filters.viewLoadError')} detail={error} {onretry} />
{:else}
	{@render children()}
{/if}
