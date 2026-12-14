import { render, screen, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { aUnit } from '$test/fixtures/swarm';
import UnitList from './UnitList.svelte';

const names: Record<string, string> = { p1: 'Billing', p2: 'Docs' };
const nameOf = (id: string) => names[id] ?? id;

describe('UnitList', () => {
	it('shows each unit as a card: what it is, where, and its state', () => {
		render(UnitList, {
			units: [
				aUnit({ runId: 'r1', title: 'Add idempotency keys', currentStage: 'build' }),
				aUnit({
					runId: 'r2',
					projectId: 'p2',
					title: 'Fix the docs',
					state: 'waiting_on_human',
					currentStage: undefined
				})
			],
			nameOf,
			onselect: vi.fn()
		});
		const [first, second] = screen.getAllByRole('listitem');
		expect(first).toHaveTextContent(/Add idempotency keys.*Billing · build/);
		expect(within(first).queryByRole('img', { name: 'needs attention' })).not.toBeInTheDocument();
		expect(second).toHaveTextContent(/Fix the docs.*Docs$/);
		expect(within(second).getByRole('img', { name: 'needs attention' })).toBeInTheDocument();
	});

	it('marks a failed unit’s alert in the danger hue', () => {
		render(UnitList, {
			units: [aUnit({ state: 'failed' })],
			nameOf,
			onselect: vi.fn()
		});
		expect(screen.getByRole('img', { name: 'needs attention' })).toHaveClass('tone-danger');
	});

	it('opens the unit tapped', async () => {
		const onselect = vi.fn();
		render(UnitList, { units: [aUnit({ runId: 'r1' })], nameOf, onselect });
		await userEvent.click(screen.getByRole('button', { name: /Add idempotency keys/ }));
		expect(onselect).toHaveBeenCalledExactlyOnceWith('r1');
	});
});
