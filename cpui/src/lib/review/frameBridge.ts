// An HTML page under review, parent side: the page is shown as itself — its
// CSS, its scripts, fonts and libraries from any https URL — in a sandboxed
// frame (HtmlFrame.svelte) with an opaque origin, so it can run script but
// never reach the app's DOM, cookies or session. Into it goes one script of
// ours, the frame agent (frameAgent.ts), which talks to the review page by
// postMessage only.
//
// Everything that comes out of the frame is untrusted: the page's own
// scripts share a realm with the agent and can post look-alike messages.
// parseFrameMessage is the only door — an exact shape per kind, every string
// and list capped — and what passes it is data, shown as escaped text.
import { frameAgent, type FrameConfig } from './frameAgent';
import { locate, rangeAt, textOffset, type CommentAnchor } from './reviewDoc';

/** Script and popups, never the app's origin (allow-same-origin), the top
 *  window (allow-top-navigation*), forms or modal dialogs. */
export const FRAME_SANDBOX = 'allow-scripts allow-popups allow-popups-to-escape-sandbox';

/** The page may load anything over https (the owner's call), never plain
 *  http, post a form or move its base. The sandbox is the boundary; this only
 *  fixes the network. */
export const FRAME_CSP =
	"default-src https: data: blob: 'unsafe-inline' 'unsafe-eval'; form-action 'none'; base-uri 'none'";

export const LIMITS = { quote: 4096, heading: 512, id: 64, outline: 1000, offset: 1e8 } as const;

export interface FrameHeading {
	level: number;
	text: string;
}

export interface FrameRect {
	left: number;
	top: number;
	right: number;
	bottom: number;
}

export interface FrameLocated {
	id: string;
	anchor: CommentAnchor | null;
	/** The index of the heading the comment sits under, or -1. */
	under: number;
}

/** A selection on the page, as the review page gets it. */
export interface FrameSelection {
	quote: string;
	heading: string;
	anchor: CommentAnchor;
	/** Where the selection sits: the frame's coordinates, or the review
	 *  page's once HtmlFrame has placed it. */
	rect: FrameRect;
}

/** What the frame says. */
export type FrameMessage =
	| { apo: 'ready' }
	| ({ apo: 'select' } & FrameSelection)
	| { apo: 'outline'; headings: FrameHeading[] }
	| { apo: 'located'; comments: FrameLocated[] }
	| { apo: 'scroll'; y: number };

/** What the review page tells the frame: quotes and anchors only — the
 *  page's own text, never a comment's body. */
export type FrameCommand =
	| { apo: 'locate'; comments: { id: string; quote: string; anchor?: CommentAnchor }[] }
	| {
			apo: 'paint';
			pending: CommentAnchor | null;
			active: CommentAnchor | null;
			commented: CommentAnchor[];
	  }
	| { apo: 'jump'; heading: number }
	| { apo: 'reveal'; anchor: CommentAnchor }
	| { apo: 'scrollTo'; y: number }
	| { apo: 'clear' };

// After a BOM, whitespace and comments, a doctype keeps its place first, so
// the page keeps standards mode.
const PROLOGUE = /^\uFEFF?(?:\s|<!--[\s\S]*?-->)*<!doctype[^>]*>/i;

/** The frame's srcdoc: the page, with our CSP, a no-referrer policy (a
 *  srcdoc page would send the app's URL as its Referer) and the agent put
 *  first — right after its doctype, or at the very start. */
export function frameDoc(src: string, colors: FrameConfig['colors']): string {
	const cfg: FrameConfig = {
		colors,
		maxQuote: LIMITS.quote,
		maxHeading: LIMITS.heading,
		maxOutline: LIMITS.outline
	};
	// JSON with `<` escaped can hold no `</script`: the script is one piece.
	const json = JSON.stringify(cfg).replace(/</g, '\\u003c');
	const head =
		`<meta http-equiv="Content-Security-Policy" content="${FRAME_CSP}">` +
		'<meta name="referrer" content="no-referrer">' +
		'<script>(function(){var p=window.parent;' +
		`(${String(frameAgent)})({win:window,parent:p,post:function(m){p.postMessage(m,'*')}},` +
		`${json},${String(textOffset)},${String(rangeAt)},${String(locate)})})()</script>`;
	const at = PROLOGUE.exec(src)?.[0].length ?? 0;
	return src.slice(0, at) + head + src.slice(at);
}

// ---- the one door ------------------------------------------------------------

type Obj = Record<string, unknown>;

/** A plain object holding exactly these keys — of any realm, no prototype
 *  tricks, no extra or inherited key. */
function exact(v: unknown, keys: string[]): v is Obj {
	if (typeof v !== 'object' || v === null || Array.isArray(v)) return false;
	const proto = Object.getPrototypeOf(v);
	if (proto !== null && Object.getPrototypeOf(proto) !== null) return false;
	const own = Reflect.ownKeys(v);
	return own.length === keys.length && keys.every((k) => own.includes(k));
}

const int = (v: unknown, min: number, max: number): v is number =>
	typeof v === 'number' && Number.isInteger(v) && v >= min && v <= max;
const str = (v: unknown, max: number): v is string => typeof v === 'string' && v.length <= max;
const finite = (v: unknown): v is number => typeof v === 'number' && Number.isFinite(v);

function anchor(v: unknown): CommentAnchor | null {
	if (!exact(v, ['startBlock', 'startOffset', 'endBlock', 'endOffset'])) return null;
	const { startBlock, startOffset, endBlock, endOffset } = v;
	if (startBlock !== 0 || endBlock !== 0) return null;
	if (!int(startOffset, 0, LIMITS.offset) || !int(endOffset, startOffset, LIMITS.offset))
		return null;
	return { startBlock, startOffset, endBlock, endOffset };
}

function select(m: Obj): FrameMessage | null {
	const a = anchor(m.anchor);
	const r = m.rect;
	if (!a || !str(m.quote, LIMITS.quote) || !str(m.heading, LIMITS.heading)) return null;
	if (!exact(r, ['left', 'top', 'right', 'bottom'])) return null;
	if (![r.left, r.top, r.right, r.bottom].every(finite)) return null;
	const rect = { left: r.left, top: r.top, right: r.right, bottom: r.bottom } as FrameRect;
	return { apo: 'select', quote: m.quote, heading: m.heading, anchor: a, rect };
}

function outline(m: Obj): FrameMessage | null {
	const list = m.headings;
	if (!Array.isArray(list) || list.length > LIMITS.outline) return null;
	const headings: FrameHeading[] = [];
	for (const h of list) {
		if (!exact(h, ['level', 'text']) || !int(h.level, 1, 6) || !str(h.text, LIMITS.heading))
			return null;
		headings.push({ level: h.level, text: h.text });
	}
	return { apo: 'outline', headings };
}

function located(m: Obj, sent: ReadonlySet<string>): FrameMessage | null {
	const list = m.comments;
	if (!Array.isArray(list) || list.length > sent.size) return null;
	const comments: FrameLocated[] = [];
	for (const c of list) {
		if (!exact(c, ['id', 'anchor', 'under'])) return null;
		if (!str(c.id, LIMITS.id) || !sent.has(c.id) || !int(c.under, -1, LIMITS.outline)) return null;
		const a = c.anchor === null ? null : anchor(c.anchor);
		if (c.anchor !== null && !a) return null;
		comments.push({ id: c.id, anchor: a, under: c.under });
	}
	return { apo: 'located', comments };
}

function scroll(m: Obj): FrameMessage | null {
	return int(m.y, 0, LIMITS.offset) ? { apo: 'scroll', y: m.y } : null;
}

/** A message from the frame, typed — or null for anything not exactly one
 *  of its shapes. A located comment's id must be one of those last sent. */
export function parseFrameMessage(data: unknown, sent: ReadonlySet<string>): FrameMessage | null {
	if (typeof data !== 'object' || data === null || !('apo' in data)) return null;
	switch (data.apo) {
		case 'ready':
			return exact(data, ['apo']) ? { apo: 'ready' } : null;
		case 'select':
			return exact(data, ['apo', 'quote', 'heading', 'anchor', 'rect']) ? select(data) : null;
		case 'outline':
			return exact(data, ['apo', 'headings']) ? outline(data) : null;
		case 'located':
			return exact(data, ['apo', 'comments']) ? located(data, sent) : null;
		case 'scroll':
			return exact(data, ['apo', 'y']) ? scroll(data) : null;
	}
	return null;
}
