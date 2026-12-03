import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { tick } from 'svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import type { Run } from '$lib/domain';
import { aConfiguration, aRun, aRunStore } from '$test/fixtures';
import { aFlow, aParam, bound } from '$test/fixtures/run-components';
import { deferred } from '$test/helpers';
import { pickArtifact } from '$test/fixtures/artifacts';
import RerunModal from './RerunModal.svelte';

vi.mock('$lib/api', () => ({
	api: {
		runs: { rerun: vi.fn() },
		files: {
			upload: vi.fn(),
			fromSnapshots: vi.fn(),
			limits: vi.fn(),
			snapshotUrl: vi.fn()
		},
		configurations: { list: vi.fn() },
		flows: { inWorkshop: vi.fn(), getInWorkshop: vi.fn() },
		projects: { harnesses: vi.fn(), mergeRequests: vi.fn() },
		skillsets: { list: vi.fn(), versions: vi.fn() }
	}
}));
vi.mock(
	'$lib/artifacts-ui/ArtifactsBrowser.svelte',
	() => import('$test/fixtures/ArtifactsBrowserStub.svelte')
);

const skillset = (id: string, name: string) =>
	({ id, name, description: '', headSeq: 3, skillIds: [] }) as never;
const fast = aConfiguration({
	id: 'c-fast',
	name: 'Fast builder',
	flowName: 'hotfix',
	description: 'One reviewer',
	params: { depth: 'quick' },
	skillsets: ['o1'],
	skillsetNames: ['go-backend']
});
const nightly = aConfiguration({ id: 'c-night', name: 'Nightly', operatesOn: 'nothing' });

function open(over: Partial<Run> = {}) {
	const onstarted = vi.fn();
	const rs = aRunStore(aRun({ projectId: 'p1', ticketId: 't1', ...over }));
	const props = bound({ rs, open: true, onstarted });
	render(RerunModal, { props });
	return { rs, props, onstarted };
}
const startBtn = () => screen.getByRole('button', { name: 'Start new run' });
const direction = () => screen.getByRole('textbox', { name: 'Direction for the new run' });
const flowPicker = () => screen.findByRole('combobox', { name: 'Flow' });
const fileInput = () => document.querySelector<HTMLInputElement>('input[type="file"]')!;
const sent = () => vi.mocked(api.runs.rerun).mock.calls[0][1]!;
const gone = () => waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
const choice = (name: string | RegExp) => screen.findByRole('radio', { name });

describe('RerunModal', () => {
	beforeEach(() => {
		vi.resetAllMocks();
		vi.spyOn(fleet, 'refresh').mockResolvedValue();
		vi.mocked(api.runs.rerun).mockResolvedValue('new-run-id');
		vi.mocked(api.files.limits).mockResolvedValue(null as never);
		vi.mocked(api.configurations.list).mockResolvedValue([fast, nightly]);
		vi.mocked(api.flows.inWorkshop).mockResolvedValue([
			aFlow({ name: 'builder' }),
			aFlow({ name: 'hotfix' })
		]);
		vi.mocked(api.flows.getInWorkshop).mockResolvedValue(
			aFlow({ parameters: [aParam({ name: 'depth', default: 'shallow' })] })
		);
		vi.mocked(api.projects.harnesses).mockResolvedValue([]);
		vi.mocked(api.skillsets.list).mockResolvedValue([]);
		vi.mocked(api.skillsets.versions).mockResolvedValue([]);
	});

	it('names the run it starts from and what stays as it is', () => {
		open();

		expect(screen.getByRole('dialog', { name: 'New run from r_abcd' })).toBeInTheDocument();
		expect(screen.getByText('new workspace').tagName).toBe('B');
	});

	it('shows nothing while closed', () => {
		render(RerunModal, { rs: aRunStore(), open: false, onstarted: vi.fn() });
		expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
	});

	describe('what it runs on', () => {
		it('offers as the original ran first, its configuration named, then those fitting its item, then a flow by hand', async () => {
			open({
				flowName: 'builder',
				configuration: { id: 'c-old', name: 'Careful', customized: false, rerun: false }
			});
			await choice(/Fast builder/);
			const radios = screen.getAllByRole('radio');
			expect(radios.map((r) => r.closest('label')?.textContent?.trim())).toEqual([
				expect.stringMatching(
					/^As the original ran — Careful · its values and skillsets, flow as “builder” reads now$/
				),
				expect.stringMatching(/^Fast builder — hotfix · One reviewer$/),
				'A flow by hand…'
			]);
			expect(radios[0]).toBeChecked();
			expect(api.configurations.list).toHaveBeenCalledWith('p1');
		});

		it('says how the original ran when it named no configuration', async () => {
			open({ flowName: 'builder' });
			expect(
				await screen.findByText(/^— its values and skillsets, flow as “builder” reads now$/)
			).toBeInTheDocument();
		});

		it('offers the configurations of a run on nothing for one', async () => {
			open({ ticketId: undefined });
			expect(await choice(/Nightly/)).toBeInTheDocument();
			expect(screen.queryByRole('radio', { name: /Fast builder/ })).not.toBeInTheDocument();
		});

		it('offers only a flow by hand when the configurations cannot be listed', async () => {
			vi.mocked(api.configurations.list).mockRejectedValue(new Error('down'));
			open();
			await vi.waitFor(() => expect(api.configurations.list).toHaveBeenCalled());
			expect(screen.getAllByRole('radio')).toHaveLength(2);
		});
	});

	describe('what it sends', () => {
		it('as the original ran: nothing it was not given', async () => {
			const { rs } = open();

			await userEvent.click(startBtn());

			expect(api.runs.rerun).toHaveBeenCalledExactlyOnceWith(rs.runId, {
				goal: undefined,
				attachmentIds: undefined,
				params: undefined,
				skillsets: undefined
			});
			expect(api.files.upload).not.toHaveBeenCalled();
		});

		it('trims the direction', async () => {
			open();
			await userEvent.type(direction(), '  use the middleware  ');
			await userEvent.click(startBtn());
			expect(sent().goal).toBe('use the middleware');
		});

		it('sends a blank direction as none', async () => {
			open();
			await userEvent.type(direction(), '   ');
			await userEvent.click(startBtn());
			expect(sent().goal).toBeUndefined();
		});

		it('reads the run’s own flow, over the values it used', async () => {
			open({ flowName: 'builder', params: { depth: 'medium' } });
			await vi.waitFor(() => expect(api.flows.getInWorkshop).toHaveBeenCalledWith('p1', 'builder'));
			expect(await screen.findByText('this run: medium')).toBeInTheDocument();
		});

		it('a configuration: names it, over its own values and skillsets', async () => {
			open();
			await userEvent.click(await choice(/Fast builder/));

			await vi.waitFor(() =>
				expect(api.flows.getInWorkshop).toHaveBeenLastCalledWith('p1', 'hotfix')
			);
			expect(await screen.findByText('configuration: quick')).toBeInTheDocument();
			expect(screen.getByRole('checkbox', { name: /go-backend/ })).toBeChecked();
			await userEvent.click(startBtn());

			expect(sent()).toMatchObject({ configuration: 'c-fast' });
			expect(sent()).not.toHaveProperty('flow');
			expect(sent().skillsets).toBeUndefined();
		});

		it('a flow by hand: sends it, picked without an empty entry', async () => {
			open();
			await choice(/Fast builder/);
			await userEvent.click(await choice('A flow by hand…'));
			const picker = await flowPicker();
			await vi.waitFor(() => expect(picker).toHaveTextContent('builder'));
			await userEvent.click(picker);
			await userEvent.click(await screen.findByRole('option', { name: 'hotfix' }));
			await userEvent.click(startBtn());

			expect(sent().flow).toBe('hotfix');
			expect(sent()).not.toHaveProperty('configuration');
		});

		it('takes a typed flow for a run without a workshop', async () => {
			open({ projectId: undefined });
			const flow = screen.getByRole('textbox', { name: 'Flow' });
			expect(flow).toHaveAttribute('placeholder', 'builder');

			await userEvent.type(flow, ' hotfix ');
			await userEvent.click(startBtn());

			expect(sent().flow).toBe('hotfix');
			expect(api.flows.getInWorkshop).not.toHaveBeenCalled();
			expect(api.configurations.list).not.toHaveBeenCalled();
		});

		it('sends the parameters overridden', async () => {
			open();
			await userEvent.type(await screen.findByLabelText(/^depth/), 'deep');
			await userEvent.click(startBtn());
			expect(sent().params).toEqual({ depth: 'deep' });
		});

		it('says skillsets travel only when changed', async () => {
			open();
			expect(
				await screen.findByText('Skillsets are sent only when you change them.')
			).toBeInTheDocument();
		});

		// A collaborator's rerun of a run with the owner's sets must not send
		// an empty list: untouched, the engine carries the original's.
		it('sends no skillsets while the run’s are untouched', async () => {
			open({ skillsets: [{ id: 's1', name: 'Rust', seq: 2, hash: 'abc' }] });
			expect(await screen.findByRole('checkbox', { name: /Rust/ })).toBeChecked();
			await userEvent.click(startBtn());
			expect(sent().skillsets).toBeUndefined();
		});

		it('sends an empty list when every skillset is cleared', async () => {
			open({ skillsets: [{ id: 's1', name: 'Rust', seq: 2, hash: 'abc' }] });
			await userEvent.click(await screen.findByRole('checkbox', { name: /Rust/ }));
			await userEvent.click(startBtn());
			expect(sent().skillsets).toEqual([]);
		});

		it('sends the run’s still ticked, re-pinned to their latest, with one of the starter’s added', async () => {
			vi.mocked(api.skillsets.list).mockResolvedValue([skillset('m1', 'Mine')]);
			open({ skillsets: [{ id: 's1', name: 'Rust', seq: 2, hash: 'abc' }] });
			await userEvent.click(await screen.findByRole('checkbox', { name: /Mine/ }));
			await userEvent.click(startBtn());
			expect(sent().skillsets).toEqual([{ id: 's1' }, { id: 'm1' }]);
		});
	});

	describe('attachments', () => {
		const file = new File(['notes'], 'notes.md', { type: 'text/markdown' });

		it('uploads them first and sends their ids', async () => {
			vi.mocked(api.files.upload).mockResolvedValue([{ id: 'a1' }] as never);
			open();

			await userEvent.upload(fileInput(), file);
			await userEvent.click(startBtn());

			expect(api.files.upload).toHaveBeenCalledExactlyOnceWith([file]);
			expect(sent().attachmentIds).toEqual(['a1']);
		});

		it('starts nothing when the upload fails', async () => {
			vi.mocked(api.files.upload).mockRejectedValue(new Error('too big'));
			const { props, onstarted } = open();

			await userEvent.upload(fileInput(), file);
			await userEvent.click(startBtn());

			expect(await screen.findByText('too big')).toBeInTheDocument();
			expect(api.runs.rerun).not.toHaveBeenCalled();
			expect(onstarted).not.toHaveBeenCalled();
			expect(props.open).toBe(true);
		});

		// The picker's dialog opens over this one.
		it('sends a picked artifact beside the uploads', async () => {
			vi.mocked(api.files.upload).mockResolvedValue([{ id: 'a1' }] as never);
			vi.mocked(api.files.fromSnapshots).mockResolvedValue([{ id: 'from-snap' }] as never);
			open();

			await userEvent.upload(fileInput(), file);
			await pickArtifact(/attach files for the new run/i, 'p1');
			await waitFor(() =>
				expect(screen.queryByRole('dialog', { name: 'Attach files' })).not.toBeInTheDocument()
			);
			await userEvent.click(startBtn());

			expect(api.files.fromSnapshots).toHaveBeenCalledExactlyOnceWith(['snap-1']);
			expect(sent().attachmentIds).toEqual(['a1', 'from-snap']);
		});

		it('closes only the picker on Escape, keeping this dialog', async () => {
			const { props } = open();
			await userEvent.click(screen.getByRole('button', { name: /attach files for the new run/i }));
			expect(screen.getByRole('dialog', { name: 'Attach files' })).toBeInTheDocument();

			await userEvent.keyboard('{Escape}');

			await waitFor(() =>
				expect(screen.queryByRole('dialog', { name: 'Attach files' })).not.toBeInTheDocument()
			);
			expect(props.open).toBe(true);
			expect(screen.getByRole('dialog', { name: 'New run from r_abcd' })).toBeInTheDocument();
		});
	});

	describe('a successful start', () => {
		it('closes, refreshes the fleet and hands over the new run', async () => {
			const { props, onstarted } = open();

			await userEvent.click(startBtn());

			await vi.waitFor(() => expect(onstarted).toHaveBeenCalledExactlyOnceWith('new-run-id'));
			expect(props.open).toBe(false);
			expect(fleet.refresh).toHaveBeenCalledOnce();
			await gone();
		});

		it('leaves no direction or files for next time', async () => {
			vi.mocked(api.files.upload).mockResolvedValue([{ id: 'a1' }] as never);
			const { props, onstarted } = open();
			await userEvent.type(direction(), 'try again');
			await userEvent.upload(fileInput(), new File(['x'], 'x.md'));
			await userEvent.click(startBtn());
			await vi.waitFor(() => expect(onstarted).toHaveBeenCalled());
			await gone();

			props.open = true;
			await tick();

			expect(direction()).toHaveValue('');
			expect(screen.queryByText('x.md')).not.toBeInTheDocument();
		});
	});

	describe('while starting', () => {
		it('holds the button, so one click is one run', async () => {
			const starting = deferred<string>();
			vi.mocked(api.runs.rerun).mockReturnValue(starting.promise);
			const { onstarted } = open();

			await userEvent.click(startBtn());

			expect(startBtn()).toBeDisabled();
			expect(startBtn()).toHaveAttribute('aria-busy', 'true');
			await userEvent.click(startBtn());
			expect(api.runs.rerun).toHaveBeenCalledOnce();

			starting.resolve('new-run-id');
			await vi.waitFor(() => expect(onstarted).toHaveBeenCalledOnce());
		});
	});

	describe('a failed start', () => {
		beforeEach(() => {
			vi.mocked(api.runs.rerun).mockRejectedValueOnce(new Error('no capacity'));
		});

		it('stays open with the reason and the draft', async () => {
			const { props, onstarted } = open();
			await userEvent.type(direction(), 'try again');

			await userEvent.click(startBtn());

			expect(await screen.findByText('no capacity')).toBeInTheDocument();
			expect(props.open).toBe(true);
			expect(direction()).toHaveValue('try again');
			expect(onstarted).not.toHaveBeenCalled();
			expect(fleet.refresh).not.toHaveBeenCalled();
		});

		it('offers the button again and clears the reason on the next try', async () => {
			const { onstarted } = open();
			await userEvent.click(startBtn());
			await screen.findByText('no capacity');
			expect(startBtn()).toBeEnabled();

			await userEvent.click(startBtn());

			await vi.waitFor(() => expect(onstarted).toHaveBeenCalledWith('new-run-id'));
			expect(screen.queryByText('no capacity')).not.toBeInTheDocument();
		});
	});

	describe('Cancel', () => {
		it('closes without starting anything', async () => {
			const { props } = open();

			await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));

			expect(props.open).toBe(false);
			await gone();
			expect(api.runs.rerun).not.toHaveBeenCalled();
		});

		it('opens again with no overrides', async () => {
			const { props } = open();
			await userEvent.type(await screen.findByLabelText(/^depth/), 'deep');
			expect(screen.getByText('1 change')).toBeInTheDocument();

			await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
			await gone();
			props.open = true;
			await tick();

			await screen.findByLabelText(/^depth/);
			expect(screen.queryByText('1 change')).not.toBeInTheDocument();
			await userEvent.click(startBtn());
			expect(sent().params).toBeUndefined();
		});

		it('opens again with the run’s skillsets, undoing what was cleared', async () => {
			const { props } = open({ skillsets: [{ id: 's1', name: 'Rust', seq: 2, hash: 'abc' }] });
			await userEvent.click(await screen.findByRole('checkbox', { name: /Rust/ }));

			await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
			await gone();
			props.open = true;
			await tick();

			expect(await screen.findByRole('checkbox', { name: /Rust/ })).toBeChecked();
		});
	});

	// Each opening starts as the original ran, with no overrides; the last
	// failure stays behind for no opening.
	it('opens again as the original ran', async () => {
		const { props } = open();
		await choice(/Fast builder/);
		await userEvent.click(await choice('A flow by hand…'));
		await flowPicker();

		await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		await gone();
		props.open = true;
		await tick();

		expect(await choice(/As the original ran/)).toBeChecked();
		expect(screen.queryByRole('combobox', { name: 'Flow' })).not.toBeInTheDocument();
	});

	it('forgets the last failure when it opens again', async () => {
		vi.mocked(api.runs.rerun).mockRejectedValueOnce(new Error('no capacity'));
		const { props } = open();
		await userEvent.click(startBtn());
		await screen.findByText('no capacity');

		await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		await gone();
		props.open = true;
		await tick();

		expect(screen.queryByText('no capacity')).not.toBeInTheDocument();
	});
});
