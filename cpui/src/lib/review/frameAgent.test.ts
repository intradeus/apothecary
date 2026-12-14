import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest';
import { select, stubGeometry } from '$test/fixtures/review';
import { asPhone } from '$test/helpers';
import { frameAgent, type FrameConfig } from './frameAgent';
import { locate, rangeAt, textOffset, type CommentAnchor } from './reviewDoc';

const cfg: FrameConfig = {
	colors: { pending: 'gold', active: 'orange', commented: 'khaki' },
	maxQuote: 4096,
	maxHeading: 512,
	maxOutline: 1000
};
const PAGE =
	'<h1>Plan</h1><p>Ship the webhook first.</p><h2>Risks</h2><p>Retries may double charge.</p>';
const bodyText = () => document.body.textContent ?? '';
const at = (quote: string): CommentAnchor => {
	const i = bodyText().indexOf(quote);
	return { startBlock: 0, startOffset: i, endBlock: 0, endOffset: i + quote.length };
};
const textOf = (sel: string, i = 0) => document.querySelectorAll(sel)[i].firstChild!;

let post: Mock<(msg: unknown) => void>;
let stop: (() => void) | undefined;
type Agent = typeof frameAgent;
function start(
	html = PAGE,
	fns: [Agent, typeof textOffset, typeof rangeAt, typeof locate] = [
		frameAgent,
		textOffset,
		rangeAt,
		locate
	]
) {
	document.body.innerHTML = html;
	post = vi.fn();
	stop = fns[0]({ win: window, parent: window, post }, cfg, fns[1], fns[2], fns[3]);
}
const posted = (kind: string) =>
	post.mock.calls.map((c) => c[0] as { apo: string }).filter((m) => m.apo === kind);
const command = (data: unknown, source: MessageEventSource | null = window) =>
	window.dispatchEvent(new MessageEvent('message', { data, source }));
const release = () => {
	document.dispatchEvent(new MouseEvent('mouseup'));
	vi.advanceTimersByTime(0);
};

beforeEach(() => {
	vi.useFakeTimers();
	stubGeometry();
});
afterEach(() => {
	stop?.();
	stop = undefined;
	vi.useRealTimers();
	window.getSelection()?.removeAllRanges();
	document.body.innerHTML = '';
});

describe('frameAgent', () => {
	it('says it is ready last, after the outline', () => {
		start();
		expect(post.mock.calls.map((c) => (c[0] as { apo: string }).apo)).toEqual(['outline', 'ready']);
	});

	it('waits for the page’s body when it runs first in the head', () => {
		Object.defineProperty(document, 'readyState', { value: 'loading', configurable: true });
		try {
			start();
			expect(post).not.toHaveBeenCalled();
			document.dispatchEvent(new Event('DOMContentLoaded'));
			document.dispatchEvent(new Event('DOMContentLoaded'));
			expect(posted('ready')).toHaveLength(1);
		} finally {
			delete (document as unknown as Record<string, unknown>).readyState;
		}
	});

	describe('a selection', () => {
		it('asks for a comment with its exact quote, nearest heading and body anchor', () => {
			start();
			post.mockClear();
			const text = textOf('p', 1);
			select(text, 12, text, 25);
			release();
			expect(post).toHaveBeenCalledExactlyOnceWith({
				apo: 'select',
				quote: 'double charge',
				heading: 'Risks',
				anchor: at('double charge'),
				rect: { left: 100, top: 200, right: 150, bottom: 220 }
			});
		});

		it('on a touch screen, asks once the selection has rested, with no touchend', () => {
			asPhone();
			start();
			post.mockClear();
			const text = textOf('p', 1);
			select(text, 12, text, 25);
			document.dispatchEvent(new Event('selectionchange'));
			vi.advanceTimersByTime(400);
			document.dispatchEvent(new Event('selectionchange'));
			vi.advanceTimersByTime(400);
			expect(posted('select')).toHaveLength(0);
			vi.advanceTimersByTime(200);
			expect(posted('select')).toEqual([expect.objectContaining({ quote: 'double charge' })]);
		});

		it('with a mouse, waits for the button to be let go', () => {
			start();
			post.mockClear();
			const text = textOf('p', 1);
			select(text, 12, text, 25);
			document.dispatchEvent(new Event('selectionchange'));
			vi.advanceTimersByTime(1000);
			expect(posted('select')).toHaveLength(0);
		});

		it('has no heading above the first one, and a heading’s own text is under it', () => {
			start('<p>Intro words</p><h2>  The   plan </h2>');
			post.mockClear();
			select(textOf('p'), 0, textOf('p'), 5);
			release();
			select(textOf('h2'), 2, textOf('h2'), 5);
			document.dispatchEvent(new KeyboardEvent('keyup', { key: 'Shift' }));
			expect(posted('select').map((m) => (m as unknown as { heading: string }).heading)).toEqual([
				'',
				'The plan'
			]);
		});

		it.each([
			['under two characters', () => select(textOf('p'), 0, textOf('p'), 1)],
			['collapsed', () => select(textOf('p'), 3)],
			[
				'outside the body',
				() => {
					const t = document.head.appendChild(document.createElement('title'));
					t.textContent = 'Page title';
					select(t.firstChild!, 0, t.firstChild!, 4);
				}
			]
		])('asks nothing for one %s', (_, make) => {
			start();
			post.mockClear();
			make();
			release();
			document.dispatchEvent(new KeyboardEvent('keyup', { key: 'a', shiftKey: true }));
			expect(posted('select')).toEqual([]);
			document.head.querySelector('title')?.remove();
		});
	});

	describe('the outline', () => {
		it('lists every heading, and again once one is added — not after any change', async () => {
			start();
			expect(posted('outline')).toEqual([
				{
					apo: 'outline',
					headings: [
						{ level: 1, text: 'Plan' },
						{ level: 2, text: 'Risks' }
					]
				}
			]);
			document.querySelector('p')!.textContent = 'Changed words.';
			await Promise.resolve();
			vi.advanceTimersByTime(200);
			expect(posted('outline')).toHaveLength(1);

			document.body.insertAdjacentHTML('beforeend', '<h3>Later</h3>');
			await Promise.resolve();
			vi.advanceTimersByTime(200);
			expect(posted('outline')).toHaveLength(2);
			expect(posted('outline')[1]).toMatchObject({
				headings: [{ text: 'Plan' }, { text: 'Risks' }, { level: 3, text: 'Later' }]
			});
		});
	});

	describe('finding comments again', () => {
		it('keeps an anchor that still holds its quote, finds a moved one, and loses a gone one', () => {
			start();
			post.mockClear();
			command({
				apo: 'locate',
				comments: [
					{ id: 'kept', quote: 'double\n charge', anchor: at('double charge') },
					{ id: 'moved', quote: 'webhook first', anchor: at('Retries') },
					{ id: 'gone', quote: 'not on the page' },
					{ id: 7, quote: 'no id' }
				]
			});
			expect(post).toHaveBeenCalledExactlyOnceWith({
				apo: 'located',
				comments: [
					{ id: 'kept', anchor: at('double charge'), under: 1 },
					{ id: 'moved', anchor: at('webhook first'), under: 0 },
					{ id: 'gone', anchor: null, under: -1 }
				]
			});
		});

		it('answers nothing to a list that is not one', () => {
			start();
			post.mockClear();
			command({ apo: 'locate', comments: 'all' });
			expect(post).not.toHaveBeenCalled();
		});
	});

	describe('highlights', () => {
		class Highlight {
			ranges: Range[];
			priority = 0;
			constructor(...ranges: Range[]) {
				this.ranges = ranges;
			}
		}
		const g = window as unknown as Record<string, unknown>;
		afterEach(() => {
			delete g.CSS;
			delete g.Highlight;
		});

		it('paints the pending, active and commented passages, its own colours injected', () => {
			const highlights = new Map<string, Highlight>();
			g.CSS = { highlights };
			g.Highlight = Highlight;
			start();
			command({
				apo: 'paint',
				pending: at('double charge'),
				active: null,
				commented: [at('webhook'), { startBlock: 1, startOffset: 0, endBlock: 1, endOffset: 2 }]
			});
			const text = (n: string) => highlights.get(n)?.ranges.map((r) => r.toString());
			expect(text('apo-doc-pending')).toEqual(['double charge']);
			expect(highlights.get('apo-doc-pending')?.priority).toBe(2);
			expect(highlights.has('apo-doc-active')).toBe(false);
			expect(text('apo-doc-commented')).toEqual(['webhook']);
			expect(document.head.querySelector('style')?.textContent).toBe(
				'::highlight(apo-doc-pending){background:gold}::highlight(apo-doc-active){background:orange}::highlight(apo-doc-commented){background:khaki}'
			);

			stop!();
			stop = undefined;
			expect(highlights.size).toBe(0);
			expect(document.head.querySelector('style')).toBeNull();
		});

		it('paints nothing where the Custom Highlight API is missing', () => {
			start();
			command({ apo: 'paint', pending: at('webhook'), active: null, commented: 'x' });
			expect(document.head.querySelector('style')).toBeNull();
		});
	});

	describe('commands', () => {
		it('jumps to a heading and reveals a passage', () => {
			const seen: Element[] = [];
			Element.prototype.scrollIntoView = vi.fn(function (this: Element) {
				seen.push(this);
			});
			start();
			command({ apo: 'jump', heading: 1 });
			command({ apo: 'jump', heading: -1 });
			command({ apo: 'reveal', anchor: at('webhook') });
			command({
				apo: 'reveal',
				anchor: { startBlock: 0, startOffset: 4, endBlock: 0, endOffset: 1 }
			});
			expect(seen.map((e) => e.outerHTML)).toEqual([
				'<h2>Risks</h2>',
				'<p>Ship the webhook first.</p>'
			]);
		});

		it('scrolls back to where the page was left, and drops the selection', () => {
			const scrollTo = vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
			start();
			command({ apo: 'scrollTo', y: 120 });
			command({ apo: 'scrollTo', y: 1.5 });
			expect(scrollTo).toHaveBeenCalledExactlyOnceWith(0, 120);

			select(textOf('p'), 0, textOf('p'), 4);
			command({ apo: 'clear' });
			expect(window.getSelection()?.rangeCount).toBe(0);
		});

		it('takes commands only from the review page, in their shape', () => {
			const scrollTo = vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
			start();
			command({ apo: 'scrollTo', y: 5 }, null);
			command({ apo: 'scrollTo', y: 5 }, new MessageChannel().port1);
			command('{"apo":"scrollTo","y":5}');
			command(null);
			command({ apo: 'nothing' });
			expect(scrollTo).not.toHaveBeenCalled();
		});
	});

	it('tells where the page is scrolled, once per burst', () => {
		start();
		window.dispatchEvent(new Event('scroll'));
		window.dispatchEvent(new Event('scroll'));
		vi.advanceTimersByTime(100);
		expect(posted('scroll')).toEqual([{ apo: 'scroll', y: 0 }]);
	});

	describe('links', () => {
		const click = (el: Element) =>
			!el.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
		let seen: Element[];
		let scrollTo: Mock<typeof window.scrollTo>;
		beforeEach(() => {
			seen = [];
			Element.prototype.scrollIntoView = vi.fn(function (this: Element) {
				seen.push(this);
			});
			scrollTo = vi.spyOn(window, 'scrollTo').mockImplementation(() => {}) as typeof scrollTo;
		});

		it('opens a link to elsewhere in a new tab, never in the frame', () => {
			const open = vi.spyOn(window, 'open').mockImplementation(() => null);
			start('<a href="https://example.test/a"><b>out</b></a>');
			expect(click(document.querySelector('b')!)).toBe(true);
			expect(open).toHaveBeenCalledExactlyOnceWith('https://example.test/a', '_blank', 'noopener');
			expect(seen).toEqual([]);
		});

		it('opens no script or data link, and leaves a click on no link alone', () => {
			const open = vi.spyOn(window, 'open').mockImplementation(() => null);
			start(
				'<a id="js" href="JavaScript:alert(1)">js</a><a id="data" href="data:text/html,x">d</a><p>plain</p>'
			);
			expect(click(document.getElementById('js')!)).toBe(true);
			expect(click(document.getElementById('data')!)).toBe(true);
			expect(click(document.querySelector('p')!)).toBe(false);
			expect(open).not.toHaveBeenCalled();
		});

		it('scrolls to an in-page link’s target inside the frame, never navigating', () => {
			const open = vi.spyOn(window, 'open').mockImplementation(() => null);
			start('<a href="#risks"><b>Risks</b></a><p>…</p><h2 id="risks">Risks</h2>');
			expect(click(document.querySelector('b')!)).toBe(true);
			expect(seen).toEqual([document.getElementById('risks')]);
			expect(open).not.toHaveBeenCalled();
			expect(scrollTo).not.toHaveBeenCalled();
		});

		it('takes "#" and a "#top" with no such element to the top of the page', () => {
			start('<a id="hash" href="#">up</a><a id="top" href="#TOP">top</a>');
			expect(click(document.getElementById('hash')!)).toBe(true);
			expect(click(document.getElementById('top')!)).toBe(true);
			expect(scrollTo.mock.calls).toEqual([
				[0, 0],
				[0, 0]
			]);
			expect(seen).toEqual([]);
		});

		it('scrolls to an element named "top" rather than the top of the page', () => {
			start('<a href="#top">top</a><h2 id="top">Top</h2>');
			expect(click(document.querySelector('a')!)).toBe(true);
			expect(seen).toEqual([document.getElementById('top')]);
			expect(scrollTo).not.toHaveBeenCalled();
		});

		it('finds an <a name> target, and one by its percent-decoded id', () => {
			start(
				'<a id="to-old" href="#old">old</a><a id="to-cafe" href="#caf%C3%A9">café</a><a name="old">x</a><h2 id="café">Café</h2>'
			);
			expect(click(document.getElementById('to-old')!)).toBe(true);
			expect(click(document.getElementById('to-cafe')!)).toBe(true);
			expect(seen).toEqual([
				document.querySelector('a[name="old"]'),
				document.getElementById('café')
			]);
		});

		it('keeps the frame where it is for a fragment with no target, malformed or not', () => {
			start('<a id="bad" href="#%E0%A4%A">bad</a><a id="none" href="#nowhere">none</a>');
			expect(click(document.getElementById('bad')!)).toBe(true);
			expect(click(document.getElementById('none')!)).toBe(true);
			expect(seen).toEqual([]);
			expect(scrollTo).not.toHaveBeenCalled();
		});

		it('leaves an in-page link the page handles itself to the page', () => {
			start('<a href="#tab-2">Tab 2</a><section id="tab-2">two</section>');
			const a = document.querySelector('a')!;
			a.addEventListener('click', (e) => e.preventDefault());
			expect(click(a)).toBe(true);
			expect(seen).toEqual([]);
		});
	});

	it('stops listening once stopped', () => {
		const scrollTo = vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
		const scrolled = vi.fn();
		Element.prototype.scrollIntoView = scrolled;
		start(`${PAGE}<a href="#risks">r</a><b id="risks">x</b>`);
		stop!();
		stop = undefined;
		post.mockClear();
		select(textOf('p'), 0, textOf('p'), 4);
		release();
		command({ apo: 'scrollTo', y: 5 });
		window.dispatchEvent(new Event('scroll'));
		document.body.insertAdjacentHTML('beforeend', '<h3>Later</h3>');
		const clicked = new MouseEvent('click', { bubbles: true, cancelable: true });
		document.querySelector('a')!.dispatchEvent(clicked);
		expect(clicked.defaultPrevented).toBe(false);
		vi.advanceTimersByTime(500);
		expect(post).not.toHaveBeenCalled();
		expect(scrollTo).not.toHaveBeenCalled();
		expect(scrolled).not.toHaveBeenCalled();
	});

	// frameDoc writes these functions into the page as source text: each must
	// stand alone, with nothing of this module around it.
	it('runs as source text, every function standing alone', () => {
		const alone = <T>(fn: T): T => new Function(`return (${String(fn)})`)() as T;
		const scrolled = vi.fn();
		Element.prototype.scrollIntoView = scrolled;
		start(`${PAGE}<a href="#risks">r</a><b id="risks">x</b>`, [
			alone(frameAgent),
			alone(textOffset),
			alone(rangeAt),
			alone(locate)
		]);
		const text = textOf('p', 1);
		select(text, 12, text, 25);
		release();
		command({ apo: 'locate', comments: [{ id: 'a', quote: 'webhook first' }] });
		expect(posted('select')[0]).toMatchObject({ quote: 'double charge', heading: 'Risks' });
		expect(posted('located')[0]).toEqual({
			apo: 'located',
			comments: [{ id: 'a', anchor: at('webhook first'), under: 0 }]
		});
		document.querySelector('a')!.click();
		expect(scrolled.mock.contexts).toEqual([document.getElementById('risks')]);
	});
});
