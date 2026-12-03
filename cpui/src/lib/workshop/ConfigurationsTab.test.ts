import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { Configuration, ConfigurationDefault, Flow, Project } from '$lib/domain';
import { toasts } from '$lib/ui/toast.svelte';
import { aConfiguration, aDefault, aViewerProject } from '$test/fixtures';
import { aFlow, aWorkshop } from '$test/fixtures/app.svelte';
import { deferred } from '$test/helpers';
import WithHeader from '$test/fixtures/WithHeader.svelte';
import ConfigurationsTab from './ConfigurationsTab.svelte';

vi.mock('$lib/api', () => ({
	api: {
		flows: { inWorkshop: vi.fn(), getInWorkshop: vi.fn() },
		configurations: {
			create: vi.fn(),
			update: vi.fn(),
			remove: vi.fn(),
			setDefault: vi.fn(),
			removeDefault: vi.fn()
		},
		projects: {
			harnesses: vi.fn(),
			harnessModels: vi.fn(),
			skillsets: vi.fn(),
			ticketStatuses: vi.fn()
		},
		system: { actions: vi.fn() }
	}
}));

const project = aWorkshop({ id: 'p1' });
const careful = aConfiguration({
	id: 'c1',
	name: 'Builder — careful review',
	description: 'Two reviewers, full verify',
	flowName: 'builder',
	skillsets: ['s1', 's2'],
	skillsetNames: ['go-backend', 'svelte-ui']
});
const fast = aConfiguration({
	id: 'c2',
	name: 'Fast builder',
	flowName: 'builder',
	skillsets: ['s1'],
	skillsetNames: ['go-backend']
});
const docs = aConfiguration({
	id: 'c3',
	name: 'Builder — docs',
	flowName: 'builder',
	problem: 'run_ref $verify is not a command of this workshop'
});
const reviewer = aConfiguration({
	id: 'c4',
	name: 'One-time reviewer',
	flowName: 'reviewer',
	operatesOn: 'merge_request',
	flowBuiltin: true
});
const defaults = [
	aDefault({ configurationId: 'c1', configurationName: careful.name }),
	aDefault({ type: 'fix', configurationId: 'c2', configurationName: fast.name }),
	aDefault({ type: 'hotfix', configurationId: 'c2', configurationName: fast.name }),
	aDefault({ kind: 'merge_request', configurationId: 'c4', configurationName: reviewer.name })
];

function setup(
	configurations: Configuration[] | null = [careful, fast, docs, reviewer],
	over: { defaults?: ConfigurationDefault[] | null; error?: string; project?: Project } = {}
) {
	const onreload = vi.fn();
	render(WithHeader, {
		props: {
			page: ConfigurationsTab,
			props: { project, configurations, defaults, error: '', onreload, ...over }
		}
	});
	return { onreload };
}
const group = (flow: string) => screen.getByRole('group', { name: flow });
// A configuration's row in its flow's group (the defaults name it too).
const row = (name: string) =>
	screen
		.getAllByText(name)
		.find((e) => e.closest('[role="group"]'))
		?.closest('.r') as HTMLElement;
const configure = () => screen.getAllByRole('button', { name: /Configure a flow/ })[0];

beforeEach(() => {
	vi.resetAllMocks();
	toasts.list = [];
	vi.mocked(api.flows.inWorkshop).mockResolvedValue([
		aFlow({ name: 'builder', operatesOn: 'ticket' }),
		aFlow({ name: 'reviewer', operatesOn: 'merge_request', builtin: true })
	]);
	vi.mocked(api.flows.getInWorkshop).mockImplementation(async (_p, name) =>
		aFlow({ name, parameters: [] })
	);
	vi.mocked(api.projects.harnesses).mockResolvedValue([]);
	vi.mocked(api.projects.skillsets).mockResolvedValue([]);
	vi.mocked(api.system.actions).mockResolvedValue([]);
});

describe('ConfigurationsTab, its states', () => {
	it('shows a skeleton while loading', () => {
		setup(null);
		expect(screen.queryByRole('heading', { name: 'Defaults' })).not.toBeInTheDocument();
		expect(screen.queryByText('No configurations')).not.toBeInTheDocument();
	});

	it('shows a failure to load, with retry', async () => {
		const { onreload } = setup(null, { error: '503 the store is unavailable' });
		expect(screen.getByText('Couldn’t load the configurations')).toBeInTheDocument();
		expect(screen.getByText('503 the store is unavailable')).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		expect(onreload).toHaveBeenCalledOnce();
	});

	it('nudges toward a first configuration when there is none, under the defaults', () => {
		setup([], { defaults: [] });
		expect(screen.getByRole('heading', { name: 'Defaults' })).toBeInTheDocument();
		expect(screen.getByText('No configurations')).toBeInTheDocument();
		expect(screen.getByText(/Make one, then make it a default/)).toBeInTheDocument();
		expect(screen.getAllByRole('button', { name: /Configure a flow/ })).toHaveLength(2);
	});

	it('groups the configurations by flow, each flow with its kind and whose it is', () => {
		setup();
		const builder = group('builder');
		expect(within(builder).getByRole('link', { name: 'builder' })).toHaveAttribute(
			'href',
			'/w/p1/flows/builder'
		);
		expect(within(builder).getByText('ticket')).toBeInTheDocument();
		expect(within(builder).getByText('yours')).toBeInTheDocument();
		expect(
			within(builder)
				.getAllByText(/^Builder|^Fast/)
				.map((e) => e.textContent)
		).toEqual(['Builder — careful review', 'Builder — docs', 'Fast builder']);

		const rev = group('reviewer');
		expect(within(rev).getByText('merge request')).toBeInTheDocument();
		expect(within(rev).getByText('built-in')).toBeInTheDocument();
	});

	it("names the owner's flows by the owner for a member", () => {
		setup([careful], { project: aWorkshop({ id: 'p1', ownerHandle: 'ada' }) });
		expect(within(group('builder')).getByText('ada’s')).toBeInTheDocument();
	});

	it('shows each row’s description, skillsets, what it is the default for, and its problem', () => {
		setup();
		const c = row('Builder — careful review');
		expect(within(c).getByText('Two reviewers, full verify')).toBeInTheDocument();
		expect(within(c).getByText('go-backend')).toBeInTheDocument();
		expect(within(c).getByText('svelte-ui')).toBeInTheDocument();
		expect(within(c).getByText('default · any ticket')).toBeInTheDocument();

		expect(
			within(row('Fast builder')).getByText('default · fix tickets, hotfix tickets')
		).toBeInTheDocument();
		expect(
			within(row('One-time reviewer')).getByText('default · merge requests')
		).toBeInTheDocument();

		const d = row('Builder — docs');
		expect(within(d).getByText('no skillsets')).toBeInTheDocument();
		expect(
			within(d).getByText('problem: run_ref $verify is not a command of this workshop')
		).toBeInTheDocument();
	});

	it('is read-only without project:author, its flows still linked', () => {
		setup([careful], { project: aViewerProject({ id: 'p1' }) });
		expect(configure()).toBeDisabled();
		for (const name of ['Edit', 'Duplicate', 'Delete…'])
			expect(screen.getByRole('button', { name })).toBeDisabled();
		expect(screen.getByRole('link', { name: 'builder' })).toHaveAttribute(
			'href',
			'/w/p1/flows/builder'
		);
	});
});

describe('ConfigurationsTab, configuring a flow', () => {
	it('picks one of the flows read through the workshop, then opens the sheet on it', async () => {
		setup();
		await userEvent.click(configure());
		const picker = await screen.findByRole('dialog', { name: 'Configure a flow' });
		expect(api.flows.inWorkshop).toHaveBeenCalledWith('p1');
		await userEvent.click(await within(picker).findByRole('button', { name: /reviewer/ }));

		expect(await screen.findByRole('dialog', { name: 'Configure reviewer' })).toBeInTheDocument();
		expect(screen.queryByRole('dialog', { name: 'Configure a flow' })).not.toBeInTheDocument();
		expect(screen.getByLabelText('Name')).toHaveValue('');
	});

	it('shows the flows loading, then a failure with retry', async () => {
		const held = deferred<Flow[]>();
		vi.mocked(api.flows.inWorkshop).mockReturnValueOnce(held.promise);
		setup();
		await userEvent.click(configure());
		const picker = await screen.findByRole('dialog', { name: 'Configure a flow' });
		expect(within(picker).queryByRole('button', { name: /builder/ })).not.toBeInTheDocument();
		held.reject(new Error('down'));
		expect(await within(picker).findByText('down')).toBeInTheDocument();

		await userEvent.click(within(picker).getByRole('button', { name: /Retry/ }));
		expect(await within(picker).findByRole('button', { name: /builder/ })).toBeInTheDocument();
	});

	it('says when there is no flow to configure', async () => {
		vi.mocked(api.flows.inWorkshop).mockResolvedValue([]);
		setup([]);
		await userEvent.click(configure());
		expect(await screen.findByText('There is no flow to configure.')).toBeInTheDocument();
	});

	it('saves a new configuration, says so and reads the list again', async () => {
		vi.mocked(api.configurations.create).mockResolvedValue(aConfiguration({ name: 'Nightly' }));
		const { onreload } = setup();
		await userEvent.click(configure());
		await userEvent.click(await screen.findByRole('button', { name: /builder/ }));
		await screen.findByRole('dialog', { name: 'Configure builder' });
		await userEvent.type(screen.getByLabelText('Name'), 'Nightly');
		await waitFor(() => expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled());
		await userEvent.click(screen.getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(onreload).toHaveBeenCalledOnce());
		expect(toasts.list.at(-1)?.text).toBe('Configuration Nightly saved');
		expect(screen.queryByRole('dialog', { name: 'Configure builder' })).not.toBeInTheDocument();
	});

	it('edits a row in the sheet, from its values', async () => {
		setup();
		await userEvent.click(within(row('Fast builder')).getByRole('button', { name: 'Edit' }));
		await screen.findByRole('dialog', { name: 'Configure builder' });
		expect(screen.getByLabelText('Name')).toHaveValue('Fast builder');
	});

	it('duplicates a row under a new name, numbered past the names taken', async () => {
		const copy = aConfiguration({ id: 'c9', name: 'Fast builder copy' });
		setup([careful, fast, copy]);
		await userEvent.click(within(row('Fast builder')).getByRole('button', { name: 'Duplicate' }));
		await screen.findByRole('dialog', { name: 'Configure builder' });
		expect(screen.getByLabelText('Name')).toHaveValue('Fast builder copy 2');
	});
});

describe('ConfigurationsTab, deleting', () => {
	const ask = async (name: string) => {
		await userEvent.click(within(row(name)).getByRole('button', { name: 'Delete…' }));
		return screen.findByRole('dialog', { name: `Delete “${name}”?` });
	};

	it('says which defaults go with it, deletes, and reads the list again', async () => {
		vi.mocked(api.configurations.remove).mockResolvedValue(undefined);
		const { onreload } = setup();
		const dialog = await ask('Fast builder');
		expect(
			within(dialog).getByText(
				'It is the default for fix tickets, hotfix tickets; those defaults go with it.'
			)
		).toBeInTheDocument();
		expect(within(dialog).getByText(/Runs keep its id and name/)).toBeInTheDocument();

		await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));
		expect(api.configurations.remove).toHaveBeenCalledWith('p1', 'c2');
		await waitFor(() => expect(onreload).toHaveBeenCalledOnce());
		expect(toasts.list.at(-1)?.text).toBe('Configuration Fast builder deleted');
		expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
	});

	it('says nothing of defaults for one that is no default', async () => {
		setup();
		const dialog = await ask('Builder — docs');
		expect(within(dialog).queryByText(/It is the default/)).not.toBeInTheDocument();
	});

	it('shows the refusal while an automation names it, and stays open', async () => {
		vi.mocked(api.configurations.remove).mockRejectedValue(
			new Error('automations name it: Nightly fixes, Triage bot')
		);
		const { onreload } = setup();
		const dialog = await ask('Fast builder');
		await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));

		expect(await within(dialog).findByRole('alert')).toHaveTextContent(
			'automations name it: Nightly fixes, Triage bot'
		);
		expect(onreload).not.toHaveBeenCalled();
		expect(within(dialog).getByRole('button', { name: 'Delete' })).toBeEnabled();
	});

	it('cancels', async () => {
		setup();
		const dialog = await ask('Fast builder');
		await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
		expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
		expect(api.configurations.remove).not.toHaveBeenCalled();
	});
});
