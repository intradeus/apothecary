import { render, screen } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import { session } from '$lib/app/session.svelte';
import type { FlowValidation, Me } from '$lib/domain';
import { aProject, aViewerProject } from '$test/fixtures';
import { readDoc } from '$test/fixtures/logic';
import { aFlow } from '$test/fixtures/flow.svelte';
import Page from './+page.svelte';

vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return { page: bindable({ params: { workshop: 'p1', name: 'builder' } }) };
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
	session.me = { user: { id: 'u2', handle: 'bo', name: 'Bo', role: 'member' } } as Me;
	fleet.projects = [];
	fleet.updatedAt = null;
	vi.mocked(api.flows.getInWorkshop).mockResolvedValue(aFlow({ yaml: YAML }));
	vi.mocked(api.flows.workshopVersions).mockResolvedValue([]);
	vi.mocked(api.flows.validate).mockResolvedValue(valid());
	vi.mocked(api.flows.schema).mockResolvedValue({});
	vi.mocked(api.system.actions).mockResolvedValue([]);
	vi.mocked(api.system.signals).mockResolvedValue([]);
	vi.mocked(api.system.harnessOptions).mockResolvedValue([]);
});

describe('a workshop’s flow at its old address', () => {
	it('waits to know who owns the workshop', () => {
		render(Page);
		expect(document.querySelector('[aria-busy="true"]')).toBeInTheDocument();
		expect(api.flows.getInWorkshop).not.toHaveBeenCalled();
		expect(goto).not.toHaveBeenCalled();
	});

	it('sends the owner to the flow in their library', () => {
		fleet.projects = [aProject({ id: 'p1' })];
		render(Page);
		expect(goto).toHaveBeenCalledWith('/flows/builder', { replaceState: true });
		expect(api.flows.getInWorkshop).not.toHaveBeenCalled();
	});

	it('shows a member the configured flow, read-only, with its stages', async () => {
		fleet.projects = [aViewerProject({ id: 'p1', name: 'shared' })];
		render(Page);
		expect(await screen.findByRole('button', { name: 'node build' })).toBeInTheDocument();
		expect(api.flows.getInWorkshop).toHaveBeenCalledWith('p1', 'builder');
		expect(goto).not.toHaveBeenCalled();
		expect(screen.getByRole('link', { name: 'Configurations' })).toHaveAttribute(
			'href',
			'/w/p1?tab=configurations'
		);
		expect(screen.getByRole('button', { name: 'Clone' })).toBeDisabled();
	});

	it('reads through a workshop not listed once the workshops are in', async () => {
		fleet.updatedAt = 1;
		render(Page);
		expect(await screen.findByRole('button', { name: 'node build' })).toBeInTheDocument();
		expect(api.flows.getInWorkshop).toHaveBeenCalledWith('p1', 'builder');
	});
});
