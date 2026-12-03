import { describe, expect, it } from 'vitest';
import { defaultFor, typesOf, type ConfigurationDefault } from './configuration';

const d = (kind: ConfigurationDefault['kind'], type: string, id: string): ConfigurationDefault => ({
	kind,
	type,
	configurationId: id,
	configurationName: id,
	problem: ''
});

describe('defaultFor', () => {
	const defaults = [d('ticket', '', 'any'), d('ticket', 'fix', 'fast'), d('nothing', '', 'n')];

	it("prefers the type's own default", () => {
		expect(defaultFor(defaults, 'ticket', 'fix')?.configurationId).toBe('fast');
	});
	it('falls back to the any-type default', () => {
		expect(defaultFor(defaults, 'ticket', 'feat')?.configurationId).toBe('any');
		expect(defaultFor(defaults, 'ticket')?.configurationId).toBe('any');
	});
	it('never crosses kinds', () => {
		expect(defaultFor(defaults, 'merge_request')).toBeUndefined();
		expect(defaultFor([d('ticket', 'fix', 'fast')], 'ticket', 'feat')).toBeUndefined();
	});
	it('skips one that does not fit for the next', () => {
		expect(defaultFor(defaults, 'ticket', 'fix', (id) => id !== 'fast')?.configurationId).toBe(
			'any'
		);
		expect(defaultFor(defaults, 'ticket', 'fix', () => false)).toBeUndefined();
	});
});

describe('typesOf', () => {
	it('lists the change types for tickets only', () => {
		expect(typesOf('ticket')).toContain('hotfix');
		expect(typesOf('merge_request')).toEqual([]);
		expect(typesOf('nothing')).toEqual([]);
	});
});
