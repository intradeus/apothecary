import { render, screen } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';
import UnappliedNotice from './UnappliedNotice.svelte';

describe('UnappliedNotice', () => {
	it('shows nothing when every filter was applied', () => {
		const { container } = render(UnappliedNotice, { warnings: [] });
		expect(container.textContent?.trim()).toBe('');
	});

	it('names each filter left out, as the editor labels it, with its reason', () => {
		render(UnappliedNotice, {
			warnings: [
				{ filter: 'assignee', reason: 'the internal tracker has no assignee' },
				{ filter: 'q', reason: 'no text search' }
			]
		});
		expect(screen.getByText('Not applied here, so the list ignores them:')).toBeInTheDocument();
		const items = screen.getAllByRole('listitem').map((li) => li.textContent?.trim());
		expect(items).toEqual([
			'Assignee: the internal tracker has no assignee',
			'Text: no text search'
		]);
	});

	it('shows a filter it does not know by the engine’s name', () => {
		render(UnappliedNotice, { warnings: [{ filter: 'milestone', reason: 'not supported' }] });
		expect(screen.getByRole('listitem')).toHaveTextContent('milestone: not supported');
	});
});
