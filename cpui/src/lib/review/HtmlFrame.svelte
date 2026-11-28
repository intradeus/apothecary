<script lang="ts">
	// An HTML page under review, shown as itself: in a sandboxed frame with an
	// opaque origin (frameBridge.ts), its scripts running, our frame agent first
	// in it. Everything between the two goes by postMessage: the page is told
	// quotes and anchors (its own text — never a comment's body), and what it
	// says passes only through parseFrameMessage, from that frame, as data.
	import { t } from '$lib/i18n/index.svelte';
	import type { CommentAnchor } from './reviewDoc';
	import {
		FRAME_SANDBOX,
		frameDoc,
		parseFrameMessage,
		type FrameCommand,
		type FrameHeading,
		type FrameLocated,
		type FrameSelection
	} from './frameBridge';

	let {
		src,
		title,
		comments,
		pending = null,
		active = null,
		commented = [],
		scrollY = 0,
		onselect,
		onoutline,
		onlocated,
		onscroll
	}: {
		/** The page's source. */
		src: string;
		title: string;
		/** The comments to find on the page: their quote, and anchor if held. */
		comments: { id: string; quote: string; anchor?: CommentAnchor }[];
		pending?: CommentAnchor | null;
		active?: CommentAnchor | null;
		commented?: CommentAnchor[];
		/** Where the page was left. */
		scrollY?: number;
		onselect?: (s: FrameSelection) => void;
		onoutline?: (headings: FrameHeading[]) => void;
		onlocated?: (found: FrameLocated[]) => void;
		onscroll?: (y: number) => void;
	} = $props();

	let iframe = $state<HTMLIFrameElement | null>(null);
	// Bumped each time an agent says it is ready (a reload's too), so what the
	// page must know is sent again.
	let ready = $state(0);
	let away = $state(false);
	let reloads = $state(0);
	let loads = 0;
	// The ids last sent to locate: the only ones a reply may name.
	let sent: ReadonlySet<string> = new Set();

	// The highlights in the brand's colour, resolved here: the page has no
	// stylesheet of ours.
	const brand =
		getComputedStyle(document.documentElement).getPropertyValue('--brand').trim() || 'Highlight';
	const mix = (pct: number) => `color-mix(in oklch, ${brand} ${pct}%, transparent)`;
	const srcdoc = $derived(frameDoc(src, { pending: mix(32), active: mix(26), commented: mix(14) }));

	// Plain copies: the page gets data, never one of our reactive objects.
	const plain = (a: CommentAnchor | null | undefined): CommentAnchor | null =>
		a
			? {
					startBlock: a.startBlock,
					startOffset: a.startOffset,
					endBlock: a.endBlock,
					endOffset: a.endOffset
				}
			: null;

	function send(cmd: FrameCommand) {
		iframe?.contentWindow?.postMessage(cmd, '*');
	}

	$effect(() => {
		if (!ready) return;
		const list = comments.map((c) => {
			const a = plain(c.anchor);
			return a ? { id: c.id, quote: c.quote, anchor: a } : { id: c.id, quote: c.quote };
		});
		sent = new Set(list.map((c) => c.id));
		send({ apo: 'locate', comments: list });
	});

	$effect(() => {
		if (!ready) return;
		send({
			apo: 'paint',
			pending: plain(pending),
			active: plain(active),
			commented: commented.map((a) => plain(a)!)
		});
	});

	$effect(() => {
		const onMessage = (e: MessageEvent) => {
			// Only that frame's window, at its opaque origin, in one of the shapes.
			if (!iframe || e.source !== iframe.contentWindow || e.origin !== 'null') return;
			const m = parseFrameMessage(e.data, sent);
			if (!m) return;
			switch (m.apo) {
				case 'ready':
					send({ apo: 'scrollTo', y: scrollY });
					ready += 1;
					return;
				case 'select': {
					const box = iframe.getBoundingClientRect();
					const r = m.rect;
					onselect?.({
						quote: m.quote,
						heading: m.heading,
						anchor: m.anchor,
						rect: {
							left: r.left + box.left,
							top: r.top + box.top,
							right: r.right + box.left,
							bottom: r.bottom + box.top
						}
					});
					return;
				}
				case 'outline':
					return onoutline?.(m.headings);
				case 'located':
					return onlocated?.(m.comments);
				case 'scroll':
					return onscroll?.(m.y);
			}
		};
		window.addEventListener('message', onMessage);
		return () => window.removeEventListener('message', onMessage);
	});

	// The srcdoc loads once; a second load is the page sending itself away.
	function onload() {
		loads += 1;
		if (loads > 1) away = true;
	}

	function reload() {
		loads = 0;
		away = false;
		reloads += 1;
	}

	/** Scroll the page to its i-th heading (the outline). */
	export const jump = (heading: number) => send({ apo: 'jump', heading });
	/** Scroll the page to a passage. */
	export const reveal = (anchor: CommentAnchor) => send({ apo: 'reveal', anchor: plain(anchor)! });
	/** Drop the page's selection (the composer closed). */
	export const clear = () => send({ apo: 'clear' });
	export const scrollTo = (y: number) => send({ apo: 'scrollTo', y });
</script>

<div class="frame">
	{#key reloads}
		{#if away}
			<div class="away" role="status">
				<p>{t('doc.frameLeft')}</p>
				<button class="btn-sm" onclick={reload}>{t('doc.frameReload')}</button>
			</div>
		{:else}
			<iframe
				bind:this={iframe}
				{title}
				sandbox={FRAME_SANDBOX}
				{srcdoc}
				referrerpolicy="no-referrer"
				{onload}
			></iframe>
		{/if}
	{/key}
</div>

<style>
	.frame {
		position: relative;
		flex: 1;
		display: flex;
		min-height: 0;
	}
	/* The page on a light canvas of its own, whatever the app's theme: a page
	   that sets no colours reads as it would on its own. */
	iframe {
		flex: 1;
		width: 100%;
		height: 100%;
		border: 0;
		border-radius: var(--r-card);
		color-scheme: light;
		background: Canvas;
	}
	.away {
		flex: 1;
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		gap: 10px;
		color: var(--text-muted);
	}
	.away p {
		margin: 0;
	}
</style>
