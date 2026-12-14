<script lang="ts">
	// The review workbench's frame (DESIGN3 §3), shared by the review being
	// written and the one submitted: the files and the open one's outline on
	// the left, the file large in the middle, the comments on the right. It
	// answers to its own width, not the window's — the same frame sits full
	// page in the inbox and inside a run's pings view. Narrower, the file
	// list folds into a picker above the file (each piece hides itself by
	// the `review` container); narrowest, the comments stack below. Without
	// a side (a file only looked at), there is no comment column at all.
	//
	// On a phone the person came to read the file: the frame is one scroll,
	// the file first at its full height (no scroller of its own), the review
	// after it, the panes edge to edge (frontend-standards, "Mobile").
	//
	// With onstep, j/k (and ] [) move between files while the focus is not
	// in a text field.
	import type { Snippet } from 'svelte';

	let {
		nav,
		main,
		side,
		onstep,
		embedded = false
	}: {
		nav: Snippet;
		main: Snippet;
		side?: Snippet;
		onstep?: (d: number) => void;
		/** Inside another view: a fixed height, no page gutters. */
		embedded?: boolean;
	} = $props();

	function onkey(e: KeyboardEvent) {
		if (!onstep || e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey) return;
		const el = e.target instanceof Element ? e.target : null;
		if (el?.closest('input, textarea, select, [contenteditable]:not([contenteditable="false"])'))
			return;
		const d = e.key === 'j' || e.key === ']' ? 1 : e.key === 'k' || e.key === '[' ? -1 : 0;
		if (!d) return;
		e.preventDefault();
		onstep(d);
	}
</script>

<svelte:window onkeydown={onkey} />

<div class="rv" class:embedded>
	<div class="wb" class:bare={!side}>
		<div class="nav glass pane">{@render nav()}</div>
		<section class="main glass pane">{@render main()}</section>
		{#if side}<aside class="side glass pane">{@render side()}</aside>{/if}
	</div>
</div>

<style>
	.rv {
		flex: 1;
		min-height: 0;
		display: flex;
		flex-direction: column;
		container: review / inline-size;
	}
	.wb {
		flex: 1;
		min-height: 0;
		display: grid;
		grid-template-columns: 220px minmax(0, 1fr) var(--aside-w);
		gap: 10px;
		padding: var(--shell-gap);
	}
	.bare {
		grid-template-columns: 220px minmax(0, 1fr);
	}
	.embedded {
		flex: none;
	}
	.embedded .wb {
		flex: none;
		height: min(72dvh, 680px);
		padding: 0;
	}
	.nav,
	.main,
	.side {
		min-height: 0;
		display: flex;
		flex-direction: column;
	}

	@container review (max-width: 1100px) {
		.wb {
			grid-template-columns: minmax(0, 1fr) var(--aside-w);
		}
		.bare {
			grid-template-columns: minmax(0, 1fr);
		}
		.nav {
			display: none;
		}
	}
	@container review (max-width: 700px) {
		/* Stacked: each pane as tall as what it holds; the frame scrolls. */
		.wb {
			grid-template-columns: minmax(0, 1fr);
			grid-auto-rows: max-content;
			align-content: start;
			overflow: auto;
			overscroll-behavior: contain;
			padding: 2px 16px 16px;
		}
		.embedded .wb {
			height: auto;
			overflow: visible;
			padding: 0;
		}
		.main,
		.side {
			overflow: visible;
		}
	}
	/* A phone: one scroll, each pane at its natural height — the file's own
	   scroller and the review's let go, so the frame is the only one. */
	@media (max-width: 760px) {
		.wb,
		.embedded .wb {
			display: flex;
			flex-direction: column;
			gap: 0;
			height: auto;
			overflow: auto;
			overscroll-behavior: contain;
			padding: 0;
		}
		.embedded .wb {
			overflow: visible;
		}
		.nav {
			display: none;
		}
		.main,
		.side {
			flex: none;
			overflow: visible;
			border-radius: 0;
			border-width: 0 0 1px;
		}
		.main > :global(.doc-scroll),
		.side > :global(.side-scroll) {
			flex: none;
			overflow: visible;
		}
	}
</style>
