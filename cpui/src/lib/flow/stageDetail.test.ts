import { describe, expect, it } from 'vitest';
import { aSequence, aStage } from '$test/fixtures/flow.svelte';
import { sequenceOfStage, stageDetail } from './stageDetail';

const lint = aSequence('lint', [aStage('fmt'), aStage('vet')]);

describe('stageDetail', () => {
	it('names what each kind of stage does', () => {
		const said = (...a: Parameters<typeof aStage>) => stageDetail(aStage(...a), [lint]);
		expect(said('a', 'agent', { agent: 'planner' })).toEqual({ text: 'planner', unset: false });
		expect(said('c', 'command', { run_ref: 'test' }).text).toBe('test');
		expect(said('c', 'command', { run: 'make' }).text).toBe('script');
		expect(said('x', 'action', { action: 'open_mr' }).text).toBe('open_mr');
		expect(said('w', 'wait', { for: 'ci_passed' }).text).toBe('for ci_passed');
		expect(said('s', 'service', { service: '$app' }).text).toBe('start $app');
		expect(said('s', 'service', { service: 'db', do: 'stop' }).text).toBe('stop db');
		expect(said('q', 'sequence', { sequence: 'lint' }).text).toBe('lint: fmt → vet');
		expect(said('m', 'manual', { question: 'Deploy it' }).text).toBe('Deploy it');
		expect(said('m', 'manual').text).toBe('by hand');
		expect(said('g', 'human_gate', { question: 'Ship?' }).text).toBe('Ship?');
		expect(said('g', 'human_gate').text).toBe('asks a human');
	});

	it('marks what is not chosen yet', () => {
		const unset = (...a: Parameters<typeof aStage>) => stageDetail(aStage(...a), [lint]).unset;
		expect(unset('a', 'agent')).toBe(true);
		expect(unset('c', 'command')).toBe(true);
		expect(unset('x', 'action')).toBe(true);
		expect(unset('w', 'wait')).toBe(true);
		expect(unset('s', 'service')).toBe(true);
		expect(unset('q', 'sequence')).toBe(true);
		expect(stageDetail(aStage('q', 'sequence', { sequence: 'gone' }), [lint])).toEqual({
			text: 'runs sequence gone (not in this flow)',
			unset: true
		});
	});

	it('finds the sequence a sequence stage runs, and only for one', () => {
		expect(sequenceOfStage(aStage('q', 'sequence', { sequence: 'lint' }), [lint])).toBe(lint);
		expect(sequenceOfStage(aStage('c', 'command', { sequence: 'lint' }), [lint])).toBeUndefined();
	});
});
