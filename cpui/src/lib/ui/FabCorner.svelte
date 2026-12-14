<script lang="ts">
	// The corner: the bottom right of the viewport, over every page and every
	// window (a fullscreen one included), where the shell's buttons float — a
	// squircle each (.fab): the assistant on every page, in the corner itself;
	// left of it, what a page adds (a run's Layout). A row, so what the
	// assistant opens sits above its button, right edges aligned: a run's
	// window in the corner steps aside by the row (--fab-clear), a bar at a
	// page's foot by one button (--fab-clear-x). The row's width (one button,
	// two, or the assistant's pill) is published as --fab-corner-w on the
	// document, for what must sit beside it (the toasts). It lives at the
	// app's root: a page's container query would pin a fixed child to the
	// page, and its stacking context would hold it under the sidebar. On a
	// phone it rides above the tab bar.
	import type { Snippet } from 'svelte';

	let { children }: { children: Snippet } = $props();

	let width = $state(0);
	$effect(() => {
		const root = document.documentElement.style;
		root.setProperty('--fab-corner-w', `${width}px`);
		return () => root.removeProperty('--fab-corner-w');
	});
</script>

<div class="corner" bind:offsetWidth={width}>
	{@render children()}
</div>

<style>
	.corner {
		position: fixed;
		right: var(--fab-inset);
		bottom: var(--fab-inset);
		z-index: var(--z-fab);
		display: flex;
		flex-direction: row;
		align-items: flex-end;
		gap: var(--fab-gap);
		/* The corner's own gaps let clicks through to the page. */
		pointer-events: none;
	}
	.corner > :global(*) {
		pointer-events: auto;
	}
	@media (max-width: 760px) {
		/* Above the tab bar, clear of the home indicator. */
		.corner {
			right: calc(var(--fab-inset) + var(--safe-right));
			bottom: calc(var(--tabbar-h) + var(--fab-inset));
		}
	}
</style>
