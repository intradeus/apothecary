// What kind of screen this is, reactively, for a component that renders
// differently on a phone (one pane at a time, a sheet instead of a popover)
// rather than only styling differently (that stays in CSS, with the same
// breakpoints: docs/frontend-standards.md, "Mobile").
//
//   import { viewport } from '$lib/ui/viewport.svelte';
//   {#if viewport.phone}…{/if}
//
// matchMedia is read on every access (cheap) and subscribed only while
// something reactive reads it, so a test can stub matchMedia at any time.
import { createSubscriber } from 'svelte/reactivity';
import { COARSE, NARROW, PHONE } from '$lib/design/tokens';

function query(q: string): () => boolean {
	const subscribe = createSubscriber((update) => {
		if (typeof matchMedia === 'undefined') return;
		const mq = matchMedia(q);
		mq.addEventListener('change', update);
		return () => mq.removeEventListener('change', update);
	});
	return () => {
		subscribe();
		return typeof matchMedia !== 'undefined' && matchMedia(q).matches;
	};
}

const phone = query(PHONE);
const narrow = query(NARROW);
const coarse = query(COARSE);

export const viewport = {
	/** At most 760px wide: one column, the essentials. */
	get phone() {
		return phone();
	},
	/** At most 1000px wide: side columns fold under the main one. */
	get narrow() {
		return narrow();
	},
	/** A touch screen: no hover, finger-sized targets. */
	get coarse() {
		return coarse();
	}
};
