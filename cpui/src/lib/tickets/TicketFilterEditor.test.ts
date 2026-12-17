import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import type { TrackerStatus, TrackerType } from '$lib/domain';
import type { ViewFilters } from '$lib/domain/view';
import { aWorkshop, bindable, choose } from '$test/fixtures/app.svelte';
import { asPhone, deferred } from '$test/helpers';
import TicketFilterEditor from './TicketFilterEditor.svelte';

vi.mock('$lib/api', () => ({
	api: { projects: { ticketStatuses: vi.fn(), ticketTypes: vi.fn(), ticketLabels: vi.fn() } }
}));

const status = (name: string): TrackerStatus => ({
	id: name,
	integrationId: 'i1',
	remoteId: name,
	name,
	position: 0,
	isDone: false
});
const type = (name: string): TrackerType => ({
	id: name,
	integrationId: 'i1',
	remoteId: name,
	name,
	changeType: 'feat',
	position: 0
});

/** The editor on a sheet that keeps what it emits, as the view sheet does. */
function setup(filters: ViewFilters = {}, projectId = 'p1') {
	const props = bindable({
		filters,
		projectId,
		onchange: vi.fn((f: ViewFilters) => {
			props.filters = f;
		})
	});
	render(TicketFilterEditor, props);
	return props;
}

beforeEach(() => {
	vi.resetAllMocks();
	fleet.projects = [aWorkshop({ id: 'p1', name: 'shop' }), aWorkshop({ id: 'p2', name: 'docs' })];
	vi.mocked(api.projects.ticketStatuses).mockResolvedValue({
		statuses: [status('TODO'), status('In Progress'), status('TODO')],
		readOnly: true
	});
	vi.mocked(api.projects.ticketTypes).mockResolvedValue([type('Bug'), type('Story')]);
	vi.mocked(api.projects.ticketLabels).mockResolvedValue(['ui', 'backend']);
});

describe('TicketFilterEditor', () => {
	it("offers the source's statuses and types, and emits the ones picked", async () => {
		const props = setup();
		const statuses = await screen.findByRole('group', { name: 'Statuses' });
		expect(
			within(statuses)
				.getAllByRole('checkbox')
				.map((c) => c.closest('label')?.textContent?.trim())
		).toEqual(['TODO', 'In Progress']);
		await userEvent.click(within(statuses).getByRole('checkbox', { name: 'In Progress' }));
		await userEvent.click(within(statuses).getByRole('checkbox', { name: 'TODO' }));
		const types = screen.getByRole('group', { name: 'Types' });
		await userEvent.click(within(types).getByRole('checkbox', { name: 'Bug' }));
		expect(props.filters).toEqual({
			tickets: { statuses: ['TODO', 'In Progress'], types: ['Bug'] }
		});
		await userEvent.click(within(types).getByRole('checkbox', { name: 'Bug' }));
		expect(props.filters).toEqual({ tickets: { statuses: ['TODO', 'In Progress'] } });
	});

	it('keeps a picked status the source no longer lists, so it can be taken off', async () => {
		const props = setup({ tickets: { statuses: ['Gone'] } });
		await screen.findByRole('checkbox', { name: 'TODO' });
		const gone = screen.getByRole('checkbox', { name: 'Gone' });
		expect(gone).toBeChecked();
		await userEvent.click(gone);
		expect(props.filters).toEqual({});
	});

	it("reads the lists of the filters' workshop, else of the page's", async () => {
		const props = setup({}, 'p1');
		await waitFor(() => expect(api.projects.ticketStatuses).toHaveBeenCalledWith('p1'));
		expect(api.projects.ticketTypes).toHaveBeenCalledWith('p1');
		expect(api.projects.ticketLabels).toHaveBeenCalledWith('p1');
		await choose('Workshop', 'docs');
		expect(props.filters).toEqual({ workshop: 'p2' });
		await waitFor(() => expect(api.projects.ticketStatuses).toHaveBeenLastCalledWith('p2'));
		await choose('Workshop', 'The page’s workshop');
		expect(props.filters).toEqual({});
	});

	it('drops the lists of a workshop answered after a later one', async () => {
		const slow = deferred<{ statuses: TrackerStatus[]; readOnly: boolean }>();
		vi.mocked(api.projects.ticketStatuses)
			.mockReturnValueOnce(slow.promise)
			.mockResolvedValue({ statuses: [status('Doing')], readOnly: true });
		const props = setup();
		await choose('Workshop', 'docs');
		expect(await screen.findByRole('checkbox', { name: 'Doing' })).toBeInTheDocument();
		slow.resolve({ statuses: [status('Old')], readOnly: true });
		await Promise.resolve();
		expect(screen.queryByRole('checkbox', { name: 'Old' })).not.toBeInTheDocument();
		expect(props.filters.workshop).toBe('p2');
	});

	it('says when a list could not be read, and still offers the others', async () => {
		vi.mocked(api.projects.ticketStatuses).mockRejectedValue(new Error('rate limited'));
		setup();
		expect(await screen.findByText(/rate limited/)).toBeInTheDocument();
		expect(screen.getByText('The tracker lists no statuses.')).toBeInTheDocument();
		expect(screen.getByRole('checkbox', { name: 'Story' })).toBeInTheDocument();
	});

	it('lists nothing without a workshop to read', async () => {
		setup({}, '');
		expect(screen.getByText('The tracker lists no types.')).toBeInTheDocument();
		expect(api.projects.ticketStatuses).not.toHaveBeenCalled();
	});

	it('shows open, done or both: both is no done filter', async () => {
		const props = setup();
		const show = screen.getByRole('radiogroup', { name: 'Show' });
		expect(within(show).getByRole('radio', { name: 'Both' })).toBeChecked();
		await userEvent.click(within(show).getByRole('radio', { name: 'Done' }));
		expect(props.filters).toEqual({ done: 'done' });
		await userEvent.click(within(show).getByRole('radio', { name: 'Open' }));
		expect(props.filters).toEqual({ done: 'open' });
		await userEvent.click(within(show).getByRole('radio', { name: 'Both' }));
		expect(props.filters).toEqual({});
	});

	it('filters on the assignee, unassigned included', async () => {
		const props = setup();
		const who = screen.getByRole('radiogroup', { name: 'Assignee' });
		await userEvent.click(within(who).getByRole('radio', { name: 'Me' }));
		expect(props.filters).toEqual({ tickets: { assignee: { me: true } } });
		await userEvent.click(within(who).getByRole('radio', { name: 'Unassigned' }));
		expect(props.filters).toEqual({ tickets: { assignee: { none: true } } });
	});

	it("takes the tracker's project and free text, trimmed", async () => {
		const props = setup();
		await userEvent.type(screen.getByLabelText('Project'), ' ABC {Tab}');
		await userEvent.type(screen.getByLabelText('Search'), ' crash {Enter}{Tab}');
		expect(props.filters).toEqual({ text: 'crash', tickets: { project: 'ABC' } });
		await userEvent.clear(screen.getByLabelText('Project'));
		await userEvent.tab();
		expect(props.filters).toEqual({ text: 'crash' });
	});

	it("suggests the tracker's labels and refuses one it does not list", async () => {
		const props = setup({ tickets: { labels: ['ui'] } });
		await waitFor(() =>
			expect(screen.getByRole('combobox', { name: 'Add a label' })).toBeInTheDocument()
		);
		await userEvent.click(screen.getByRole('combobox', { name: 'Add a label' }));
		// What is picked already is not offered again.
		expect(screen.queryByRole('option', { name: 'ui' })).not.toBeInTheDocument();
		await userEvent.click(screen.getByRole('option', { name: 'backend' }));
		expect(props.filters).toEqual({ tickets: { labels: ['ui', 'backend'] } });

		await userEvent.type(screen.getByPlaceholderText('Type a label…'), 'nope{Enter}');
		expect(screen.getByText(/nope: not one of the labels it lists/)).toBeInTheDocument();
		expect(props.filters).toEqual({ tickets: { labels: ['ui', 'backend'] } });

		await userEvent.click(screen.getByRole('button', { name: /Remove ui/ }));
		expect(props.filters).toEqual({ tickets: { labels: ['backend'] } });
	});

	it('takes any label when the tracker lists none', async () => {
		vi.mocked(api.projects.ticketLabels).mockResolvedValue([]);
		const props = setup();
		await waitFor(() => expect(api.projects.ticketLabels).toHaveBeenCalled());
		await userEvent.type(screen.getByPlaceholderText('Type a label…'), 'urgent{Enter}');
		expect(props.filters).toEqual({ tickets: { labels: ['urgent'] } });
		expect(screen.queryByRole('combobox', { name: 'Add a label' })).not.toBeInTheDocument();
	});

	it.each([
		['listed', ['help wanted']],
		['not listed', []]
	])('keeps the spaces of a label, typed or pasted, its labels %s', async (_, listed) => {
		vi.mocked(api.projects.ticketLabels).mockResolvedValue(listed);
		const props = setup();
		await waitFor(() => expect(api.projects.ticketLabels).toHaveBeenCalled());
		const box = screen.getByPlaceholderText('Type a label…');
		await userEvent.type(box, 'help wanted{Enter}');
		expect(props.filters).toEqual({ tickets: { labels: ['help wanted'] } });
		await userEvent.click(box);
		await userEvent.paste('help wanted, help wanted\n');
		expect(props.filters).toEqual({ tickets: { labels: ['help wanted'] } });
		expect(screen.queryByText(/not one of the labels/)).not.toBeInTheDocument();
	});

	it('on a phone, every control is a target the touch rules give min-height: var(--hit)', async () => {
		asPhone();
		const { container } = render(TicketFilterEditor, {
			filters: {},
			onchange: vi.fn(),
			projectId: 'p1'
		});
		await screen.findByRole('checkbox', { name: 'TODO' });
		// (pointer: coarse) in components.css raises every button, every
		// segmented strip and every text field to --hit; checkboxes to 20px
		// inside their label's row. Nothing here is a control of another kind.
		const controls = container.querySelectorAll(
			'button, input, select, textarea, a, [role="radio"]'
		);
		expect(controls.length).toBeGreaterThan(0);
		for (const c of controls) {
			if (c.matches('[role="radio"]')) expect(c.closest('.seg')).not.toBeNull();
			else expect(c.matches('button, input')).toBe(true);
		}
		for (const seg of container.querySelectorAll('[role="radiogroup"]'))
			expect(seg).toHaveClass('seg');
		// Help a field doesn't need to be filled in stays off a phone.
		for (const help of container.querySelectorAll('.help:not(:empty)'))
			if (!/lists no/.test(help.textContent ?? '')) expect(help).toHaveClass('wide-only');
	});
});
