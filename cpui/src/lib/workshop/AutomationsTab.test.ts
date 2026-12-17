import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { Automation, Project, TicketRecord, TicketRow } from '$lib/domain';
import { confirmState } from '$lib/ui/confirm.svelte';
import { toasts } from '$lib/ui/toast.svelte';
import { aConfiguration, aTicket, aTicketRow, aViewerProject } from '$test/fixtures';
import { anIntegration, aWorkshop, choose, confirmed } from '$test/fixtures/app.svelte';
import WithHeader from '$test/fixtures/WithHeader.svelte';
import AutomationsTab from './AutomationsTab.svelte';

vi.mock('$lib/api', () => ({
	api: {
		automations: { list: vi.fn(), create: vi.fn(), update: vi.fn(), remove: vi.fn() },
		configurations: { list: vi.fn() },
		projects: { tickets: vi.fn() },
		tickets: { get: vi.fn() }
	}
}));

const project = aWorkshop({
	id: 'p1',
	repos: [{ name: 'api', url: 'x', defaultBranch: 'main' }] as Project['repos'],
	ticketSourceId: 'j1'
});
const configurations = [
	aConfiguration({ id: 'c-build', name: 'Fast builder', operatesOn: 'ticket' }),
	aConfiguration({ id: 'c-other', name: 'Other', operatesOn: 'ticket' }),
	aConfiguration({ id: 'c-review', name: 'Reviewer', operatesOn: 'merge_request' }),
	aConfiguration({ id: 'c-nothing', name: 'Chores', operatesOn: 'nothing' })
];
const jira = anIntegration({ id: 'j1', name: 'Jira', kind: 'jira', port: 'ticketsource' });
const auto = (over: Partial<Automation> = {}): Automation =>
	({
		id: 'a1',
		projectId: 'p1',
		name: 'Nightly',
		kind: 'tracker_query',
		query: 'label=ai',
		configurationId: 'c-build',
		enabled: true,
		...over
	}) as Automation;
const record = (id: string, key: string, title: string): TicketRecord => ({
	ticket: aTicket({ id, sourceKey: key, title }),
	key,
	workshops: []
});

interface Over {
	tickets?: TicketRow[];
	integrations?: ReturnType<typeof anIntegration>[] | null;
	project?: Project;
}
function setup(rows: Automation[] = [], { tickets = [], ...over }: Over = {}) {
	vi.mocked(api.automations.list).mockResolvedValue(rows);
	vi.mocked(api.projects.tickets).mockResolvedValue({ tickets, next: '', warnings: [] });
	return render(WithHeader, {
		props: {
			page: AutomationsTab,
			props: { project, integrations: [jira], ...over }
		}
	});
}
const openNew = async () => {
	await userEvent.click(screen.getAllByRole('button', { name: /New automation/ })[0]);
	return screen.findByRole('dialog', { name: 'New automation' });
};
const create = () => screen.getByRole('button', { name: 'Create automation' });
const sent = () => vi.mocked(api.automations.create).mock.calls.at(-1)![1];
const edited = () => vi.mocked(api.automations.update).mock.calls.at(-1)![2];
const pick = (name: string) => choose('Configuration', name);
const kind = (name: string) => userEvent.click(screen.getByRole('radio', { name }));

beforeEach(() => {
	vi.resetAllMocks();
	vi.mocked(api.automations.create).mockImplementation(async (_, d) => auto({ name: d.name }));
	vi.mocked(api.automations.update).mockImplementation(async (_, __, d) => auto({ name: d.name }));
	vi.mocked(api.configurations.list).mockResolvedValue(configurations);
	vi.mocked(api.projects.tickets).mockResolvedValue({ tickets: [], next: '', warnings: [] });
	vi.mocked(api.tickets.get).mockRejectedValue(new Error('not found'));
	toasts.list = [];
	confirmState.current = null;
});

describe('AutomationsTab, listing', () => {
	it('shows a skeleton first', () => {
		vi.mocked(api.automations.list).mockReturnValue(new Promise(() => {}));
		render(WithHeader, {
			props: {
				page: AutomationsTab,
				props: { project, integrations: [] }
			}
		});
		expect(screen.queryByText('No automations yet')).not.toBeInTheDocument();
	});

	it('invites the first one', async () => {
		setup();
		expect(await screen.findByText('No automations yet')).toBeInTheDocument();
		expect(api.automations.list).toHaveBeenCalledWith('p1');
	});

	it('without project:write, disables creating, enabling, editing and deleting', async () => {
		setup([auto()], { project: aViewerProject({ id: 'p1' }) });
		const edit = await screen.findByRole('button', { name: 'Edit' });
		expect(edit).toBeDisabled();
		expect(edit).toHaveAttribute('title', 'Your role in this workshop does not allow this');
		expect(screen.getByRole('button', { name: 'Delete…' })).toBeDisabled();
		expect(screen.getByRole('switch')).toBeDisabled();
		expect(screen.getByRole('button', { name: /New automation/ })).toBeDisabled();
	});

	it('without project:write, disables inviting the first one', async () => {
		setup([], { project: aViewerProject({ id: 'p1' }) });
		await screen.findByText('No automations yet');
		for (const b of screen.getAllByRole('button', { name: /New automation/ }))
			expect(b).toBeDisabled();
	});

	it('offers a retry when loading fails', async () => {
		vi.mocked(api.automations.list).mockRejectedValueOnce(new Error('down'));
		vi.mocked(api.automations.list).mockResolvedValueOnce([]);
		render(WithHeader, {
			props: { page: AutomationsTab, props: { project, integrations: [] } }
		});

		expect(await screen.findByText('Couldn’t load automations')).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		expect(await screen.findByText('No automations yet')).toBeInTheDocument();
	});

	it('sums up a tracker rule', async () => {
		setup([auto()]);
		expect(await screen.findByText('Nightly')).toBeInTheDocument();
		expect(screen.getByText('tracker query')).toBeInTheDocument();
		expect(screen.getByText(/Jira \(jira\) · label=ai/)).toBeInTheDocument();
	});

	it('names the built-in tracker, or the source by role while integrations load', async () => {
		const own = anIntegration({
			id: 'j1',
			name: 'Apothecary',
			kind: 'internal',
			port: 'ticketsource'
		});
		const { unmount } = setup([auto({ query: '' })], { integrations: [own] });
		expect(await screen.findByText('Apothecary (built-in tracker)')).toBeInTheDocument();
		unmount();
		setup([auto({ query: '' })], { integrations: null });
		expect(await screen.findByText('the ticket source')).toBeInTheDocument();
	});

	it('sums up a schedule, with the ticket by its record', async () => {
		vi.mocked(api.tickets.get).mockResolvedValue(record('t1', 'PROJ-1', 'Daily sweep'));
		setup([auto({ kind: 'cron', schedule: '0 9 * * *', ticketId: 't1' })]);
		expect(await screen.findByText(/0 9 \* \* \* · Daily sweep/)).toBeInTheDocument();
		expect(api.tickets.get).toHaveBeenCalledWith('t1');
		expect(api.projects.tickets).toHaveBeenCalledWith('p1', { done: 'open', limit: 100 });
	});

	it('sums up a schedule on nothing as one with no ticket', async () => {
		setup([
			auto({
				kind: 'cron',
				schedule: '0 3 * * *',
				ticketId: undefined,
				configurationId: 'c-nothing'
			})
		]);
		expect(await screen.findByText(/0 3 \* \* \* · no ticket/)).toBeInTheDocument();
		expect(api.tickets.get).not.toHaveBeenCalled();
	});

	it('sums up a schedule by the ticket id when its record cannot be read', async () => {
		vi.mocked(api.automations.list).mockResolvedValue([
			auto({ kind: 'cron', schedule: '0 9 * * *', ticketId: 't9' })
		]);
		vi.mocked(api.projects.tickets).mockRejectedValue(new Error('rate limited'));
		render(WithHeader, {
			props: { page: AutomationsTab, props: { project, integrations: [jira] } }
		});
		expect(await screen.findByText(/0 9 \* \* \* · t9/)).toBeInTheDocument();
		await waitFor(() => expect(api.tickets.get).toHaveBeenCalledWith('t9'));
	});

	it('sums up a merge request rule', async () => {
		setup([auto({ kind: 'merge_request' })]);
		expect(
			await screen.findByText(/merge requests others open in the primary repository/)
		).toBeInTheDocument();
	});

	it('names its configuration', async () => {
		setup([auto()]);
		expect(await screen.findByText('Fast builder')).toBeInTheDocument();
		expect(api.configurations.list).toHaveBeenCalledWith('p1');
	});

	it('says one left without a configuration was switched off, and cannot be switched on', async () => {
		setup([auto({ configurationId: '', enabled: false })]);
		expect(await screen.findByText(/Switched off by the upgrade/)).toBeInTheDocument();
		const sw = screen.getByRole('switch');
		expect(sw).toBeDisabled();
		expect(sw).toHaveAttribute('title', 'Choose a configuration to switch it on');
	});

	it('says what the watcher last did', async () => {
		vi.useFakeTimers({ now: new Date('2026-10-31T12:00:00Z'), toFake: ['Date'] });
		setup([
			auto({ id: 'a', lastFiredAt: '2026-10-31T10:00:00Z', lastError: 'jira 500' }),
			auto({ id: 'b', name: 'Polled', lastPolledAt: '2026-10-31T11:00:00Z' }),
			auto({ id: 'c', name: 'Idle' })
		]);
		expect(await screen.findByText('fired 2h ago')).toBeInTheDocument();
		expect(screen.getByText('polled 1h ago')).toBeInTheDocument();
		expect(screen.getByText('never ran')).toBeInTheDocument();
		expect(screen.getByText('jira 500')).toBeInTheDocument();
		vi.useRealTimers();
	});
});

describe('AutomationsTab, a new rule', () => {
	it("opens from the page header, saying it polls the workshop's source", async () => {
		setup();
		await screen.findByText('No automations yet');
		const dialog = await openNew();
		expect(
			within(dialog).getByText(/Polls Jira \(jira\), the workshop’s ticket source\./)
		).toBeInTheDocument();
		expect(within(dialog).queryByRole('combobox', { name: 'Tracker' })).not.toBeInTheDocument();
	});

	it('waits for a name', async () => {
		setup();
		await screen.findByText('No automations yet');
		await openNew();
		expect(create()).toBeDisabled();
		await userEvent.type(screen.getByLabelText('Name'), '   ');
		expect(create()).toBeDisabled();
	});

	it('creates a tracker rule on the configuration picked, enabled', async () => {
		setup();
		await screen.findByText('No automations yet');
		await openNew();
		await userEvent.type(screen.getByLabelText('Name'), 'Triage');
		await userEvent.type(screen.getByLabelText('Query'), 'label=ai');
		await pick('Fast builder');
		await userEvent.click(create());

		expect(sent()).toMatchObject({
			name: 'Triage',
			kind: 'tracker_query',
			query: 'label=ai',
			configurationId: 'c-build',
			enabled: true
		});
		await waitFor(() => expect(toasts.list.at(-1)?.text).toBe('Automation Triage saved'));
		expect(api.automations.list).toHaveBeenCalledTimes(2);
		await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
	});

	it('sends only what a schedule takes, the ticket by its key', async () => {
		setup([], {
			tickets: [
				aTicketRow({ key: 'PROJ-1', ticketId: 't1', title: 'Sweep' }),
				aTicketRow({ key: 'PROJ-2', ticketId: '', title: 'Never run' })
			]
		});
		await screen.findByText('No automations yet');
		await openNew();
		await userEvent.type(screen.getByLabelText('Name'), 'Daily');
		await userEvent.type(screen.getByLabelText('Query'), 'left over');
		await kind('schedule');
		await userEvent.type(screen.getByLabelText('Schedule'), '0 9 * * *');
		// An issue with no record yet is pickable: saving makes its record.
		await choose('Ticket', 'PROJ-2 · Never run');
		await userEvent.click(create());

		expect(sent()).toMatchObject({ kind: 'cron', schedule: '0 9 * * *', ticketKey: 'PROJ-2' });
		expect(sent().ticketId).toBeUndefined();
		expect(sent().query).toBeUndefined();
	});

	it('schedules a configuration whose flow starts on nothing, with no ticket', async () => {
		setup([], { tickets: [aTicketRow({ key: 'PROJ-1', ticketId: 't1', title: 'Sweep' })] });
		await screen.findByText('No automations yet');
		await openNew();
		await userEvent.type(screen.getByLabelText('Name'), 'Nightly chore');
		await kind('schedule');
		await userEvent.type(screen.getByLabelText('Schedule'), '0 3 * * *');
		await choose('Ticket', 'PROJ-1 · Sweep');
		await kind('Nothing');

		// No ticket to pick, and only the configurations that start on nothing.
		expect(screen.queryByRole('combobox', { name: 'Ticket' })).not.toBeInTheDocument();
		expect(
			screen.getByText(/A slot is skipped while the previous run is still going/)
		).toBeInTheDocument();
		expect(
			screen.getByText('Only configurations whose flow starts on nothing.')
		).toBeInTheDocument();
		await pick('Chores');
		await userEvent.click(create());

		expect(sent()).toMatchObject({
			kind: 'cron',
			schedule: '0 3 * * *',
			configurationId: 'c-nothing'
		});
		// The ticket picked before the switch does not travel.
		expect(sent().ticketKey).toBeUndefined();
		expect(sent().ticketId).toBeUndefined();
	});

	it('sends only what a merge request rule takes', async () => {
		setup();
		await screen.findByText('No automations yet');
		await openNew();
		await userEvent.type(screen.getByLabelText('Name'), 'Review');
		await kind('schedule');
		await userEvent.type(screen.getByLabelText('Schedule'), '0 9 * * *');
		await kind('merge requests');
		await choose('Repository', 'api');
		await waitFor(() => expect(create()).toBeEnabled());
		await userEvent.click(create());

		expect(sent()).toMatchObject({ kind: 'merge_request', repo: 'api' });
		expect(sent().schedule).toBeUndefined();
	});

	it('sends the primary repository as none', async () => {
		setup();
		await screen.findByText('No automations yet');
		await openNew();
		await userEvent.type(screen.getByLabelText('Name'), 'Review');
		await kind('merge requests');
		await userEvent.click(create());
		expect(sent().repo).toBeUndefined();
	});

	it('says when there is no ticket to schedule', async () => {
		setup([], { tickets: [] });
		await screen.findByText('No automations yet');
		await openNew();
		await kind('schedule');
		expect(await screen.findByText(/No ticket to pick/)).toBeInTheDocument();
	});

	it('copes with integrations and tickets still loading', async () => {
		vi.mocked(api.automations.list).mockResolvedValue([]);
		vi.mocked(api.projects.tickets).mockReturnValue(new Promise(() => {}));
		render(WithHeader, {
			props: { page: AutomationsTab, props: { project, integrations: null } }
		});
		await screen.findByText('No automations yet');
		await openNew();
		expect(screen.getByRole('dialog')).toBeInTheDocument();
	});

	it('starts paused when asked', async () => {
		setup();
		await screen.findByText('No automations yet');
		await openNew();
		await userEvent.type(screen.getByLabelText('Name'), 'Triage');
		await pick('Fast builder');
		await userEvent.click(screen.getByRole('switch', { name: /fires from the next pass/ }));
		await userEvent.click(create());
		expect(sent()).toMatchObject({ configurationId: 'c-build', enabled: false });
	});

	it('cannot switch on without a configuration, and saves it off', async () => {
		setup();
		await screen.findByText('No automations yet');
		await openNew();
		await userEvent.type(screen.getByLabelText('Name'), 'Triage');
		const sw = screen.getByRole('switch', { name: /fires from the next pass/ });
		expect(sw).toBeDisabled();
		expect(sw).not.toBeChecked();
		await userEvent.click(create());
		expect(sent()).toMatchObject({ configurationId: '', enabled: false });
	});

	it('offers only configurations whose flow fits the kind', async () => {
		setup();
		await screen.findByText('No automations yet');
		await openNew();
		await userEvent.click(await screen.findByRole('combobox', { name: 'Configuration' }));
		expect(screen.getByRole('option', { name: 'Fast builder' })).toBeInTheDocument();
		expect(screen.getByRole('option', { name: 'Other' })).toBeInTheDocument();
		expect(screen.queryByRole('option', { name: 'Reviewer' })).not.toBeInTheDocument();
		expect(screen.getByText(/whose flow starts on a ticket/)).toBeInTheDocument();
		await userEvent.keyboard('{Escape}');

		await kind('merge requests');
		await pick('Reviewer');
		await userEvent.type(screen.getByLabelText('Name'), 'Review');
		await userEvent.click(create());
		expect(sent()).toMatchObject({ kind: 'merge_request', configurationId: 'c-review' });
	});

	it('points to the Configurations tab when none fits', async () => {
		vi.mocked(api.configurations.list).mockResolvedValue([]);
		setup();
		await screen.findByText('No automations yet');
		await openNew();
		expect(await screen.findByText(/No configuration fits yet/)).toBeInTheDocument();
		expect(screen.getByRole('link', { name: 'Configurations' })).toHaveAttribute(
			'href',
			'/w/p1?tab=configurations'
		);
	});

	it('shows a refusal in the form, and stays open', async () => {
		vi.mocked(api.automations.create).mockRejectedValue(new Error('bad cron'));
		setup();
		await screen.findByText('No automations yet');
		await openNew();
		await userEvent.type(screen.getByLabelText('Name'), 'Triage');
		await userEvent.click(create());

		expect(await screen.findByText('bad cron')).toBeInTheDocument();
		expect(screen.getByRole('dialog')).toBeInTheDocument();
		expect(create()).toBeEnabled();
	});

	it('cancels', async () => {
		setup();
		await screen.findByText('No automations yet');
		await openNew();
		await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
		expect(api.automations.create).not.toHaveBeenCalled();
	});

	// A configuration is the only start setting an automation holds.
	it('asks for no flow, parameters or skillsets', async () => {
		setup();
		await screen.findByText('No automations yet');
		await openNew();
		expect(screen.queryByRole('combobox', { name: 'Flow' })).not.toBeInTheDocument();
		expect(screen.queryByText(/Advanced/)).not.toBeInTheDocument();
		expect(screen.queryByText('Skillsets')).not.toBeInTheDocument();
	});
});

describe('AutomationsTab, editing', () => {
	const open = async () => {
		await userEvent.click(await screen.findByRole('button', { name: 'Edit' }));
		return screen.findByRole('dialog', { name: 'Edit Nightly' });
	};

	it('starts from the rule', async () => {
		setup([auto()]);
		await open();
		expect(screen.getByLabelText('Name')).toHaveValue('Nightly');
		expect(screen.getByLabelText('Query')).toHaveValue('label=ai');
		expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled();
	});

	it('saves over it, keeping its configuration', async () => {
		setup([auto()]);
		await open();
		await userEvent.type(screen.getByLabelText('Name'), ' 2');
		await userEvent.click(screen.getByRole('button', { name: 'Save' }));

		expect(api.automations.update).toHaveBeenCalledWith('p1', 'a1', expect.anything());
		expect(edited()).toMatchObject({
			name: 'Nightly 2',
			configurationId: 'c-build',
			enabled: true
		});
		expect(api.automations.create).not.toHaveBeenCalled();
	});

	it('drops a configuration that no longer fits the kind', async () => {
		setup([auto()]);
		await open();
		await kind('merge requests');
		await userEvent.click(screen.getByRole('button', { name: 'Save' }));
		expect(edited()).toMatchObject({ configurationId: '', enabled: false });
	});

	it('one switched off by the upgrade says so, and switches on once one is chosen', async () => {
		setup([auto({ configurationId: '', enabled: false })]);
		await open();
		const dialog = within(screen.getByRole('dialog'));
		expect(dialog.getByText(/Switched off by the upgrade/)).toBeInTheDocument();
		await pick('Other');
		expect(dialog.queryByText(/Switched off by the upgrade/)).not.toBeInTheDocument();
		const sw = dialog.getByRole('switch', { name: /fires from the next pass/ });
		expect(sw).toBeEnabled();
		await userEvent.click(sw);
		await userEvent.click(screen.getByRole('button', { name: 'Save' }));
		expect(edited()).toMatchObject({ configurationId: 'c-other', enabled: true });
	});

	it('keeps its configuration, and does not save, while the configurations load', async () => {
		vi.mocked(api.configurations.list).mockReturnValue(new Promise(() => {}));
		setup([auto()]);
		await open();
		const dialog = within(screen.getByRole('dialog'));
		expect(dialog.getByRole('switch', { name: /fires from the next pass/ })).toBeChecked();
		expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
		expect(dialog.queryByText(/Switched off by the upgrade/)).not.toBeInTheDocument();
	});

	it('keeps its configuration when the configurations cannot be listed, and saves once they are', async () => {
		vi.mocked(api.configurations.list)
			.mockRejectedValueOnce(new Error('down'))
			.mockResolvedValue(configurations);
		setup([auto()]);
		await open();
		const dialog = within(screen.getByRole('dialog'));
		expect(await dialog.findByRole('alert')).toHaveTextContent(
			/Couldn’t list the configurations.*down/
		);
		const save = screen.getByRole('button', { name: 'Save' });
		expect(save).toBeDisabled();
		await userEvent.type(screen.getByLabelText('Name'), ' 2');
		await userEvent.click(dialog.getByRole('button', { name: 'Retry' }));
		await waitFor(() => expect(save).toBeEnabled());
		await userEvent.click(save);
		expect(edited()).toMatchObject({
			name: 'Nightly 2',
			configurationId: 'c-build',
			enabled: true
		});
	});

	describe('a schedule', () => {
		const cron = () =>
			auto({ kind: 'cron', query: undefined, schedule: '0 9 * * *', ticketId: 't1' });
		const open = async () => {
			await userEvent.click(await screen.findByRole('button', { name: 'Edit' }));
			await screen.findByRole('dialog', { name: 'Edit Nightly' });
			return screen.findByRole('combobox', { name: 'Ticket' });
		};

		it('keeps its ticket, even one no longer open', async () => {
			vi.mocked(api.tickets.get).mockResolvedValue(record('t1', 'PROJ-1', 'Done already'));
			setup([cron()], { tickets: [aTicketRow({ key: 'PROJ-2', title: 'Open' })] });
			await open();
			await waitFor(() =>
				expect(screen.getByRole('combobox', { name: 'Ticket' })).toHaveTextContent('PROJ-1')
			);
			await userEvent.click(screen.getByRole('button', { name: 'Save' }));
			expect(edited()).toMatchObject({ ticketId: 't1' });
			expect(edited().ticketKey).toBeUndefined();
		});

		const two = () =>
			setup([cron()], {
				tickets: [
					aTicketRow({ key: 'PROJ-1', ticketId: 't1', title: 'Sweep' }),
					aTicketRow({ key: 'PROJ-2', ticketId: '', title: 'Other' })
				]
			});

		it('moves to another ticket by its key', async () => {
			vi.mocked(api.tickets.get).mockResolvedValue(record('t1', 'PROJ-1', 'Sweep'));
			two();
			await open();
			await choose('Ticket', 'PROJ-2 · Other');
			await userEvent.click(screen.getByRole('button', { name: 'Save' }));
			expect(edited()).toMatchObject({ ticketKey: 'PROJ-2' });
			expect(edited().ticketId).toBeUndefined();
		});

		it('picked back, keeps its own record', async () => {
			vi.mocked(api.tickets.get).mockResolvedValue(record('t1', 'PROJ-1', 'Sweep'));
			two();
			await open();
			await choose('Ticket', 'PROJ-2 · Other');
			await choose('Ticket', 'PROJ-1 · Sweep');
			await userEvent.click(screen.getByRole('button', { name: 'Save' }));
			expect(edited()).toMatchObject({ ticketId: 't1' });
			expect(edited().ticketKey).toBeUndefined();
		});

		it('opens one on nothing as such, and can be given a ticket', async () => {
			setup(
				[
					auto({
						kind: 'cron',
						query: undefined,
						schedule: '0 3 * * *',
						configurationId: 'c-nothing'
					})
				],
				{ tickets: [aTicketRow({ key: 'PROJ-1', ticketId: 't1', title: 'Sweep' })] }
			);
			await userEvent.click(await screen.findByRole('button', { name: 'Edit' }));
			await screen.findByRole('dialog', { name: 'Edit Nightly' });
			expect(screen.getByRole('radio', { name: 'Nothing' })).toBeChecked();
			expect(screen.queryByRole('combobox', { name: 'Ticket' })).not.toBeInTheDocument();

			await kind('A ticket');
			expect(await screen.findByRole('combobox', { name: 'Ticket' })).toBeInTheDocument();
		});

		it('clears its ticket', async () => {
			vi.mocked(api.tickets.get).mockResolvedValue(record('t1', 'PROJ-1', 'Sweep'));
			setup([cron()], { tickets: [aTicketRow({ key: 'PROJ-1', ticketId: 't1', title: 'Sweep' })] });
			await open();
			await choose('Ticket', '—');
			await userEvent.click(screen.getByRole('button', { name: 'Save' }));
			expect(edited().ticketId).toBeUndefined();
			expect(edited().ticketKey).toBeUndefined();
		});
	});
});

describe('AutomationsTab, the row', () => {
	const toggle = () => screen.findByRole('switch');

	it('pauses a rule, sending the whole rule back', async () => {
		setup([auto()]);
		await userEvent.click(await toggle());

		expect(edited()).toMatchObject({
			name: 'Nightly',
			kind: 'tracker_query',
			query: 'label=ai',
			configurationId: 'c-build',
			enabled: false
		});
		expect(api.automations.list).toHaveBeenCalledTimes(2);
	});

	it('says what the toggle will do', async () => {
		setup([auto({ enabled: false })]);
		expect(await toggle()).toHaveAttribute('title', 'Paused — click to enable');
	});

	it('shows a failure to toggle as a toast', async () => {
		vi.mocked(api.automations.update).mockRejectedValue(new Error('locked'));
		setup([auto()]);
		await userEvent.click(await toggle());
		await waitFor(() => expect(toasts.list.at(-1)?.text).toBe('locked'));
	});

	it('does nothing when deletion is declined', async () => {
		setup([auto()]);
		await userEvent.click(await screen.findByRole('button', { name: 'Delete…' }));
		await confirmed(false);
		await Promise.resolve();
		expect(api.automations.remove).not.toHaveBeenCalled();
	});

	it('deletes and reloads', async () => {
		vi.mocked(api.automations.remove).mockResolvedValue(undefined as never);
		setup([auto()]);
		await userEvent.click(await screen.findByRole('button', { name: 'Delete…' }));
		const asked = await confirmed(true);

		expect(asked.title).toBe('Delete automation Nightly?');
		await waitFor(() => expect(api.automations.remove).toHaveBeenCalledWith('p1', 'a1'));
		await waitFor(() => expect(toasts.list.at(-1)?.text).toBe('Automation Nightly deleted'));
	});

	it('shows a failure to delete as a toast', async () => {
		vi.mocked(api.automations.remove).mockRejectedValue(new Error('locked'));
		setup([auto()]);
		await userEvent.click(await screen.findByRole('button', { name: 'Delete…' }));
		await confirmed(true);
		await waitFor(() => expect(toasts.list.at(-1)?.text).toBe('locked'));
	});
});
