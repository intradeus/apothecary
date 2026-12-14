<script lang="ts">
	// A workshop's flow, read through the workshop. Flows live in their
	// owner's library: the workshop's owner is sent to the library editor; a
	// member sees the flow a configuration names, read-only, with its stages.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { fleet } from '$lib/app/fleet.svelte';
	import { to } from '$lib/core/urls';
	import FlowEditorPage from '$lib/flow/FlowEditorPage.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';

	const workshop = $derived(page.params.workshop ?? '');
	const name = $derived(page.params.name ?? '');
	const project = $derived(fleet.projectById.get(workshop));
	// Until the workshops are listed, who owns this one is unknown.
	const known = $derived(!!project || fleet.updatedAt !== null);
	const owner = $derived(project?.access.role === 'owner');

	$effect(() => {
		if (owner) void goto(to.flow(name), { replaceState: true });
	});
</script>

{#if !known || owner}
	<div class="wait glass bleed"><Skeleton pane lines={6} /></div>
{:else}
	<FlowEditorPage {name} {workshop} />
{/if}

<style>
	.wait {
		margin: var(--shell-gap);
		border-radius: var(--r-pane);
	}
</style>
