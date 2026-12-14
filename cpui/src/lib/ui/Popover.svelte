<script lang="ts">
	// Popover / menu (DESIGN 4.8). Positioned BESIDE its anchor, never on top
	// of it; closes on outside pointer-down or Esc. It materialises out of its
	// trigger (transform-origin on the anchor's side) and leaves the same way;
	// reopening mid-close reverses from wherever it is.
	//
	//   <button bind:this={btn} onclick={() => (open = !open)}>Env ▾</button>
	//   <Popover anchor={btn} bind:open placement="below-end">…</Popover>
	//
	// A dropdown list (Select) also sets `portal` (glass panes would clip a
	// fixed child), `matchWidth` and `flip` (opens upward when there is more
	// room above).
	//
	// On a phone an anchored popover spans the screen, 8px from each edge,
	// still below or above its anchor (whichever has room): rows a thumb can
	// hit, nothing cut off at an edge. It stays anchored rather than docking
	// to the bottom, where the keyboard would cover a field inside it.
	import { tick, untrack, type Snippet } from 'svelte';
	import { materialize, type MaterializeParams } from './motion';
	import { portal as toBody } from './portal';
	import { dialogOver, layers } from './trap';
	import { viewport } from './viewport.svelte';

	let {
		anchor,
		open = $bindable(false),
		placement = 'below-start',
		width,
		title,
		legend,
		children,
		/** Explicit fixed position, overriding the anchor. */
		at,
		/** Appear and leave at once, with no materialise (a floating composer). */
		instant = false,
		/** Render under <body>, above everything that opened it. */
		portal = false,
		/** At least as wide as the anchor. */
		matchWidth = false,
		/** Open on the other side (below ↔ above) when this one is short. */
		flip = false,
		role = 'dialog',
		id,
		onclose
	}: {
		anchor?: HTMLElement | null;
		open: boolean;
		placement?: 'below-start' | 'below-end' | 'right' | 'above-start' | 'above-end';
		width?: number;
		title?: string;
		legend?: string;
		children: Snippet;
		at?: { left?: number; top?: number; right?: number; bottom?: number };
		instant?: boolean;
		portal?: boolean;
		matchWidth?: boolean;
		flip?: boolean;
		role?: string;
		id?: string;
		onclose?: () => void;
	} = $props();

	// The side it actually opened on (flip may turn below into above).
	let side = $state<typeof placement>(untrack(() => placement));

	// Grow from the side the trigger is on, travelling a few px away from it.
	const motion = $derived.by(() => {
		if (at) return { origin: 'left top', x: -6, y: 0 };
		return (
			{
				'below-start': { origin: 'left top', x: 0, y: -6 },
				'below-end': { origin: 'right top', x: 0, y: -6 },
				'above-start': { origin: 'left bottom', x: 0, y: 6 },
				'above-end': { origin: 'right bottom', x: 0, y: 6 },
				right: { origin: 'left top', x: -6, y: 0 }
			} as const
		)[side];
	});

	const enter = (node: Element, p: MaterializeParams) =>
		instant ? { duration: 0 } : materialize(node, p);

	function close() {
		open = false;
		onclose?.();
	}

	let el = $state<HTMLDivElement | null>(null);
	let pos = $state<{ left?: number; top?: number; right?: number; bottom?: number }>({});
	let minW = $state<number | null>(null);
	let maxH = $state<number | null>(null);

	function place() {
		if (at) {
			pos = at;
			return;
		}
		if (!anchor) return;
		const r = anchor.getBoundingClientRect();
		const vw = window.innerWidth;
		const vh = window.innerHeight;
		const gap = 6;
		const full = viewport.phone;
		minW = matchWidth && !full ? r.width : null;
		// A local, written to `side` once: reading state place() writes would
		// subscribe the effect below to its own write, and a flip would loop.
		// A phone has no room beside the anchor: below it instead.
		let next: typeof placement = full && placement === 'right' ? 'below-start' : placement;
		maxH = null;
		if ((flip || full) && next !== 'right') {
			const below = vh - r.bottom - gap - 8;
			const above = r.top - gap - 8;
			const want = el?.scrollHeight ?? 0;
			const down = next.startsWith('below');
			if (want > (down ? below : above) && (down ? above : below) > (down ? below : above))
				next = ((down ? 'above-' : 'below-') + next.split('-')[1]) as typeof placement;
			maxH = next.startsWith('below') ? below : above;
		}
		side = next;
		// A local again: place() must not read the pos it writes.
		let p: typeof pos = {};
		switch (next) {
			case 'below-start':
				p = { left: Math.max(8, r.left), top: r.bottom + gap };
				break;
			case 'below-end':
				p = { right: Math.max(8, vw - r.right), top: r.bottom + gap };
				break;
			case 'above-start':
				p = { left: Math.max(8, r.left), bottom: vh - r.top + gap };
				break;
			case 'above-end':
				p = { right: Math.max(8, vw - r.right), bottom: vh - r.top + gap };
				break;
			case 'right':
				p = { left: r.right + 10, top: Math.max(8, r.top) };
				break;
		}
		pos = full ? { left: 8, right: 8, top: p.top, bottom: p.bottom } : p;
	}

	$effect(() => {
		if (!open) return;
		place();
		// Measured once rendered: flip needs the list's own height.
		if (flip) void tick().then(place);
		// Esc closes only the top layer, so a menu inside a composer
		// doesn't take the composer with it. A dialog under it may call this
		// once per open dialog for the same key, hence the guard.
		const me = {
			dismiss() {
				if (!open) return;
				close();
				anchor?.focus();
			}
		};
		layers.push(me);
		// A dialog opened from inside (the attachment picker) is not outside.
		const down = (e: PointerEvent) => {
			const t = e.target as Node;
			if (el?.contains(t) || anchor?.contains(t) || dialogOver(me)) return;
			close();
		};
		const key = (e: KeyboardEvent) => {
			if (e.key === 'Escape' && layers.at(-1) === me && !e.defaultPrevented) {
				e.preventDefault();
				me.dismiss();
			}
		};
		const reflow = () => place();
		window.addEventListener('pointerdown', down, true);
		window.addEventListener('keydown', key);
		window.addEventListener('resize', reflow);
		// A portaled list follows its anchor when the page under it scrolls.
		if (portal) window.addEventListener('scroll', reflow, true);
		return () => {
			layers.splice(layers.indexOf(me), 1);
			window.removeEventListener('pointerdown', down, true);
			window.removeEventListener('keydown', key);
			window.removeEventListener('resize', reflow);
			window.removeEventListener('scroll', reflow, true);
		};
	});
</script>

{#if open}
	<div
		bind:this={el}
		{id}
		class="pop island"
		class:top={portal}
		{role}
		use:toBody={portal}
		transition:enter={motion}
		style:left={pos.left !== undefined ? `${pos.left}px` : null}
		style:top={pos.top !== undefined ? `${pos.top}px` : null}
		style:right={pos.right !== undefined ? `${pos.right}px` : null}
		style:bottom={pos.bottom !== undefined ? `${pos.bottom}px` : null}
		style:width={width && !(viewport.phone && !at) ? `${width}px` : null}
		style:min-width={minW ? `${minW}px` : null}
		style:max-height={maxH ? `${maxH}px` : null}
		style:transform-origin={motion.origin}
	>
		{#if title}
			<div class="ph">
				<span class="t">{title}</span>
				{#if legend}<span class="lg2">{legend}</span>{/if}
			</div>
		{/if}
		{@render children()}
	</div>
{/if}

<style>
	.pop {
		position: fixed;
		z-index: var(--z-pop);
		border-radius: var(--r-group);
		padding: 6px;
		display: flex;
		flex-direction: column;
		gap: 1px;
		max-height: calc(100dvh - 24px);
		overscroll-behavior: contain;
		overflow: auto;
		min-width: 180px;
	}
	.top {
		z-index: var(--z-dropdown);
	}
	.ph {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		gap: 10px;
		padding: 6px 8px 8px;
	}
	.t {
		font-family: var(--font-display);
		font-size: var(--fs-section);
	}
	.lg2 {
		font-size: var(--fs-meta);
		color: var(--text-muted);
	}
	/* Menu rows (.menu-item, .menu-div) are shared classes in components.css; the
	 * old .div divider name still works inside a popover. */
	.pop :global(.div) {
		height: 1px;
		background: var(--line);
		margin: 4px 6px;
	}
</style>
