// The frame agent: the one script the review page puts into an HTML page it
// shows (frameBridge.ts frameDoc), first in its <head>, inside the sandboxed
// frame. It turns the reviewer's selections into comment requests, lists the
// page's headings, finds comments' quotes again and paints their highlights
// — talking to the review page only by postMessage, in the shapes
// parseFrameMessage checks.
//
// It runs as source text: frameDoc writes String(frameAgent) into the page.
// So it is ONE function that references nothing outside its own body — no
// import, no module variable, no helper — but what it is handed: the window,
// a post bound to the parent at startup, its settings, and reviewDoc's
// self-contained textOffset, rangeAt and locate. frameAgent.test.ts holds it
// to that.
//
// Anchors are offsets into the text of the page's body, as one block:
// { startBlock: 0, startOffset, endBlock: 0, endOffset }, so the review
// page keeps its CommentAnchor and its drafts as they are.
//
// Nothing it is sent is secret: quotes and anchors, the page's own text.
// Comment bodies never enter the frame.
import type { CommentAnchor } from './reviewDoc';
import type { locate as Locate, rangeAt as RangeAt, textOffset as TextOffset } from './reviewDoc';

export interface FrameEnv {
	/** The frame's window. */
	win: Window & typeof globalThis;
	/** The review page: the only source of commands. */
	parent: unknown;
	/** Send a message to the review page. */
	post: (msg: unknown) => void;
}

export interface FrameConfig {
	/** Highlight colours, as CSS colour values. */
	colors: { pending: string; active: string; commented: string };
	maxQuote: number;
	maxHeading: number;
	maxOutline: number;
}

export function frameAgent(
	env: FrameEnv,
	cfg: FrameConfig,
	textOffset: typeof TextOffset,
	rangeAt: typeof RangeAt,
	locate: typeof Locate
): () => void {
	const win = env.win;
	const doc = win.document;
	const timers: number[] = [];
	const later = (fn: () => void, ms: number) => {
		const id = win.setTimeout(fn, ms);
		timers.push(id);
		return id;
	};
	const squash = (s: string) => s.replace(/\s+/g, ' ').trim();
	const bare = (s: string) => s.replace(/\s+/g, '');
	const body = () => doc.body;
	const headings = (): HTMLElement[] =>
		body() ? Array.from(body().querySelectorAll<HTMLElement>('h1,h2,h3,h4,h5,h6')) : [];
	const isCount = (n: unknown): n is number =>
		typeof n === 'number' && Number.isInteger(n) && n >= 0 && n <= 1e8;
	const isAnchor = (a: unknown): a is CommentAnchor => {
		const o = a as CommentAnchor | null;
		return (
			!!o &&
			typeof o === 'object' &&
			o.startBlock === 0 &&
			o.endBlock === 0 &&
			isCount(o.startOffset) &&
			isCount(o.endOffset) &&
			o.startOffset <= o.endOffset
		);
	};
	const rangeOf = (a: CommentAnchor) =>
		body() ? rangeAt(body(), a.startOffset, a.endOffset) : null;
	// The index of the heading at or before a point of the page, in document
	// order: the last heading that is the node, holds it or comes before it.
	const headingAt = (node: Node): number => {
		let at = -1;
		headings().forEach((h, i) => {
			if (h === node || h.compareDocumentPosition(node) & 4) at = i;
		});
		return at;
	};

	// ---- selection -----------------------------------------------------------

	const capture = () => {
		const sel = win.getSelection();
		const root = body();
		if (!sel || sel.isCollapsed || sel.rangeCount === 0 || !root) return;
		const range = sel.getRangeAt(0);
		if (!root.contains(range.commonAncestorContainer)) return;
		const quote = sel.toString().trim();
		if (quote.length < 2) return;
		const h = headingAt(range.startContainer);
		const r =
			typeof range.getBoundingClientRect === 'function'
				? range.getBoundingClientRect()
				: { left: 0, top: 0, right: 0, bottom: 0 };
		const num = (n: number) => (Number.isFinite(n) ? n : 0);
		env.post({
			apo: 'select',
			quote: quote.slice(0, cfg.maxQuote),
			heading: h < 0 ? '' : squash(headings()[h].textContent ?? '').slice(0, cfg.maxHeading),
			anchor: {
				startBlock: 0,
				startOffset: textOffset(root, range.startContainer, range.startOffset),
				endBlock: 0,
				endOffset: textOffset(root, range.endContainer, range.endOffset)
			},
			rect: { left: num(r.left), top: num(r.top), right: num(r.right), bottom: num(r.bottom) }
		});
	};
	const onUp = () => void later(capture, 0); // let the selection settle
	// A finger drags the selection's handles, which fire no touchend: on a
	// touch screen, a selection that has rested a moment is taken as made.
	const touch = typeof win.matchMedia === 'function' && win.matchMedia('(pointer: coarse)').matches;
	let settle = 0;
	const onSelectionChange = () => {
		win.clearTimeout(settle);
		settle = later(capture, 600);
	};
	const onKeyUp = (e: KeyboardEvent) => {
		if (e.shiftKey || e.key === 'Shift') capture();
	};

	// ---- outline -------------------------------------------------------------

	let sent = '';
	const outline = () => {
		const list = headings()
			.slice(0, cfg.maxOutline)
			.map((h) => ({
				level: Number(h.tagName[1]),
				text: squash(h.textContent ?? '').slice(0, cfg.maxHeading)
			}));
		const key = JSON.stringify(list);
		if (key === sent) return;
		sent = key;
		env.post({ apo: 'outline', headings: list });
	};
	let pendingOutline: number | null = null;
	const observer = new win.MutationObserver(() => {
		if (pendingOutline !== null) return;
		pendingOutline = later(() => {
			pendingOutline = null;
			outline();
		}, 150);
	});

	// ---- highlights ----------------------------------------------------------

	type Registry = { set(k: string, v: object): void; delete(k: string): void };
	type HighlightCtor = new (...ranges: Range[]) => { priority: number };
	const g = win as unknown as { CSS?: { highlights?: Registry }; Highlight?: HighlightCtor };
	const NAMES = {
		pending: 'apo-doc-pending',
		active: 'apo-doc-active',
		commented: 'apo-doc-commented'
	};
	let style: HTMLStyleElement | null = null;
	const paint = (name: string, priority: number, anchors: CommentAnchor[]) => {
		const reg = g.CSS?.highlights;
		if (!reg || typeof g.Highlight !== 'function') return;
		if (!style) {
			style = doc.createElement('style');
			style.textContent =
				`::highlight(${NAMES.pending}){background:${cfg.colors.pending}}` +
				`::highlight(${NAMES.active}){background:${cfg.colors.active}}` +
				`::highlight(${NAMES.commented}){background:${cfg.colors.commented}}`;
			(doc.head ?? doc.documentElement).appendChild(style);
		}
		reg.delete(name);
		const ranges = anchors.map(rangeOf).filter((r): r is Range => !!r);
		if (!ranges.length) return;
		const h = new g.Highlight(...ranges);
		h.priority = priority;
		reg.set(name, h);
	};

	// ---- commands ------------------------------------------------------------

	const locateAll = (list: unknown) => {
		if (!Array.isArray(list)) return;
		const text = body()?.textContent ?? '';
		const one = [{ raw: '', heading: '', startLine: 0, endLine: 0 }];
		const out: { id: string; anchor: CommentAnchor | null; under: number }[] = [];
		for (const c of list) {
			if (!c || typeof c.id !== 'string' || typeof c.quote !== 'string') continue;
			const a: CommentAnchor | null =
				isAnchor(c.anchor) &&
				c.anchor.endOffset <= text.length &&
				bare(text.slice(c.anchor.startOffset, c.anchor.endOffset)) === bare(c.quote)
					? c.anchor
					: locate([text], one, { quote: c.quote, startLine: 0, endLine: 0 });
			const r = a ? rangeOf(a) : null;
			out.push({ id: c.id, anchor: a, under: r ? headingAt(r.startContainer) : -1 });
		}
		env.post({ apo: 'located', comments: out });
	};

	const onMessage = (e: MessageEvent) => {
		if (e.source !== env.parent) return;
		const m = e.data;
		if (!m || typeof m !== 'object' || typeof m.apo !== 'string') return;
		switch (m.apo) {
			case 'locate':
				return locateAll(m.comments);
			case 'paint': {
				const ok = (a: unknown) => (isAnchor(a) ? [a] : []);
				paint(NAMES.pending, 2, ok(m.pending));
				paint(NAMES.active, 1, ok(m.active));
				paint(NAMES.commented, 0, Array.isArray(m.commented) ? m.commented.filter(isAnchor) : []);
				return;
			}
			case 'jump':
				if (isCount(m.heading))
					headings()[m.heading]?.scrollIntoView({ behavior: 'smooth', block: 'start' });
				return;
			case 'reveal': {
				const r = isAnchor(m.anchor) ? rangeOf(m.anchor) : null;
				const n = r?.startContainer;
				const el = n && (n.nodeType === 1 ? (n as Element) : n.parentElement);
				el?.scrollIntoView({ behavior: 'smooth', block: 'center' });
				return;
			}
			case 'scrollTo':
				if (isCount(m.y)) win.scrollTo(0, m.y);
				return;
			case 'clear':
				win.getSelection()?.removeAllRanges();
		}
	};

	// ---- scroll and links ----------------------------------------------------

	let scrollQueued = false;
	const onScroll = () => {
		if (scrollQueued) return;
		scrollQueued = true;
		later(() => {
			scrollQueued = false;
			env.post({ apo: 'scroll', y: Math.max(0, Math.round(win.scrollY)) });
		}, 100);
	};

	// A link never takes the review document away: one to elsewhere opens in
	// a new tab (the web only — never a script or data URL), an in-page
	// #fragment is scrolled to by onFragment.
	const onClick = (e: MouseEvent) => {
		const t = e.target as Element | null;
		const a = t && typeof t.closest === 'function' ? t.closest('a[href]') : null;
		if (!a || (a.getAttribute('href') ?? '').startsWith('#')) return;
		e.preventDefault();
		const href = (a as HTMLAnchorElement).href;
		if (/^(https?|mailto):/i.test(href)) win.open(href, '_blank', 'noopener');
	};

	// An in-page #fragment scrolls inside the frame. A srcdoc page's links
	// resolve against the review page's URL, so left alone the click would
	// load the app into the frame, not scroll it; base-uri 'none' rules out a
	// <base>. It listens last, on the window as the click bubbles out, so a
	// page script that handles its own #links (tabs) and prevents the click
	// keeps it. The target is found as the HTML spec finds an indicated
	// element: an id, else an <a name>, the fragment as written then
	// percent-decoded; "#" or a missing "#top" is the top of the page.
	const onFragment = (e: MouseEvent) => {
		if (e.defaultPrevented) return;
		const t = e.target as Element | null;
		const a = t && typeof t.closest === 'function' ? t.closest('a[href]') : null;
		const href = a?.getAttribute('href') ?? '';
		if (!href.startsWith('#')) return;
		e.preventDefault();
		const raw = href.slice(1);
		let decoded: string | null = null;
		try {
			decoded = decodeURIComponent(raw);
		} catch {
			// A malformed escape: only the fragment as written can match.
		}
		const find = (f: string) =>
			doc.getElementById(f) ??
			Array.from(doc.querySelectorAll('a[name]')).find((n) => n.getAttribute('name') === f);
		const el = raw ? (find(raw) ?? (decoded === null ? undefined : find(decoded))) : undefined;
		if (el) el.scrollIntoView();
		else if (!raw || decoded?.toLowerCase() === 'top') win.scrollTo(0, 0);
	};

	// ---- start and stop ------------------------------------------------------

	doc.addEventListener('mouseup', onUp);
	doc.addEventListener('touchend', onUp);
	if (touch) doc.addEventListener('selectionchange', onSelectionChange);
	doc.addEventListener('keyup', onKeyUp);
	doc.addEventListener('click', onClick, true);
	win.addEventListener('click', onFragment);
	win.addEventListener('scroll', onScroll);
	win.addEventListener('message', onMessage);
	// The agent runs before the page's body exists: the rest waits for it.
	let started = false;
	const start = () => {
		if (started) return;
		started = true;
		outline();
		if (body()) observer.observe(body(), { childList: true, subtree: true, characterData: true });
		env.post({ apo: 'ready' });
	};
	if (doc.readyState === 'loading') doc.addEventListener('DOMContentLoaded', start);
	else start();

	return () => {
		doc.removeEventListener('mouseup', onUp);
		doc.removeEventListener('touchend', onUp);
		doc.removeEventListener('selectionchange', onSelectionChange);
		doc.removeEventListener('keyup', onKeyUp);
		doc.removeEventListener('click', onClick, true);
		win.removeEventListener('click', onFragment);
		doc.removeEventListener('DOMContentLoaded', start);
		win.removeEventListener('scroll', onScroll);
		win.removeEventListener('message', onMessage);
		observer.disconnect();
		timers.forEach((id) => win.clearTimeout(id));
		const reg = g.CSS?.highlights;
		Object.values(NAMES).forEach((n) => reg?.delete(n));
		style?.remove();
	};
}
