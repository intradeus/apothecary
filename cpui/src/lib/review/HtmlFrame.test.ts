import { fireEvent, render, screen } from '@testing-library/svelte';
import { tick } from 'svelte';
import {
	afterEach,
	beforeEach,
	describe,
	expect,
	it,
	vi,
	type Mock,
	type MockInstance
} from 'vitest';
import { FRAME_SANDBOX } from './frameBridge';
import HtmlFrame from './HtmlFrame.svelte';

const HOSTILE =
	'<!doctype html><script>parent.spied()</script><img src="https://tracker.test/p.gif" onerror="parent.spied()">' +
	'<a href="javascript:parent.spied()">click</a><h1 onclick="parent.spied()">Plan</h1>';
const anchor = { startBlock: 0, startOffset: 3, endBlock: 0, endOffset: 9 };

const g = window as unknown as Record<string, unknown>;
let spied: Mock;
beforeEach(() => {
	spied = vi.fn();
	g.spied = spied;
});
afterEach(() => {
	delete g.spied;
});

const props = (over = {}) => ({
	src: HOSTILE,
	title: 'artifacts/plan.html',
	comments: [],
	...over
});
const mount = (over = {}) => {
	const r = render(HtmlFrame, props(over));
	const iframe = r.container.querySelector('iframe')!;
	const win = iframe.contentWindow!;
	const posts = vi.spyOn(win, 'postMessage');
	return { ...r, iframe, win, posts };
};
/** A message as the review page receives one: from a window, at an origin. */
const from = (source: MessageEventSource | null, data: unknown, origin = 'null') =>
	window.dispatchEvent(new MessageEvent('message', { data, source, origin }));
const commands = (posts: MockInstance<Window['postMessage']>) => posts.mock.calls.map((c) => c[0]);

describe('HtmlFrame', () => {
	it('shows the page in a frame sandboxed to script and tabs, with its source', () => {
		const { iframe } = mount();
		expect(iframe).toHaveAttribute('sandbox', FRAME_SANDBOX);
		expect(iframe).toHaveAttribute('referrerpolicy', 'no-referrer');
		expect(iframe).toHaveAttribute('title', 'artifacts/plan.html');
		expect(iframe).not.toHaveAttribute('allow');
		const srcdoc = iframe.getAttribute('srcdoc')!;
		expect(srcdoc.startsWith('<!doctype html><meta http-equiv="Content-Security-Policy"')).toBe(
			true
		);
		expect(srcdoc.endsWith(HOSTILE.slice('<!doctype html>'.length))).toBe(true);
	});

	it('puts none of the page’s markup into the app’s own document', () => {
		mount();
		expect(document.querySelectorAll('script')).toHaveLength(0);
		expect(document.querySelectorAll('img, a, h1')).toHaveLength(0);
		const handlers = [...document.querySelectorAll('*')].flatMap((el) =>
			el.getAttributeNames().filter((n) => n.startsWith('on'))
		);
		expect(handlers).toEqual([]);
		expect(document.querySelectorAll('[href], [src]')).toHaveLength(0);
		expect(spied).not.toHaveBeenCalled();
	});

	describe('what the frame says', () => {
		const selection = (quote = 'Step one.') => ({
			apo: 'select',
			quote,
			heading: 'Plan',
			anchor,
			rect: { left: 5, top: 6, right: 50, bottom: 26 }
		});

		it('passes on a selection from its frame, placed on the review page', () => {
			const onselect = vi.fn();
			const { iframe, win } = mount({ onselect });
			iframe.getBoundingClientRect = () => ({ left: 100, top: 200 }) as DOMRect;
			from(win, selection());
			expect(onselect).toHaveBeenCalledExactlyOnceWith({
				quote: 'Step one.',
				heading: 'Plan',
				anchor,
				rect: { left: 105, top: 206, right: 150, bottom: 226 }
			});
		});

		it.each<[string, (win: Window) => void]>([
			['the app’s own window', () => from(window, selection())],
			['no window', () => from(null, selection())],
			['its frame at a real origin', (win) => from(win, selection(), 'https://evil.test')],
			['its frame, out of shape', (win) => from(win, { ...selection(), body: 'x' })],
			['its frame, as JSON', (win) => from(win, JSON.stringify(selection()))]
		])('ignores a selection from %s', (_, send) => {
			const onselect = vi.fn();
			const { win } = mount({ onselect });
			send(win);
			expect(onselect).not.toHaveBeenCalled();
		});

		it('hands a quote holding markup on as plain text', () => {
			const onselect = vi.fn();
			const { win } = mount({ onselect });
			const quote = '<img src=x onerror="parent.spied()">';
			from(win, selection(quote));
			expect(onselect.mock.calls[0][0].quote).toBe(quote);
			expect(document.querySelectorAll('img')).toHaveLength(0);
			expect(spied).not.toHaveBeenCalled();
		});

		it('passes on the outline and where the page is scrolled', () => {
			const onoutline = vi.fn();
			const onscroll = vi.fn();
			const { win } = mount({ onoutline, onscroll });
			from(win, { apo: 'outline', headings: [{ level: 2, text: 'Plan' }] });
			from(win, { apo: 'scroll', y: 300 });
			expect(onoutline).toHaveBeenCalledWith([{ level: 2, text: 'Plan' }]);
			expect(onscroll).toHaveBeenCalledWith(300);
		});
	});

	describe('what the frame is told', () => {
		const comments = [
			{ id: 'c1', quote: 'Step one.', anchor },
			{ id: 'c2', quote: 'Step two.' }
		];

		it('says nothing before its agent is ready, then where it was left, what to find and paint', async () => {
			const { win, posts } = mount({ comments, scrollY: 40, pending: anchor, commented: [anchor] });
			await tick();
			expect(posts).not.toHaveBeenCalled();
			from(win, { apo: 'ready' });
			await tick();
			expect(commands(posts)).toEqual([
				{ apo: 'scrollTo', y: 40 },
				{ apo: 'locate', comments },
				{ apo: 'paint', pending: anchor, active: null, commented: [anchor] }
			]);
			for (const c of posts.mock.calls) expect(c[1]).toBe('*');
		});

		it('takes back found comments only for the ids it sent', async () => {
			const onlocated = vi.fn();
			const { win } = mount({ comments, onlocated });
			from(win, { apo: 'located', comments: [{ id: 'c1', anchor, under: 0 }] });
			expect(onlocated).not.toHaveBeenCalled();
			from(win, { apo: 'ready' });
			await tick();
			from(win, { apo: 'located', comments: [{ id: 'c1', anchor, under: 0 }] });
			from(win, { apo: 'located', comments: [{ id: 'c9', anchor: null, under: -1 }] });
			expect(onlocated).toHaveBeenCalledExactlyOnceWith([{ id: 'c1', anchor, under: 0 }]);
		});

		it('paints again when the selection changes', async () => {
			const { win, posts, rerender } = mount({ comments });
			from(win, { apo: 'ready' });
			await tick();
			posts.mockClear();
			await rerender(props({ comments, active: anchor }));
			expect(commands(posts).filter((c) => c.apo === 'paint')).toEqual([
				{ apo: 'paint', pending: null, active: anchor, commented: [] }
			]);
		});

		it('jumps, reveals, scrolls and clears on the review page’s word', () => {
			const { component, posts } = mount();
			component.jump(2);
			component.reveal(anchor);
			component.scrollTo(0);
			component.clear();
			expect(commands(posts)).toEqual([
				{ apo: 'jump', heading: 2 },
				{ apo: 'reveal', anchor },
				{ apo: 'scrollTo', y: 0 },
				{ apo: 'clear' }
			]);
		});
	});

	it('says when the page sends itself away, and loads it again', async () => {
		const { iframe, container } = mount();
		// The srcdoc's own load (jsdom fires one for its blank page), then another.
		await new Promise((r) => iframe.addEventListener('load', r, { once: true }));
		expect(screen.queryByRole('status')).not.toBeInTheDocument();
		await fireEvent.load(iframe);
		expect(screen.getByRole('status')).toHaveTextContent('This page navigated away');
		expect(container.querySelector('iframe')).toBeNull();

		await fireEvent.click(screen.getByRole('button', { name: 'Reload the document' }));
		expect(screen.queryByRole('status')).not.toBeInTheDocument();
		expect(container.querySelector('iframe')).toHaveAttribute('sandbox', FRAME_SANDBOX);
	});
});
