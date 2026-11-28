import { describe, expect, it } from 'vitest';
import { FRAME_CSP, FRAME_SANDBOX, LIMITS, frameDoc, parseFrameMessage } from './frameBridge';

const colors = { pending: 'gold', active: 'orange', commented: 'khaki' };
const CSP_META = `<meta http-equiv="Content-Security-Policy" content="${FRAME_CSP}">`;
const anchor = { startBlock: 0, startOffset: 3, endBlock: 0, endOffset: 9 };
const rect = { left: 1, top: 2, right: 3, bottom: 4 };
const sent = new Set(['c1', 'c2']);
const parse = (data: unknown) => parseFrameMessage(data, sent);

describe('FRAME_SANDBOX', () => {
	it('lets the page run script and open tabs, never act as the app or the top window', () => {
		const flags = FRAME_SANDBOX.split(' ');
		expect(flags).toEqual(['allow-scripts', 'allow-popups', 'allow-popups-to-escape-sandbox']);
		for (const never of [
			'allow-same-origin',
			'allow-top-navigation',
			'allow-forms',
			'allow-modals'
		])
			expect(FRAME_SANDBOX).not.toContain(never);
	});
});

describe('FRAME_CSP', () => {
	it('loads over https only, posts no form, moves no base', () => {
		expect(FRAME_CSP).toContain('default-src https: data: blob:');
		expect(FRAME_CSP).not.toMatch(/\bhttp:/);
		expect(FRAME_CSP).toContain("form-action 'none'");
		expect(FRAME_CSP).toContain("base-uri 'none'");
	});
});

describe('frameDoc', () => {
	const injected = (doc: string, page: string) => doc.slice(0, doc.length - page.length);

	it('puts our policy and agent right after the doctype, keeping standards mode', () => {
		const page =
			'\uFEFF <!-- made by an agent -->\n<!DOCTYPE html><html><body><h1>Plan</h1></body></html>';
		const doc = frameDoc(page, colors);
		const at = page.indexOf('<html>');
		expect(
			doc.startsWith(
				page.slice(0, at) + CSP_META + '<meta name="referrer" content="no-referrer"><script>'
			)
		).toBe(true);
		expect(doc.endsWith('</script>' + page.slice(at))).toBe(true);
	});

	it('puts them first when the page has no doctype', () => {
		const page = '<!-- no doctype --><p>Plan</p>';
		const doc = frameDoc(page, colors);
		expect(doc.startsWith(CSP_META)).toBe(true);
		expect(doc.endsWith('</script>' + page)).toBe(true);
	});

	it('holds no early </script, whatever its settings say', () => {
		const page = '<p>x</p>';
		const doc = frameDoc(page, { ...colors, pending: '</script><img src=x onerror=alert(1)>' });
		const ours = injected(doc, page);
		expect(ours.match(/<\/script/gi)).toHaveLength(1);
		expect(ours.endsWith('</script>')).toBe(true);
		expect(ours).toContain('\\u003c/script>\\u003cimg');
	});

	it('runs the agent it injects, posting to the window above', async () => {
		// jsdom loads no srcdoc: run the injected script here, where the
		// window above is this one.
		const page = '<h1>Plan</h1>';
		const script = /<script>([\s\S]*)<\/script>/.exec(injected(frameDoc(page, colors), page))![1];
		document.body.innerHTML = page;
		const got: unknown[] = [];
		const onMessage = (e: MessageEvent) => got.push(e.data);
		window.addEventListener('message', onMessage);
		try {
			new Function(script)();
			await expect
				.poll(() => got)
				.toEqual([{ apo: 'outline', headings: [{ level: 1, text: 'Plan' }] }, { apo: 'ready' }]);
		} finally {
			window.removeEventListener('message', onMessage);
			document.body.innerHTML = '';
		}
	});
});

describe('parseFrameMessage', () => {
	it.each<[string, unknown]>([
		['ready', { apo: 'ready' }],
		['select', { apo: 'select', quote: 'Step one.', heading: 'Plan', anchor, rect }],
		[
			'outline',
			{
				apo: 'outline',
				headings: [
					{ level: 1, text: 'Plan' },
					{ level: 6, text: '' }
				]
			}
		],
		[
			'located',
			{
				apo: 'located',
				comments: [
					{ id: 'c1', anchor, under: 0 },
					{ id: 'c2', anchor: null, under: -1 }
				]
			}
		],
		['scroll', { apo: 'scroll', y: 120 }]
	])('reads a %s message as it is', (_, data) => {
		expect(parse(data)).toEqual(data);
	});

	it('copies what it reads, keeping nothing of the object it was handed', () => {
		const data = {
			apo: 'select',
			quote: 'q!',
			heading: '',
			anchor: { ...anchor },
			rect: { ...rect }
		};
		const got = parse(data);
		expect(got).toEqual(data);
		expect(got).not.toBe(data);
		expect((got as typeof data).anchor).not.toBe(data.anchor);
	});

	const select = (over: Record<string, unknown>) => ({
		apo: 'select',
		quote: 'q!',
		heading: 'h',
		anchor,
		rect,
		...over
	});
	const big = (n: number) => 'x'.repeat(n + 1);

	it.each<[string, unknown]>([
		['a string', 'ready'],
		['JSON of a message', '{"apo":"ready"}'],
		['null', null],
		['a number', 7],
		['an array', [{ apo: 'ready' }]],
		['an unknown kind', { apo: 'eval' }],
		['no kind', { quote: 'q' }],
		['an extra key', { apo: 'ready', also: 1 }],
		['a __proto__ key', JSON.parse('{"apo":"ready","__proto__":{"polluted":1}}')],
		['a constructor key', { apo: 'scroll', y: 1, constructor: 1 }],
		['another prototype', Object.assign(Object.create({ inherited: 1 }), { apo: 'ready' })],
		[
			'a class instance',
			new (class Msg {
				apo = 'ready';
			})()
		],
		['a number quote', select({ quote: 7 })],
		['an oversized quote', select({ quote: big(LIMITS.quote) })],
		['an oversized heading', select({ heading: big(LIMITS.heading) })],
		['a string offset', select({ anchor: { ...anchor, startOffset: '3' } })],
		['a negative offset', select({ anchor: { ...anchor, startOffset: -1 } })],
		['a fractional offset', select({ anchor: { ...anchor, endOffset: 9.5 } })],
		['an offset past the cap', select({ anchor: { ...anchor, endOffset: LIMITS.offset + 1 } })],
		['an anchor ending before it starts', select({ anchor: { ...anchor, endOffset: 2 } })],
		['an anchor in another block', select({ anchor: { ...anchor, endBlock: 1 } })],
		['an anchor with an extra key', select({ anchor: { ...anchor, text: 'x' } })],
		['a NaN in its rect', select({ rect: { ...rect, left: NaN } })],
		['an Infinity in its rect', select({ rect: { ...rect, bottom: Infinity } })],
		['a rect missing a side', select({ rect: { left: 1, top: 2, right: 3 } })],
		['a missing anchor', select({ anchor: null })],
		['headings that are not a list', { apo: 'outline', headings: 'h1' }],
		['a heading level 0', { apo: 'outline', headings: [{ level: 0, text: 'x' }] }],
		['a heading level 7', { apo: 'outline', headings: [{ level: 7, text: 'x' }] }],
		[
			'an oversized heading text',
			{ apo: 'outline', headings: [{ level: 1, text: big(LIMITS.heading) }] }
		],
		[
			'too many headings',
			{ apo: 'outline', headings: Array(LIMITS.outline + 1).fill({ level: 1, text: 'x' }) }
		],
		[
			'a located id never sent',
			{ apo: 'located', comments: [{ id: 'other', anchor: null, under: -1 }] }
		],
		[
			'a located __proto__ id',
			{ apo: 'located', comments: [{ id: '__proto__', anchor: null, under: -1 }] }
		],
		[
			'an oversized located id',
			{ apo: 'located', comments: [{ id: big(LIMITS.id), anchor: null, under: -1 }] }
		],
		[
			'a located under below -1',
			{ apo: 'located', comments: [{ id: 'c1', anchor: null, under: -2 }] }
		],
		[
			'a located bad anchor',
			{ apo: 'located', comments: [{ id: 'c1', anchor: { x: 1 }, under: 0 }] }
		],
		[
			'a located entry with an extra key',
			{ apo: 'located', comments: [{ id: 'c1', anchor: null, under: 0, body: 'x' }] }
		],
		[
			'more located than sent',
			{
				apo: 'located',
				comments: ['c1', 'c2', 'c1'].map((id) => ({ id, anchor: null, under: -1 }))
			}
		],
		['located that is not a list', { apo: 'located', comments: {} }],
		['a fractional scroll', { apo: 'scroll', y: 1.5 }],
		['a negative scroll', { apo: 'scroll', y: -1 }]
	])('refuses %s', (_, data) => {
		expect(parse(data)).toBeNull();
	});
});
