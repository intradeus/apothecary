import { render, screen } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { session } from '$lib/app/session.svelte';
import type { FlowValidation, Me } from '$lib/domain';
import { readDoc } from '$test/fixtures/logic';
import { aFlow } from '$test/fixtures/flow.svelte';
import Page from './+page.svelte';

vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return { page: bindable({ params: { name: 'builder' } }) };
});
vi.mock('@xyflow/svelte', () => import('$test/fixtures/xyflow.svelte'));
vi.mock('$lib/flow/YamlEditor.svelte', () => import('$test/fixtures/YamlEditorStub.svelte'));
vi.mock('$lib/api', () => ({
	api: {
		flows: {
			get: vi.fn(),
			versions: vi.fn(),
			validate: vi.fn(),
			schema: vi.fn(),
			getInWorkshop: vi.fn(),
			workshopVersions: vi.fn()
		},
		system: { actions: vi.fn(), signals: vi.fn(), harnessOptions: vi.fn() }
	}
}));

const YAML =
	'name: builder\nversion: 5\nparameters: {}\nmain:\n  - { id: build, type: command, run: make }\n';
const valid = (): FlowValidation => ({
	ok: true,
	errors: [],
	warnings: [],
	parameters: [],
	refs: [],
	phases: [],
	stages: 1,
	doc: readDoc(YAML)
});

beforeEach(() => {
	vi.clearAllMocks();
	session.me = { user: { id: 'u1', handle: 'ada', name: 'Ada', role: 'member' } } as Me;
	vi.mocked(api.flows.versions).mockResolvedValue([]);
	vi.mocked(api.flows.validate).mockResolvedValue(valid());
	vi.mocked(api.flows.schema).mockResolvedValue({});
	vi.mocked(api.system.actions).mockResolvedValue([]);
	vi.mocked(api.system.signals).mockResolvedValue([]);
	vi.mocked(api.system.harnessOptions).mockResolvedValue([]);
});

describe('a flow of the library', () => {
	it('opens the URL’s flow from the library, writable', async () => {
		vi.mocked(api.flows.get).mockResolvedValue(aFlow({ yaml: YAML }));
		render(Page);
		expect(await screen.findByRole('button', { name: 'node build' })).toBeInTheDocument();
		expect(api.flows.get).toHaveBeenCalledWith('builder');
		expect(screen.getByRole('link', { name: 'Flows' })).toHaveAttribute('href', '/flows');
		expect(screen.getByRole('button', { name: 'Clone' })).toBeEnabled();
	});

	// The flow-editor parity rule: a built-in rebuilds in the library's editor.
	it('rebuilds a built-in, offering to save it as one’s own copy', async () => {
		vi.mocked(api.flows.get).mockResolvedValue(aFlow({ yaml: YAML, builtin: true }));
		render(Page);
		expect(await screen.findByRole('button', { name: 'node build' })).toBeInTheDocument();
		expect(screen.getByText('Built-in template.')).toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Save as copy' })).toHaveAttribute(
			'title',
			'Saving creates your own copy under this name: it changes every workshop of yours that names it'
		);
	});
});
