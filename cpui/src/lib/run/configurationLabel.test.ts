import { describe, expect, it } from 'vitest';
import { configurationLabel } from './configurationLabel';

const conf = { id: 'c1', name: 'Fast builder', customized: false, rerun: false };

describe('configurationLabel', () => {
	it('is empty for a run started on a flow by hand', () => {
		expect(configurationLabel(undefined)).toBe('');
	});

	it('is the name as it was', () => {
		expect(configurationLabel(conf)).toBe('Fast builder');
	});

	it('says when the start changed it', () => {
		expect(configurationLabel({ ...conf, customized: true })).toBe('Fast builder · customized');
	});

	it('says when it came from the run a rerun copied', () => {
		expect(configurationLabel({ ...conf, rerun: true })).toBe('Fast builder · rerun');
	});

	it('says both', () => {
		expect(configurationLabel({ ...conf, customized: true, rerun: true })).toBe(
			'Fast builder · customized · rerun'
		);
	});
});
