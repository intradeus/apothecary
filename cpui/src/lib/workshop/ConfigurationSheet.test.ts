import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { ActionSpec, Configuration, Flow, ParamDecl, TrackerStatus } from '$lib/domain';
import { aFlow, aWorkshop } from '$test/fixtures/app.svelte';
import { aConfiguration, aViewerProject, PROJECT_ACTIONS } from '$test/fixtures';
import { deferred } from '$test/helpers';
import ConfigurationSheet from './ConfigurationSheet.svelte';

vi.mock('$lib/api', () => ({
	api: {
		flows: { getInWorkshop: vi.fn() },
		configurations: { create: vi.fn(), update: vi.fn() },
		projects: {
			ticketStatuses: vi.fn(),
			harnesses: vi.fn(),
			harnessModels: vi.fn(),
			skillsets: vi.fn()
		},
		system: { actions: vi.fn() }
	}
}));

const decl = (over: Partial<ParamDecl> & { name: string }) =>
	({ type: 'string', default: '', known: false, ...over }) as ParamDecl;
const project = aWorkshop({ id: 'p1', ticketSourceId: 'src1' });
const flow = (parameters: ParamDecl[] = [decl({ name: 'branch', default: 'main' })]): Flow =>
	aFlow({ name: 'builder', parameters });

function setup(
	over: {
		project?: typeof project;
		configuration?: Configuration;
		copy?: string;
	} = {}
) {
	const onclose = vi.fn();
	const onsaved = vi.fn();
	render(ConfigurationSheet, { project, flowName: 'builder', onclose, onsaved, ...over });
	return { onclose, onsaved };
}
const save = () => screen.getByRole('button', { name: 'Save' });
const ready = () => screen.findByRole('heading', { name: 'Engine parameters' });
const branch = () => screen.getByLabelText(/^branch/);

beforeEach(() => {
	vi.resetAllMocks();
	vi.mocked(api.flows.getInWorkshop).mockResolvedValue(flow());
	vi.mocked(api.projects.harnesses).mockResolvedValue([]);
	vi.mocked(api.projects.skillsets).mockResolvedValue([
		{ id: 's1', name: 'go-backend', description: '' },
		{ id: 's2', name: 'svelte-ui', description: '' }
	]);
	vi.mocked(api.system.actions).mockResolvedValue([]);
});

describe('ConfigurationSheet', () => {
	it('reads the flow through the workshop and titles itself by it', async () => {
		setup();
		expect(screen.getByRole('dialog', { name: 'Configure builder' })).toBeInTheDocument();
		await ready();
		expect(api.flows.getInWorkshop).toHaveBeenCalledWith('p1', 'builder');
	});

	it('holds Save while loading and while the name is empty', async () => {
		const load = deferred<Flow>();
		vi.mocked(api.flows.getInWorkshop).mockReturnValue(load.promise);
		setup();
		await userEvent.type(screen.getByLabelText('Name'), 'Fast');
		expect(save()).toBeDisabled();
		load.resolve(flow());
		await waitFor(() => expect(save()).toBeEnabled());
		await userEvent.clear(screen.getByLabelText('Name'));
		expect(save()).toBeDisabled();
	});

	it('creates a configuration from the name, description, values and skillsets', async () => {
		const saved = aConfiguration({ id: 'c9', name: 'Fast builder' });
		vi.mocked(api.configurations.create).mockResolvedValue(saved);
		const { onsaved } = setup();
		await ready();
		await userEvent.type(screen.getByLabelText('Name'), ' Fast builder ');
		await userEvent.type(screen.getByLabelText('Description'), 'One reviewer');
		await userEvent.type(branch(), 'dev');
		await userEvent.click(await screen.findByRole('checkbox', { name: 'svelte-ui' }));
		await userEvent.click(save());

		expect(api.configurations.create).toHaveBeenCalledWith('p1', {
			name: 'Fast builder',
			description: 'One reviewer',
			flowName: 'builder',
			params: { branch: 'dev' },
			skillsets: ['s2']
		});
		expect(api.configurations.update).not.toHaveBeenCalled();
		expect(onsaved).toHaveBeenCalledWith(saved);
	});

	it('edits one: starts from its values, warns of what the flow dropped, leaves empties out', async () => {
		const c = aConfiguration({
			id: 'c1',
			name: 'Build',
			description: 'Full',
			params: { branch: 'dev', zeta: '1', alpha: '2' },
			skillsets: ['s1', 'gone'],
			skillsetNames: ['go-backend', 'old-set']
		});
		vi.mocked(api.configurations.update).mockResolvedValue(c);
		const { onsaved } = setup({ configuration: c });
		await ready();

		expect(screen.getByLabelText('Name')).toHaveValue('Build');
		expect(screen.getByLabelText('Description')).toHaveValue('Full');
		expect(branch()).toHaveValue('dev');
		expect(
			screen.getByText('No longer declared by the flow, dropped on save: alpha, zeta')
		).toBeInTheDocument();
		expect(await screen.findByRole('checkbox', { name: /old-set/ })).toBeChecked();

		await userEvent.clear(branch());
		await userEvent.click(save());
		expect(api.configurations.update).toHaveBeenCalledWith('p1', 'c1', {
			name: 'Build',
			description: 'Full',
			flowName: 'builder',
			params: {},
			skillsets: ['s1', 'gone']
		});
		expect(onsaved).toHaveBeenCalledWith(c);
	});

	it('duplicates one: its values under the new name, saved as a new configuration', async () => {
		const c = aConfiguration({ id: 'c1', name: 'Build', params: { branch: 'dev' } });
		vi.mocked(api.configurations.create).mockResolvedValue(c);
		setup({ configuration: c, copy: 'Build copy' });
		await ready();
		expect(screen.getByLabelText('Name')).toHaveValue('Build copy');
		await userEvent.click(save());
		expect(api.configurations.create).toHaveBeenCalledWith(
			'p1',
			expect.objectContaining({ name: 'Build copy', params: { branch: 'dev' } })
		);
		expect(api.configurations.update).not.toHaveBeenCalled();
	});

	it('shows the save refusal inline and stays', async () => {
		vi.mocked(api.configurations.create).mockRejectedValue(
			new Error('parameter reviewer_model is unbound (the flow gives it no default)')
		);
		const { onsaved, onclose } = setup();
		await ready();
		await userEvent.type(screen.getByLabelText('Name'), 'Fast');
		await userEvent.click(save());

		expect(await screen.findByRole('alert')).toHaveTextContent(
			'parameter reviewer_model is unbound'
		);
		expect(onsaved).not.toHaveBeenCalled();
		expect(onclose).not.toHaveBeenCalled();
		expect(save()).toBeEnabled();
	});

	it('cannot save without project:author', async () => {
		setup({ project: aViewerProject({ id: 'p1' }) });
		await ready();
		await userEvent.type(screen.getByLabelText('Name'), 'Fast');
		expect(save()).toBeDisabled();
		expect(save()).toHaveAttribute('title', 'Your role in this workshop does not allow this');
	});

	it('shows a failure to read the flow, and cannot save', async () => {
		vi.mocked(api.flows.getInWorkshop).mockRejectedValue(new Error('no such flow'));
		setup();
		expect(await screen.findByText('no such flow')).toBeInTheDocument();
		await userEvent.type(screen.getByLabelText('Name'), 'Fast');
		expect(save()).toBeDisabled();
	});

	it('says when the flow has no parameters of its own', async () => {
		vi.mocked(api.flows.getInWorkshop).mockResolvedValue(flow([]));
		setup();
		expect(
			await screen.findByText('This flow declares no parameters of its own.')
		).toBeInTheDocument();
	});

	it('cancels', async () => {
		const { onclose } = setup();
		await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		expect(onclose).toHaveBeenCalledOnce();
	});

	describe('secrets', () => {
		const reading = () =>
			({
				...flow(),
				yaml: 'name: builder\nmcp:\n  - name: gh\n    env: { A: "${secrets.GITHUB_TOKEN}", B: "${secrets.SENTRY_DSN}", C: "${secrets.GITHUB_TOKEN}" }\n'
			}) as Flow;

		it('lists the secrets the flow reads, once each', async () => {
			vi.mocked(api.flows.getInWorkshop).mockResolvedValue(reading());
			setup();
			expect(
				await screen.findByRole('heading', { name: 'Secrets this flow reads' })
			).toBeInTheDocument();
			expect(screen.getAllByText('GITHUB_TOKEN')).toHaveLength(1);
			expect(screen.getByText('SENTRY_DSN')).toBeInTheDocument();
			expect(screen.queryByText(/needs the secrets permission/)).not.toBeInTheDocument();
		});

		it('says saving needs the secrets permission, and holds Save, for one without it', async () => {
			vi.mocked(api.flows.getInWorkshop).mockResolvedValue(reading());
			const author = aWorkshop({
				id: 'p1',
				access: {
					role: 'maintainer',
					actions: PROJECT_ACTIONS.filter((a) => a !== 'project:secrets')
				}
			});
			setup({ project: author });
			expect(
				await screen.findByText(
					'This flow reads workshop secrets. Saving its configuration needs the secrets permission on this workshop.'
				)
			).toBeInTheDocument();
			await userEvent.type(screen.getByLabelText('Name'), 'Fast');
			expect(save()).toBeDisabled();
		});

		it('shows no secrets section for a flow that reads none', async () => {
			setup();
			await ready();
			expect(screen.queryByRole('heading', { name: 'Secrets this flow reads' })).toBeNull();
		});
	});

	describe("the workshop's harnesses", () => {
		const modelFlow = () =>
			flow([
				decl({ name: 'harness', known: true, role: 'harness' }),
				decl({ name: 'model', known: true, role: 'model', harness: '$harness' })
			]);

		it("offers the workshop's harnesses and suggests their models through it, once per kind", async () => {
			vi.mocked(api.projects.harnesses).mockResolvedValue([
				{ id: 'h1', kind: 'claude', name: 'Claude' },
				{ id: 'h2', kind: 'codex', name: 'Other' }
			]);
			vi.mocked(api.projects.harnessModels).mockResolvedValue([]);
			vi.mocked(api.flows.getInWorkshop).mockResolvedValue(modelFlow());
			setup({ configuration: aConfiguration({ params: { harness: 'claude' } }) });
			await ready();
			await waitFor(() => expect(api.projects.harnessModels).toHaveBeenCalledWith('p1', 'h1'));
			expect(api.projects.harnessModels).toHaveBeenCalledOnce();
			expect(api.projects.harnesses).toHaveBeenCalledWith('p1');
		});

		it('still works when the harnesses cannot be listed', async () => {
			vi.mocked(api.projects.harnesses).mockRejectedValue(new Error('down'));
			setup();
			await ready();
			expect(screen.queryByText('down')).not.toBeInTheDocument();
		});

		it('leaves a model free text when its harness cannot list', async () => {
			vi.mocked(api.projects.harnesses).mockResolvedValue([
				{ id: 'h1', kind: 'claude', name: 'Claude' }
			]);
			vi.mocked(api.projects.harnessModels).mockRejectedValue(new Error('down'));
			vi.mocked(api.flows.getInWorkshop).mockResolvedValue(modelFlow());
			setup({ configuration: aConfiguration({ params: { harness: 'claude' } }) });
			await ready();
			await waitFor(() => expect(api.projects.harnessModels).toHaveBeenCalled());
			expect(screen.queryByText('down')).not.toBeInTheDocument();
		});
	});

	describe('a parameter read as a tracker status', () => {
		const transition = {
			slug: 'ticket_transition',
			title: 'Move the ticket',
			single: false,
			remote: true,
			inputs: [],
			outputs: [],
			settings: [{ name: 'to', kind: 'text', required: true, unbound: true }]
		} as ActionSpec;
		const status = (name: string, position: number) =>
			({
				id: name,
				integrationId: 'src1',
				remoteId: name,
				name,
				position,
				isDone: false
			}) as TrackerStatus;
		const reading = (): Flow => ({
			...flow([decl({ name: 'done_status', required: true })]),
			yaml: 'name: builder\nmain:\n  - id: close\n    type: action\n    action: ticket_transition\n    with: { to: $done_status }\n'
		});

		it("suggests the workshop source's statuses in order", async () => {
			vi.mocked(api.system.actions).mockResolvedValue([transition]);
			vi.mocked(api.projects.ticketStatuses).mockResolvedValue({
				statuses: [status('Done', 1), status('To Do', 0)],
				readOnly: true
			});
			vi.mocked(api.flows.getInWorkshop).mockResolvedValue(reading());
			setup();
			await ready();
			await waitFor(() =>
				expect(
					[...document.querySelectorAll('#cs-done_status-list option')].map((o) =>
						o.getAttribute('value')
					)
				).toEqual(['To Do', 'Done'])
			);
			expect(api.projects.ticketStatuses).toHaveBeenCalledWith('p1');
		});

		it('asks for no statuses when no parameter reads one', async () => {
			vi.mocked(api.system.actions).mockResolvedValue([transition]);
			setup();
			await ready();
			await waitFor(() => expect(api.system.actions).toHaveBeenCalled());
			expect(api.projects.ticketStatuses).not.toHaveBeenCalled();
		});

		it('stays plain text when the statuses cannot be read', async () => {
			vi.mocked(api.system.actions).mockResolvedValue([transition]);
			vi.mocked(api.projects.ticketStatuses).mockRejectedValue(new Error('rate limited'));
			vi.mocked(api.flows.getInWorkshop).mockResolvedValue(reading());
			setup();
			await ready();
			await waitFor(() => expect(api.projects.ticketStatuses).toHaveBeenCalled());
			expect(screen.queryByText('rate limited')).not.toBeInTheDocument();
		});
	});
});
