import { render, screen } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';
import { asPhone } from '$test/helpers';
import Breadcrumbs, { type Crumb } from './Breadcrumbs.svelte';

const crumbs: Crumb[] = [
	{ label: 'Desk', href: '/' },
	{ label: 'Workshop' },
	{ label: 'PROJ-12', href: '/tickets/12', mono: true },
	{ label: '01ABCD', href: '/runs/1', mono: true }
];

describe('Breadcrumbs', () => {
	it('is a labelled navigation landmark', () => {
		render(Breadcrumbs, { crumbs });
		expect(screen.getByRole('navigation', { name: 'Breadcrumb' })).toBeInTheDocument();
	});

	it('links the crumbs that have an href', () => {
		render(Breadcrumbs, { crumbs });
		expect(screen.getByRole('link', { name: 'Desk' })).toHaveAttribute('href', '/');
		expect(screen.getByRole('link', { name: 'PROJ-12' })).toHaveAttribute('href', '/tickets/12');
	});

	it('leaves a crumb without an href as plain text', () => {
		render(Breadcrumbs, { crumbs });
		expect(screen.getByText('Workshop')).toBeInTheDocument();
		expect(screen.queryByRole('link', { name: 'Workshop' })).not.toBeInTheDocument();
	});

	it('marks the last crumb as the current page and never links it', () => {
		render(Breadcrumbs, { crumbs });
		expect(screen.getByText('01ABCD')).toHaveAttribute('aria-current', 'page');
		expect(screen.queryByRole('link', { name: '01ABCD' })).not.toBeInTheDocument();
		expect(screen.getByRole('link', { name: 'Desk' })).not.toHaveAttribute('aria-current');
	});

	it('separates crumbs, with none before the first or after the last', () => {
		render(Breadcrumbs, { crumbs });
		expect(screen.getByRole('navigation').textContent!.replace(/\s/g, '')).toBe(
			'Desk/Workshop/PROJ-12/01ABCD'
		);
	});

	it('sets ids and keys in mono, wherever they fall', () => {
		render(Breadcrumbs, { crumbs });
		expect(screen.getByRole('link', { name: 'PROJ-12' })).toHaveClass('mono');
		expect(screen.getByText('01ABCD')).toHaveClass('mono');
		expect(screen.getByRole('link', { name: 'Desk' })).not.toHaveClass('mono');
	});

	describe('on a phone', () => {
		it('is one link up, to the nearest crumb that links', () => {
			asPhone();
			render(Breadcrumbs, { crumbs });
			const nav = screen.getByRole('navigation', { name: 'Breadcrumb' });
			expect(screen.getAllByRole('link')).toHaveLength(1);
			expect(screen.getByRole('link', { name: /PROJ-12/ })).toHaveAttribute('href', '/tickets/12');
			expect(nav).not.toHaveTextContent('Desk');
			expect(nav).not.toHaveTextContent('01ABCD');
		});

		it('skips a crumb that does not link', () => {
			asPhone();
			render(Breadcrumbs, {
				crumbs: [
					{ label: 'Desk', href: '/' },
					{ label: 'Runs', href: '/runs' },
					{ label: 'Workshop' },
					{ label: 'r_1' }
				]
			});
			expect(screen.getByRole('link', { name: /Runs/ })).toHaveAttribute('href', '/runs');
		});

		it('says nothing on a page right under the root', () => {
			asPhone();
			render(Breadcrumbs, { crumbs: [{ label: 'Desk', href: '/' }, { label: 'Runs' }] });
			expect(screen.queryByRole('navigation')).not.toBeInTheDocument();
		});
	});
});
