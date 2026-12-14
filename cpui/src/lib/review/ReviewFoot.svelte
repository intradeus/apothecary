<script lang="ts">
	// A review's answer on a phone (frontend-standards, "Mobile": the thumb):
	// its buttons at the foot of the page, under the file and the review, in
	// reach the whole time the file is read. On a wider screen the same
	// buttons sit in the review's side pane; the caller renders one or the
	// other, never both.
	import type { Snippet } from 'svelte';

	let { label, children }: { label: string; children: Snippet } = $props();
</script>

<div class="rf glass" role="group" aria-label={label}>{@render children()}</div>

<style>
	.rf {
		flex: none;
		display: flex;
		flex-direction: column;
		gap: 6px;
		margin: 8px var(--shell-gap) var(--shell-gap);
		/* Its trailing end keeps clear of the corner's buttons (FabCorner). */
		padding: 8px calc(10px + var(--fab-clear-x)) 8px 10px;
		border-radius: var(--r-pane);
	}
	/* The answers share each row, edge to edge. */
	.rf :global(.acts) {
		gap: 8px;
	}
	.rf :global(.acts > button) {
		flex: 1 1 auto;
	}
	.rf :global(:is(.help, .note, .error)) {
		margin: 0;
	}
	/* A phone: edge to edge under the review's one scroll, a hairline above,
	   as the page's windows meet (frontend-standards, "Mobile"). */
	@media (max-width: 760px) {
		.rf {
			margin: 0;
			border-radius: 0;
			border-width: 1px 0 0;
		}
	}
</style>
