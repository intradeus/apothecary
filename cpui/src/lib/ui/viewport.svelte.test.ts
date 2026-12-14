import { flushSync, tick } from 'svelte';
import { describe, expect, it, vi } from 'vitest';
import { asPhone } from '$test/helpers';
import { COARSE, NARROW, PHONE } from '$lib/design/tokens';
import { viewport } from './viewport.svelte';

describe('viewport', () => {
	it('is a desktop with a mouse by default', () => {
		expect(viewport.phone).toBe(false);
		expect(viewport.narrow).toBe(false);
		expect(viewport.coarse).toBe(false);
	});

	it('reads the phone, narrow and coarse queries', () => {
		asPhone();
		expect(viewport.phone).toBe(true);
		expect(viewport.narrow).toBe(true);
		expect(viewport.coarse).toBe(true);
	});

	it('asks each breakpoint by its own query', () => {
		const seen: string[] = [];
		vi.stubGlobal('matchMedia', (q: string) => {
			seen.push(q);
			return { matches: q === NARROW, addEventListener() {}, removeEventListener() {} };
		});
		expect([viewport.phone, viewport.narrow, viewport.coarse]).toEqual([false, true, false]);
		expect(seen).toEqual([PHONE, NARROW, COARSE]);
	});

	it('is false where there is no matchMedia (a server render)', () => {
		vi.stubGlobal('matchMedia', undefined);
		expect(viewport.phone).toBe(false);
	});

	it('follows a change while something reactive reads it', async () => {
		let matches = false;
		let fire = () => {};
		const removed = vi.fn();
		vi.stubGlobal('matchMedia', () => ({
			get matches() {
				return matches;
			},
			addEventListener: (_: string, f: () => void) => (fire = f),
			removeEventListener: removed
		}));
		const seen: boolean[] = [];
		const stop = $effect.root(() => {
			$effect(() => {
				seen.push(viewport.phone);
			});
		});
		flushSync();
		matches = true;
		fire();
		flushSync();
		expect(seen).toEqual([false, true]);
		stop();
		await tick();
		expect(removed).toHaveBeenCalled();
	});
});
