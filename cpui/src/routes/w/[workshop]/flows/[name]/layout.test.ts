import { render } from '@testing-library/svelte';
import { createRawSnippet, flushSync } from 'svelte';
import { describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import Layout from './+layout.svelte';

vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return { page: bindable({ params: { workshop: 'p1', name: 'builder' } }) };
});

describe('the flow route', () => {
	it('mounts a fresh editor for each flow', () => {
		let mounts = 0;
		const children = createRawSnippet(() => ({
			render: () => '<p>flow</p>',
			setup: () => {
				mounts++;
			}
		}));
		render(Layout, { children });
		expect(mounts).toBe(1);

		page.params.workshop = 'p2';
		flushSync();
		expect(mounts).toBe(2);

		page.params.name = 'reviewer';
		flushSync();
		expect(mounts).toBe(3);
	});
});
