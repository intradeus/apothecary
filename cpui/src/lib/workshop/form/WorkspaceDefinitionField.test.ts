import { describe, expect, it, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';
import { flushSync } from 'svelte';
import WorkspaceDefinitionField from './WorkspaceDefinitionField.svelte';
import { CUSTOM_EXAMPLE } from '$lib/domain';

vi.mock('$lib/flow/YamlEditor.svelte', () => import('$test/fixtures/YamlEditorStub.svelte'));
const checkCustomWorkspace = vi.fn();
vi.mock('$lib/api', () => ({
	api: { system: { checkCustomWorkspace: (d: string) => checkCustomWorkspace(d) } }
}));

describe('WorkspaceDefinitionField', () => {
	beforeEach(() => checkCustomWorkspace.mockReset());

	it('offers the devcontainer and set up here, with no document under the devcontainer', () => {
		render(WorkspaceDefinitionField, { definition: '', custom: '' });
		expect(screen.getByRole('radio', { name: /The repository’s devcontainer/ })).toBeChecked();
		expect(screen.getByRole('radio', { name: /Set up here/ })).not.toBeChecked();
		expect(screen.queryByLabelText('Workspace document')).toBeNull();
	});

	it('starts a new document from the example, checked by the engine as it is typed', async () => {
		render(WorkspaceDefinitionField, { definition: '', custom: '' });
		await fireEvent.click(screen.getByRole('radio', { name: /Set up here/ }));
		flushSync();
		const doc = (await screen.findByLabelText('Workspace document')) as HTMLTextAreaElement;
		expect(doc.value).toBe(CUSTOM_EXAMPLE);
		expect(doc.dataset.schema).toBe('loaded');
		expect(doc.dataset.check).toBe('yes');
		expect(screen.getByText(/never run as root/)).toBeTruthy();
	});

	it('keeps a document already written when it is picked again', async () => {
		render(WorkspaceDefinitionField, { definition: '', custom: 'version: 1\n# mine\n' });
		await fireEvent.click(screen.getByRole('radio', { name: /Set up here/ }));
		flushSync();
		expect(
			((await screen.findByLabelText('Workspace document')) as HTMLTextAreaElement).value
		).toBe('version: 1\n# mine\n');
	});

	it('shows a saved custom document as it is', async () => {
		render(WorkspaceDefinitionField, { definition: 'custom', custom: 'version: 1\n' });
		expect(screen.getByRole('radio', { name: /Set up here/ })).toBeChecked();
		expect(
			((await screen.findByLabelText('Workspace document')) as HTMLTextAreaElement).value
		).toBe('version: 1\n');
	});
});
