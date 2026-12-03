import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { createRawSnippet } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import type { Configuration, SkillsetRef } from '$lib/domain';
import { confirmWithCheck } from '$lib/ui/confirm.svelte';
import { toasts } from '$lib/ui/toast.svelte';
import { aFlow, aWorkshop, bindable } from '$test/fixtures/app.svelte';
import {
	aConfiguration,
	aDefault,
	anOperatorProject,
	aRun,
	aViewerProject,
	PROJECT_ACTIONS
} from '$test/fixtures';
import { anOpenMr, aParam } from '$test/fixtures/run-components';
import { deferred } from '$test/helpers';
import StartRunPanel from './StartRunPanel.svelte';

vi.mock('$lib/api', () => ({
	api: {
		runs: { abort: vi.fn() },
		configurations: { list: vi.fn(), defaults: vi.fn(), create: vi.fn() },
		flows: { inWorkshop: vi.fn(), getInWorkshop: vi.fn() },
		projects: { harnesses: vi.fn(), harnessModels: vi.fn(), mergeRequests: vi.fn() },
		skillsets: { list: vi.fn(), versions: vi.fn() }
	}
}));
vi.mock('$lib/ui/confirm.svelte', () => ({ confirmWithCheck: vi.fn() }));

const builder = aFlow({ name: 'builder', parameters: [aParam({ name: 'verify' })] });
const reviewerFlow = aFlow({ name: 'reviewer', operatesOn: 'merge_request' });
const careful = aConfiguration({ id: 'c-careful', name: 'Builder — careful review' });
const fast = aConfiguration({
	id: 'c-fast',
	name: 'Fast builder',
	params: { verify: 'test-unit' },
	skillsets: ['o1'],
	skillsetNames: ['go-backend']
});
const docs = aConfiguration({
	id: 'c-docs',
	name: 'Builder — docs',
	problem: 'run_ref $verify is not a command of this workshop'
});
const reviewer = aConfiguration({
	id: 'c-review',
	name: 'One-time reviewer',
	flowName: 'reviewer',
	operatesOn: 'merge_request'
});
const snippet = (text: string) => createRawSnippet(() => ({ render: () => `<p>${text}</p>` }));

function setup(over: Record<string, unknown> = {}) {
	const props = bindable({
		projectId: 'p1',
		kind: 'ticket' as 'ticket' | 'merge_request',
		changeType: 'fix',
		configuration: '',
		flow: '',
		params: {} as Record<string, string>,
		skillsets: undefined as SkillsetRef[] | undefined,
		mr: 0,
		busyRun: '',
		busyText: (id: string) => `run ${id} is in the way`,
		starting: false,
		onstart: vi.fn(),
		onerror: vi.fn(),
		idPrefix: 'x',
		...over
	});
	render(StartRunPanel, { props });
	return props;
}
const start = () => screen.getByRole('button', { name: /Start run|Starting…/ });
const picker = () => screen.getByRole('combobox', { name: 'Configuration' });
const opened = () => vi.waitFor(() => expect(picker()).toBeEnabled());
const details = (summary: string) => screen.getByText(summary).closest('details')!;
async function choose(option: RegExp) {
	await userEvent.click(picker());
	await userEvent.click(screen.getByRole('option', { name: option }));
}
const maintainer = () =>
	aViewerProject({
		id: 'p1',
		access: {
			role: 'maintainer',
			actions: PROJECT_ACTIONS.filter((a) => a !== 'project:members' && a !== 'project:delete')
		}
	});

beforeEach(() => {
	vi.resetAllMocks();
	fleet.projects = [aWorkshop({ id: 'p1' })];
	vi.mocked(api.configurations.list).mockResolvedValue([careful, fast, docs, reviewer]);
	vi.mocked(api.configurations.defaults).mockResolvedValue([
		aDefault({ kind: 'ticket', type: '', configurationId: careful.id }),
		aDefault({ kind: 'ticket', type: 'fix', configurationId: fast.id }),
		aDefault({ kind: 'merge_request', type: '', configurationId: reviewer.id })
	]);
	vi.mocked(api.flows.inWorkshop).mockResolvedValue([builder, reviewerFlow]);
	vi.mocked(api.flows.getInWorkshop).mockImplementation(async (_, name) =>
		name === 'reviewer' ? reviewerFlow : builder
	);
	vi.mocked(api.projects.harnesses).mockResolvedValue([]);
	vi.mocked(api.projects.mergeRequests).mockResolvedValue([]);
	vi.mocked(api.skillsets.list).mockResolvedValue([]);
	vi.mocked(api.skillsets.versions).mockResolvedValue([]);
});
afterEach(() => {
	fleet.projects = [];
	fleet.runs = [];
	toasts.list = [];
});

describe('StartRunPanel', () => {
	describe('opened on the item’s default', () => {
		it('picks its type’s configuration, and starts in one click', async () => {
			const props = setup();
			await opened();
			expect(picker()).toHaveTextContent('Fast builder');
			await waitFor(() => expect(start()).toBeEnabled());

			await userEvent.click(start());

			expect(props.onstart).toHaveBeenCalledOnce();
			expect(props.configuration).toBe(fast.id);
			expect(props.params).toEqual({});
			expect(props.skillsets).toBeUndefined();
		});

		it('keeps Customize closed, over the configuration’s values and skillsets', async () => {
			setup();
			expect(await screen.findByText('configuration: test-unit')).toBeInTheDocument();
			expect(details('Customize')).not.toHaveAttribute('open');
			expect(screen.getByRole('checkbox', { name: /go-backend/ })).toBeChecked();
		});

		it('holds Start until the configurations are in', () => {
			vi.mocked(api.configurations.list).mockReturnValue(deferred<Configuration[]>().promise);
			setup();
			expect(start()).toBeDisabled();
		});
	});

	it('customized: counts the changes, and binds them out', async () => {
		const props = setup();
		await userEvent.type(await screen.findByLabelText(/^verify/), 'test-all');
		await userEvent.click(screen.getByRole('checkbox', { name: /go-backend/ }));

		expect(screen.getByText('2 changes')).toBeInTheDocument();
		expect(props.params).toEqual({ verify: 'test-all' });
		expect(props.skillsets).toEqual([]);
	});

	it('a configuration with a problem: says so, and opens Customize', async () => {
		setup();
		await opened();
		await choose(/Builder — docs/);

		expect(screen.getByRole('alert')).toHaveTextContent(
			'This configuration has a problem: run_ref $verify is not a command of this workshop.'
		);
		await waitFor(() => expect(details('Customize')).toHaveAttribute('open'));
	});

	describe('no configuration', () => {
		it('opens Customize on a flow picker with no empty entry', async () => {
			const props = setup();
			await opened();
			await choose(/No configuration/);

			await waitFor(() => expect(details('Customize')).toHaveAttribute('open'));
			const flow = screen.getByRole('combobox', { name: 'Flow' });
			await vi.waitFor(() => expect(flow).toHaveTextContent('builder'));
			expect(props.flow).toBe('builder');
			expect(
				await screen.findByText('Starts on the flow’s own defaults, with your skillsets.')
			).toBeInTheDocument();
			expect(start()).toBeEnabled();
		});

		it('offers no flow that starts on nothing beside a ticket', async () => {
			vi.mocked(api.flows.inWorkshop).mockResolvedValue([
				builder,
				aFlow({ name: 'workspace', operatesOn: 'nothing' })
			]);
			setup();
			await opened();
			await choose(/No configuration/);
			await userEvent.click(screen.getByRole('combobox', { name: 'Flow' }));
			expect(screen.queryByRole('option', { name: 'workspace' })).not.toBeInTheDocument();
		});

		it('no configurations yet: says so, and starts on a flow by hand', async () => {
			vi.mocked(api.configurations.list).mockResolvedValue([]);
			vi.mocked(api.configurations.defaults).mockResolvedValue([]);
			setup();
			expect(
				await screen.findByText(/This workshop has no configuration for tickets yet/)
			).toBeInTheDocument();
			expect(await screen.findByRole('combobox', { name: 'Flow' })).toBeInTheDocument();
		});

		it('holds Start while no flow is there to pick', async () => {
			vi.mocked(api.configurations.list).mockResolvedValue([]);
			vi.mocked(api.flows.inWorkshop).mockResolvedValue([]);
			setup();
			await screen.findByRole('combobox', { name: 'Flow' });
			await waitFor(() => expect(start()).toBeDisabled());
		});
	});

	describe('the kinds offered', () => {
		it('beside a ticket: its configurations and the merge request ones', async () => {
			setup();
			await opened();
			await userEvent.click(picker());
			expect(screen.getByRole('option', { name: /One-time reviewer/ })).toBeInTheDocument();
			expect(screen.getByRole('option', { name: /Fast builder/ })).toBeInTheDocument();
		});

		it('on a merge request: only those that start on one, opened on its default', async () => {
			setup({ kind: 'merge_request', changeType: '' });
			await opened();
			expect(picker()).toHaveTextContent('One-time reviewer');
			await userEvent.click(picker());
			expect(screen.queryByRole('option', { name: /Fast builder/ })).not.toBeInTheDocument();
		});

		it('asks no merge request on a merge request’s own page', async () => {
			setup({ kind: 'merge_request' });
			await opened();
			await waitFor(() => expect(start()).toBeEnabled());
			expect(api.projects.mergeRequests).not.toHaveBeenCalled();
		});
	});

	it('a merge request configuration beside a ticket: none preselected, Start held until one is', async () => {
		vi.mocked(api.projects.mergeRequests).mockResolvedValue([
			{ mr: anOpenMr({ iid: 20 }), runs: 0 }
		]);
		const props = setup();
		await opened();
		await choose(/One-time reviewer/);

		const mr = await screen.findByRole('combobox', { name: 'Merge request' });
		expect(mr).toHaveTextContent('Pick a merge request');
		expect(start()).toBeDisabled();

		await userEvent.click(mr);
		await userEvent.click(screen.getByRole('option', { name: /!20/ }));
		expect(props.mr).toBe(20);
		await waitFor(() => expect(start()).toBeEnabled());
	});

	describe('This run', () => {
		it('holds the item’s own fields, closed', async () => {
			setup({ thisRun: snippet('source branch here') });
			expect(screen.getByText('source branch here')).toBeInTheDocument();
			expect(details('This run')).not.toHaveAttribute('open');
			expect(screen.queryByText(/\d+ files?$/)).not.toBeInTheDocument();
		});

		it('counts the files given to the run', () => {
			setup({ thisRun: snippet('files'), thisRunCount: 2 });
			expect(within(details('This run')).getByText('2 files')).toBeInTheDocument();
		});

		it('opens when clicked', async () => {
			setup({ thisRun: snippet('files') });
			await userEvent.click(screen.getByText('This run'));
			expect(details('This run')).toHaveAttribute('open');
		});

		it('is not there without fields of the item’s own', () => {
			setup();
			expect(screen.queryByText('This run')).not.toBeInTheDocument();
		});
	});

	describe('Save as a configuration…', () => {
		it('is offered to those who may author the workshop', async () => {
			setup();
			expect(
				await screen.findByRole('button', { name: 'Save as a configuration…' })
			).toBeInTheDocument();
		});

		it('is not offered to an operator', async () => {
			fleet.projects = [anOperatorProject({ id: 'p1' })];
			setup();
			await screen.findByText('configuration: test-unit');
			expect(
				screen.queryByRole('button', { name: 'Save as a configuration…' })
			).not.toBeInTheDocument();
		});

		it('keeps the configuration’s values with this start’s over them, then starts on it', async () => {
			const made = aConfiguration({ id: 'c-new', name: 'All tests' });
			vi.mocked(api.configurations.create).mockResolvedValue(made);
			const props = setup();
			await userEvent.type(await screen.findByLabelText(/^verify/), 'test-all');
			await userEvent.click(screen.getByRole('button', { name: 'Save as a configuration…' }));
			await userEvent.type(screen.getByLabelText('Name'), 'All tests');
			await userEvent.click(screen.getByRole('button', { name: 'Save' }));

			expect(api.configurations.create).toHaveBeenCalledExactlyOnceWith('p1', {
				name: 'All tests',
				description: '',
				flowName: 'builder',
				params: { verify: 'test-all' },
				skillsets: ['o1']
			});
			await vi.waitFor(() => expect(props.configuration).toBe('c-new'));
			expect(props.params).toEqual({});
			expect(picker()).toHaveTextContent('All tests');
			expect(toasts.list.map((t) => t.text)).toContain('Configuration All tests saved');
		});

		it('drops a stored value for a parameter its flow no longer declares', async () => {
			vi.mocked(api.configurations.list).mockResolvedValue([
				careful,
				aConfiguration({ ...fast, params: { verify: 'test-unit', depth: '3' } }),
				docs,
				reviewer
			]);
			vi.mocked(api.configurations.create).mockResolvedValue(
				aConfiguration({ id: 'c-new', name: 'Shallow' })
			);
			setup();
			await screen.findByLabelText(/^verify/);
			await userEvent.click(screen.getByRole('button', { name: 'Save as a configuration…' }));
			await userEvent.type(screen.getByLabelText('Name'), 'Shallow');
			await userEvent.click(screen.getByRole('button', { name: 'Save' }));

			expect(api.configurations.create).toHaveBeenCalledExactlyOnceWith('p1', {
				name: 'Shallow',
				description: '',
				flowName: 'builder',
				params: { verify: 'test-unit' },
				skillsets: ['o1']
			});
		});

		it('refuses the starter’s own skillsets when the starter is not the owner', async () => {
			fleet.projects = [maintainer()];
			vi.mocked(api.skillsets.list).mockResolvedValue([
				{ id: 'm1', name: 'my-debug-tricks', description: '', headSeq: 4, skillIds: [] } as never
			]);
			setup();
			await userEvent.click(await screen.findByRole('checkbox', { name: /my-debug-tricks/ }));
			await userEvent.click(screen.getByRole('button', { name: 'Save as a configuration…' }));
			await userEvent.type(screen.getByLabelText('Name'), 'Mine');

			expect(
				within(screen.getByRole('dialog')).getByText(/untick the one of yours/)
			).toBeInTheDocument();
			expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
		});

		it('takes the owner’s own skillsets: they are the owner’s', async () => {
			vi.mocked(api.skillsets.list).mockResolvedValue([
				{ id: 'm1', name: 'my-debug-tricks', description: '', headSeq: 4, skillIds: [] } as never
			]);
			setup();
			await userEvent.click(await screen.findByRole('checkbox', { name: /my-debug-tricks/ }));
			await userEvent.click(screen.getByRole('button', { name: 'Save as a configuration…' }));
			await userEvent.type(screen.getByLabelText('Name'), 'Mine');
			expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled();
		});
	});

	it('starting…: says so, held busy', async () => {
		setup({ starting: true });
		expect(start()).toHaveTextContent('Starting…');
		expect(start()).toHaveAttribute('aria-busy', 'true');
	});

	it('holds Start while disabled', async () => {
		setup({ disabled: true });
		await opened();
		expect(start()).toBeDisabled();
	});

	it('holds Start where the role may not start a run (run:operate)', () => {
		fleet.projects = [aViewerProject({ id: 'p1' })];
		setup();
		expect(start()).toBeDisabled();
		expect(start()).toHaveAttribute('title', 'Your role in this workshop does not allow this');
	});

	it('puts the item’s own fields first', () => {
		setup({ before: snippet('direction') });
		expect(screen.getByText('direction')).toBeInTheDocument();
	});

	describe('a run in the way', () => {
		const busy = '01BUSY0000000000000000WXYZ';

		it('names it and links it', () => {
			setup({ busyRun: busy });
			expect(screen.getByText(/is in the way/)).toHaveTextContent(/^run \S+ is in the way$/);
			expect(screen.getByRole('link', { name: /Open run/ })).toHaveAttribute(
				'href',
				`/runs/${busy}`
			);
		});

		// Unchecked, the run is only abandoned: its workspace stays. Checked, it
		// is archived too: its workspace is destroyed. Each body says which,
		// naming the workspace when the run is listed.
		it('asks with the archive checked, each body naming what becomes of the workspace', async () => {
			fleet.runs = [aRun({ id: busy, projectId: 'p1', envId: 'env-9' })];
			vi.mocked(confirmWithCheck).mockResolvedValue({ ok: false, checked: true });
			setup({ busyRun: busy });
			await userEvent.click(screen.getByRole('button', { name: 'Abort run' }));
			const { body, check } = vi.mocked(confirmWithCheck).mock.calls[0][0];
			expect(check).toMatchObject({
				label: 'Also archive the run and destroy its workspace',
				checked: true
			});
			expect(body).toContain('retry');
			expect(body).toContain('<span class="mono">env-9</span> stays up');
			expect(check.body).toContain('<span class="mono">env-9</span> is <b>destroyed</b>');
		});

		// A listed run with no workspace id may be provisioning one: neither
		// body may promise there is none.
		it.each([
			['a listed run being provisioned', true],
			['a run not listed', false]
		])('says what becomes of any workspace for %s', async (_, listed) => {
			if (listed) fleet.runs = [aRun({ id: busy, projectId: 'p1', state: 'provisioning' })];
			vi.mocked(confirmWithCheck).mockResolvedValue({ ok: false, checked: true });
			setup({ busyRun: busy });
			await userEvent.click(screen.getByRole('button', { name: 'Abort run' }));
			const { body, check } = vi.mocked(confirmWithCheck).mock.calls[0][0];
			expect(body).toContain('Any workspace it has stays up');
			expect(check.body).toContain('Any workspace it has is <b>destroyed</b>');
			expect(`${body} ${check.body}`).not.toMatch(/no workspace/i);
		});

		it.each([true, false])(
			'stops it once confirmed, archiving it: %s, and clears the alert',
			async (archive) => {
				vi.mocked(confirmWithCheck).mockResolvedValue({ ok: true, checked: archive });
				vi.mocked(api.runs.abort).mockResolvedValue(undefined as never);
				const props = setup({ busyRun: busy });
				await userEvent.click(screen.getByRole('button', { name: 'Abort run' }));
				expect(api.runs.abort).toHaveBeenCalledExactlyOnceWith(busy, { archive });
				await waitFor(() => expect(props.busyRun).toBe(''));
			}
		);

		it('leaves it when the stop is not confirmed', async () => {
			vi.mocked(confirmWithCheck).mockResolvedValue({ ok: false, checked: true });
			setup({ busyRun: busy });
			await userEvent.click(screen.getByRole('button', { name: 'Abort run' }));
			expect(api.runs.abort).not.toHaveBeenCalled();
		});

		it('holds the stop where the run’s workshop does not allow it (run:operate)', () => {
			fleet.projects = [aWorkshop({ id: 'p1' }), aViewerProject({ id: 'p2' })];
			fleet.runs = [aRun({ id: busy, projectId: 'p2' })];
			setup({ busyRun: busy });
			const stop = screen.getByRole('button', { name: 'Abort run' });
			expect(stop).toBeDisabled();
			expect(stop).toHaveAttribute('title', 'Your role in this workshop does not allow this');
		});

		it('says why a stop failed', async () => {
			vi.mocked(confirmWithCheck).mockResolvedValue({ ok: true, checked: true });
			vi.mocked(api.runs.abort).mockRejectedValue(new Error('gone'));
			const props = setup({ busyRun: busy });
			await userEvent.click(screen.getByRole('button', { name: 'Abort run' }));
			await waitFor(() => expect(props.onerror).toHaveBeenCalledWith('gone'));
			expect(props.busyRun).toBe(busy);
		});
	});
});
