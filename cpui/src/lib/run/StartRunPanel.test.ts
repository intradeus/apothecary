import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { createRawSnippet } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import { confirmWithCheck } from '$lib/ui/confirm.svelte';
import { aFlow, aWorkshop, bindable } from '$test/fixtures/app.svelte';
import { aRun, aViewerProject } from '$test/fixtures';
import StartRunPanel from './StartRunPanel.svelte';

vi.mock('$lib/api', () => ({
	api: {
		runs: { abort: vi.fn() },
		flows: { list: vi.fn(), get: vi.fn(), binding: vi.fn() },
		projects: { get: vi.fn(), mergeRequests: vi.fn() },
		integrations: { list: vi.fn(), models: vi.fn() },
		skillsets: { list: vi.fn(), versions: vi.fn() }
	}
}));
vi.mock('$lib/ui/confirm.svelte', () => ({ confirmWithCheck: vi.fn() }));

const reviewer = aFlow({ name: 'reviewer', operatesOn: 'merge_request' });
const builder = aFlow({ name: 'builder' });
const snippet = (text: string) => createRawSnippet(() => ({ render: () => `<p>${text}</p>` }));

function setup(over: Record<string, unknown> = {}) {
	const props = bindable({
		projectId: 'p1',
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

beforeEach(() => {
	vi.resetAllMocks();
	fleet.projects = [aWorkshop({ id: 'p1', defaultFlow: 'builder' })];
	vi.mocked(api.flows.list).mockResolvedValue([reviewer, builder]);
	vi.mocked(api.flows.get).mockResolvedValue(builder);
	vi.mocked(api.flows.binding).mockResolvedValue({
		projectId: 'p1',
		flowName: 'builder',
		params: {},
		updatedAt: ''
	});
	vi.mocked(api.projects.get).mockResolvedValue(aWorkshop({ id: 'p1' }));
	vi.mocked(api.integrations.list).mockResolvedValue([]);
	vi.mocked(api.skillsets.list).mockResolvedValue([]);
});
afterEach(() => {
	fleet.projects = [];
	fleet.runs = [];
});

describe('StartRunPanel', () => {
	it('puts the item’s own fields around the flow, and starts on Start', async () => {
		const props = setup({ before: snippet('above'), after: snippet('below') });
		expect(screen.getByText('above')).toBeInTheDocument();
		expect(screen.getByText('below')).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: /Start run/ }));
		expect(props.onstart).toHaveBeenCalledOnce();
	});

	it('offers every flow, the workshop’s default first', async () => {
		setup();
		await userEvent.click(screen.getByRole('combobox', { name: 'Flow' }));
		expect(await screen.findByRole('option', { name: /Default · builder/ })).toBeInTheDocument();
		expect(screen.getByRole('option', { name: /reviewer/ })).toBeInTheDocument();
	});

	it('keeps to the flows of one kind of work item', async () => {
		setup({ operatesOn: 'merge_request' });
		await userEvent.click(screen.getByRole('combobox', { name: 'Flow' }));
		expect(await screen.findByRole('option', { name: /reviewer/ })).toBeInTheDocument();
		expect(screen.queryByRole('option', { name: /builder/ })).not.toBeInTheDocument();
	});

	it('holds Start while disabled, and says when it is starting', () => {
		setup({ disabled: true, starting: true });
		const start = screen.getByRole('button', { name: /Start run/ });
		expect(start).toBeDisabled();
		expect(start).toHaveAttribute('aria-busy', 'true');
	});

	it('holds Start where the role may not start a run (run:operate)', () => {
		fleet.projects = [aViewerProject({ id: 'p1', defaultFlow: 'builder' })];
		setup();
		const start = screen.getByRole('button', { name: /Start run/ });
		expect(start).toBeDisabled();
		expect(start).toHaveAttribute('title', 'Your role in this workshop does not allow this');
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
