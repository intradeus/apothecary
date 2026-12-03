<script lang="ts">
	// The flow editor (DESIGN 7.8) on one's library. Everything lives in
	// FlowEditorPage; this names the flow from the URL (the layout keys it).
	import { page } from '$app/state';
	import FlowEditorPage from '$lib/flow/FlowEditorPage.svelte';
</script>

<FlowEditorPage name={page.params.name ?? ''} />
