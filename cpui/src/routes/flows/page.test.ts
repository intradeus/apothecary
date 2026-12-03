import { render, screen } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { session } from '$lib/app/session.svelte';
import type { Me } from '$lib/domain';
import { aFlow } from '$test/fixtures/flow.svelte';
import Page from './+page.svelte';

vi.mock('$lib/api', () => ({ api: { flows: { list: vi.fn() } } }));

beforeEach(() => {
	vi.clearAllMocks();
	session.me = { user: { id: 'u1', handle: 'ada', name: 'Ada', role: 'member' } } as Me;
});

describe('the Flows page', () => {
	it('heads the library and lists it, with New flow in its header', async () => {
		vi.mocked(api.flows.list).mockResolvedValue([aFlow({ name: 'builder' })]);
		render(Page);
		expect(screen.getByRole('heading', { name: /Flows/ })).toBeInTheDocument();
		expect(screen.getByRole('link', { name: 'Desk' })).toHaveAttribute('href', '/');
		expect(await screen.findByRole('link', { name: 'builder' })).toHaveAttribute(
			'href',
			'/flows/builder'
		);
		expect(screen.getByRole('button', { name: /New flow/ })).toBeEnabled();
	});
});
