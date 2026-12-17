<script lang="ts">
	// Modal (DESIGN 4.9): scrim + a 440px opaque island. Esc and the
	// scrim close it; focus is trapped inside while open. size="large" is a
	// workspace of a dialog (the attachment picker): near the full viewport,
	// its body scrolling between a fixed head and foot. A modal opened from
	// inside another stacks over it (portalled after it); Esc closes the top.
	import type { Snippet } from 'svelte';
	import { portal } from './portal';
	import { trap } from './trap';
	import { materialize, scrim } from './motion';

	let {
		open = $bindable(false),
		title,
		icon,
		tone = 'neutral',
		width = 440,
		size,
		children,
		footer,
		initial,
		confirm = false,
		onclose
	}: {
		open: boolean;
		title: string;
		/** A glyph in the 34px round header icon. */
		icon?: string;
		tone?: 'neutral' | 'danger' | 'warn';
		width?: number;
		/** large: near the full viewport (min(90vw, 1200px) × 85dvh); width is ignored. */
		size?: 'large';
		children: Snippet;
		footer?: Snippet;
		/** What to focus first (trap's `initial`): by default the first field,
		 *  else the last button. */
		initial?: () => HTMLElement | null | undefined;
		/** A confirmation (ConfirmHost): it stacks over every sheet, since a
		 *  sheet may be what asked it (--z-confirm). */
		confirm?: boolean;
		onclose?: () => void;
	} = $props();

	function close() {
		open = false;
		onclose?.();
	}
</script>

{#if open}
	<!-- svelte-ignore a11y_no_static_element_interactions -->
	<div
		class="scrim"
		class:confirm
		use:portal
		transition:scrim
		onpointerdown={(e) => e.target === e.currentTarget && close()}
	>
		<div
			use:trap={{ onescape: close, initial }}
			transition:materialize={{ y: 10 }}
			class="dlg island"
			class:large={size === 'large'}
			role="dialog"
			aria-modal="true"
			aria-label={title}
			style:--w={size === 'large' ? undefined : `min(${width}px, calc(100vw - 32px))`}
		>
			<div class="head">
				{#if icon}<span class="ic {tone}">{icon}</span>{/if}
				<h2>{title}</h2>
			</div>
			<div class="body">{@render children()}</div>
			{#if footer}<div class="foot">{@render footer()}</div>{/if}
		</div>
	</div>
{/if}

<style>
	/* Shared .scrim (components.css) plus centring. */
	.scrim {
		display: flex;
		align-items: center;
		justify-content: center;
		padding: 16px;
	}
	.scrim.confirm {
		z-index: var(--z-confirm);
	}
	.dlg {
		width: var(--w);
		border-radius: var(--r-modal);
		box-shadow: var(--specular), var(--shadow-modal);
		padding: 20px 22px 18px;
		display: flex;
		flex-direction: column;
		gap: 14px;
		max-height: calc(100dvh - 32px);
		overflow: auto;
	}
	/* Head and foot stay put; the body scrolls. */
	.dlg.large {
		width: min(1200px, 90vw);
		height: 85dvh;
		overflow: hidden;
	}
	.large .head,
	.large .foot {
		flex: none;
	}
	.large .body {
		flex: 1;
		min-height: 0;
		overflow: auto;
	}
	.head {
		display: flex;
		align-items: center;
		gap: 12px;
	}
	.head h2 {
		font-family: var(--font-body);
		font-style: normal;
		font-size: var(--fs-title);
		font-weight: 600;
	}
	.ic {
		flex: none;
		width: 34px;
		height: 34px;
		border-radius: 50%;
		display: flex;
		align-items: center;
		justify-content: center;
		font-size: var(--fs-lead);
		font-weight: 700;
		background: var(--fill-2);
		color: var(--text);
	}
	.ic.danger {
		background: var(--danger-bg);
		color: var(--danger-text);
	}
	.ic.warn {
		background: var(--warning-bg);
		color: var(--warning-text);
	}
	.body {
		color: var(--text-muted);
		text-wrap: pretty;
		font-size: var(--fs-body);
	}
	.body :global(b),
	.body :global(strong) {
		color: var(--text);
	}
	.foot {
		display: flex;
		justify-content: flex-end;
		gap: 8px;
	}
	/* A phone: a sheet risen from the bottom edge, full width, under the
	   thumb; its buttons share the foot. A large one takes the screen. */
	@media (max-width: 760px) {
		.scrim {
			align-items: flex-end;
			padding: var(--safe-top) 0 0;
		}
		.dlg,
		.dlg.large {
			width: 100%;
			max-width: none;
			max-height: calc(100dvh - var(--safe-top) - 24px);
			border-bottom-left-radius: 0;
			border-bottom-right-radius: 0;
			padding: 18px 16px calc(16px + var(--safe-bottom));
			overscroll-behavior: contain;
		}
		.dlg.large {
			height: calc(100dvh - var(--safe-top) - 24px);
		}
		.foot {
			flex-wrap: wrap;
		}
		.foot > :global(button),
		.foot > :global(.btn) {
			flex: 1 1 auto;
		}
	}
</style>
