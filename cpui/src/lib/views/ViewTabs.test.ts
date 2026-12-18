import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { to } from '$lib/core/urls';
import type { View } from '$lib/domain/view';
import { asPhone } from '$test/helpers';
import ViewTabs from './ViewTabs.svelte';

const aView = (id: string, name: string): View => ({
	id,
	kind: 'tickets',
	name,
	position: 0,
	filters: {}
});

const views = [aView('v1', 'My TODO'), aView('v2', 'To review')];

const props = (
	over: Partial<{ views: View[]; active: string; onedit: () => void; onsaveas: () => void }> = {}
) => ({
	views,
	active: '',
	href: (view?: string) => to.tickets({ project: 'p1', view }),
	onnew: vi.fn(),
	onmanage: vi.fn(),
	...over
});

const tab = (name: string) => screen.getByRole('link', { name });

describe('ViewTabs', () => {
	it('shows All, then each view in order, each linking to the page with its view', () => {
		render(ViewTabs, props());
		const nav = screen.getByRole('navigation', { name: 'Views' });
		expect([...nav.querySelectorAll('a')].map((a) => a.textContent)).toEqual([
			'All',
			'My TODO',
			'To review'
		]);
		expect(tab('All')).toHaveAttribute('href', '/tickets?project=p1');
		expect(tab('My TODO')).toHaveAttribute('href', '/tickets?project=p1&view=v1');
		expect(tab('To review')).toHaveAttribute('href', '/tickets?project=p1&view=v2');
	});

	it('marks the tab of the view in the URL, All with none', async () => {
		const { rerender } = render(ViewTabs, props());
		expect(tab('All')).toHaveAttribute('aria-current', 'page');
		expect(tab('My TODO')).not.toHaveAttribute('aria-current');
		await rerender({ active: 'v2' });
		expect(tab('To review')).toHaveAttribute('aria-current', 'page');
		expect(tab('All')).not.toHaveAttribute('aria-current');
	});

	it('marks no tab for a view that is not there (deleted, or someone else’s)', () => {
		render(ViewTabs, props({ active: 'gone' }));
		expect(screen.queryByRole('link', { current: 'page' })).not.toBeInTheDocument();
	});

	it('opens a new view and the manager', async () => {
		const p = props();
		render(ViewTabs, p);
		await userEvent.click(screen.getByRole('button', { name: 'New view' }));
		expect(p.onnew).toHaveBeenCalledOnce();
		await userEvent.click(screen.getByRole('button', { name: 'Manage views' }));
		expect(p.onmanage).toHaveBeenCalledOnce();
	});

	it('has nothing to manage before the first view', () => {
		render(ViewTabs, props({ views: [] }));
		expect(screen.getByRole('link', { name: 'All' })).toBeInTheDocument();
		expect(screen.queryByRole('button', { name: 'Manage views' })).not.toBeInTheDocument();
	});

	it('edits the active view, and offers nothing to edit on All or an unknown view', async () => {
		const onedit = vi.fn();
		const { rerender } = render(ViewTabs, props({ active: 'v1', onedit }));
		await userEvent.click(screen.getByRole('button', { name: 'Edit view' }));
		expect(onedit).toHaveBeenCalledOnce();
		await rerender({ active: '' });
		expect(screen.queryByRole('button', { name: 'Edit view' })).not.toBeInTheDocument();
		await rerender({ active: 'gone' });
		expect(screen.queryByRole('button', { name: 'Edit view' })).not.toBeInTheDocument();
	});

	it('has no edit button where the page does not ask for one', () => {
		render(ViewTabs, props({ active: 'v1' }));
		expect(screen.queryByRole('button', { name: 'Edit view' })).not.toBeInTheDocument();
	});

	it('saves All’s filters as a view, only on All and only when the page asks', async () => {
		const onsaveas = vi.fn();
		const { rerender } = render(ViewTabs, props({ onsaveas }));
		await userEvent.click(screen.getByRole('button', { name: 'Save as view' }));
		expect(onsaveas).toHaveBeenCalledOnce();
		await rerender({ active: 'v1' });
		expect(screen.queryByRole('button', { name: 'Save as view' })).not.toBeInTheDocument();
		await rerender({ active: '', onsaveas: undefined });
		expect(screen.queryByRole('button', { name: 'Save as view' })).not.toBeInTheDocument();
	});

	it('keeps its actions finger-sized on a phone, outside the scrolling strip', () => {
		asPhone();
		render(ViewTabs, props());
		const nav = screen.getByRole('navigation', { name: 'Views' });
		for (const name of ['New view', 'Manage views']) {
			const b = screen.getByRole('button', { name });
			// .btn-icon is min-height and min-width var(--hit) under a finger.
			expect(b).toHaveClass('btn-icon');
			expect(nav.contains(b)).toBe(false);
		}
	});
});
