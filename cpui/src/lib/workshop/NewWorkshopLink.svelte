<script lang="ts">
	// "New workshop", for an account that may create one: a guest only works
	// in workshops shared with it (the engine answers 403), so it gets none.
	import { session } from '$lib/app/session.svelte';
	import { to } from '$lib/core/urls';
	import { I } from '$lib/design/icons';

	let { label, class: cls = 'btn btn-primary' }: { label: string; class?: string } = $props();
</script>

<!-- The label is .page-action-label: a .page-action (a page's main action) shows a phone its
     glyph alone. -->
{#if !session.guest}<a class={cls} href={to.newWorkshop()}
		>{I.add} <span class="page-action-label">{label}</span></a
	>{/if}
