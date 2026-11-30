import { render, screen } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import FabCorner from './FabCorner.svelte';

const buttons = createRawSnippet(() => ({
	render: () => '<span><button class="fab">Layout</button><button class="fab">Ask</button></span>'
}));
const published = () => document.documentElement.style.getPropertyValue('--fab-corner-w');

afterEach(() => {
	vi.restoreAllMocks();
});

describe('FabCorner', () => {
	it('holds the buttons it is given, in their order', () => {
		render(FabCorner, { children: buttons });
		const [first, second] = screen.getAllByRole('button');
		expect([first.textContent, second.textContent]).toEqual(['Layout', 'Ask']);
		expect(first.closest('.corner')).not.toBeNull();
	});

	it('publishes how wide it is while it is there', () => {
		vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(88);
		const { unmount } = render(FabCorner, { children: buttons });
		expect(published()).toBe('88px');
		unmount();
		expect(published()).toBe('');
	});
});
