import { describe, expect, it } from 'vitest';
import { parse } from 'yaml';
import { CUSTOM_EXAMPLE, CUSTOM_SCHEMA, WORKSPACE_DEFINITIONS } from './customWorkspace';

describe('the custom workspace document', () => {
	it('starts from an example that holds both scripts, under the keys the schema knows', () => {
		const doc = parse(CUSTOM_EXAMPLE) as Record<string, Record<string, string>>;
		expect(doc.version).toBe(1);
		expect(doc.on_sandbox_start.as_root).toContain('apt-get install');
		expect(doc.on_workspace_create.as_user).toContain('npm ci');
		const props = CUSTOM_SCHEMA.properties as Record<string, { properties?: object }>;
		for (const [moment, key] of [
			['on_sandbox_start', 'as_root'],
			['on_workspace_create', 'as_user']
		]) {
			expect(Object.keys(doc)).toContain(moment);
			expect(Object.keys(props[moment].properties ?? {})).toEqual([key]);
		}
	});

	it('offers the devcontainer first', () => {
		expect(WORKSPACE_DEFINITIONS).toEqual(['', 'custom']);
	});
});
