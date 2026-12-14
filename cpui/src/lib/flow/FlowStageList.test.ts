import { render, screen, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import type { FlowDoc } from '$lib/domain/flowdoc';
import {
	aDoc,
	anOutcome,
	aSequence,
	aStage,
	aWatcher,
	MAIN_PHASE
} from '$test/fixtures/flow.svelte';
import FlowStageList from './FlowStageList.svelte';

const setup = (over: Partial<FlowDoc> = {}) => {
	const onselect = vi.fn();
	render(FlowStageList, { doc: aDoc(over), onselect });
	return onselect;
};
const list = () => within(screen.getByRole('region', { name: 'The flow’s stages' }));

describe('FlowStageList', () => {
	it('lists the stages in order, each with its kind and what it does', () => {
		setup({
			stages: [
				aStage('plan', 'agent', { agent: 'planner', description: 'Writes the plan' }),
				aStage('build', 'command'),
				aStage('ship', 'human_gate', { question: 'Ship it?' })
			],
			phases: [{ ...MAIN_PHASE }]
		});
		const items = list().getAllByRole('listitem');
		expect(items.map((li) => li.textContent?.replace(/\s+/g, ' ').trim())).toEqual([
			'agent plan planner Writes the plan',
			'command build (no command)',
			'gate ship Ship it?'
		]);
		// One chain: no heading to tell it apart.
		expect(screen.queryByText(/main · operates on/)).not.toBeInTheDocument();
		expect(screen.getByText('Wiring and arranging stages needs a larger screen.')).toBeVisible();
	});

	it('opens the stage tapped, or the flow’s settings', async () => {
		const onselect = setup({ stages: [aStage('build')], phases: [{ ...MAIN_PHASE }] });
		await userEvent.click(list().getByRole('button', { name: /build/ }));
		expect(onselect).toHaveBeenLastCalledWith({ kind: 'stage', id: 'build' });
		await userEvent.click(list().getByRole('button', { name: /The flow’s settings/ }));
		expect(onselect).toHaveBeenLastCalledWith(null);
	});

	it('heads each chain, and opens the chain tapped', async () => {
		const onselect = setup({
			operates_on: 'merge_request',
			stages: [
				aStage('build'),
				aStage('fix', 'agent', { phase: 'on-ci' }),
				aStage('note', 'action', { phase: 'merged' })
			],
			phases: [
				{ ...MAIN_PHASE },
				aWatcher('on-ci', { on: { signal: 'ci_failed' } }),
				anOutcome('merged', { on: { signal: 'mr_merged' }, then: undefined })
			],
			sequences: [aSequence('lint', [aStage('fmt')])]
		});
		expect(
			list().getByRole('button', { name: 'main · operates on a merge request' })
		).toBeVisible();
		expect(list().getByRole('button', { name: 'merged: on mr_merged → done' })).toBeVisible();
		await userEvent.click(list().getByRole('button', { name: 'on-ci: on ci_failed' }));
		expect(onselect).toHaveBeenLastCalledWith({ kind: 'phase', id: 'on-ci' });
		const chains = list().getAllByRole('list');
		expect(within(chains[1]).getByText('fix')).toBeInTheDocument();
		expect(within(chains[2]).getByText('note')).toBeInTheDocument();
	});

	it('says when there is no stage yet', () => {
		setup({ stages: [], phases: [] });
		expect(screen.getByText('No stages yet.')).toBeInTheDocument();
	});
});
