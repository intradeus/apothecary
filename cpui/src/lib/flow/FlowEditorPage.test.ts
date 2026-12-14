import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { session } from '$lib/app/session.svelte';
import type { Flow, FlowValidation, Me } from '$lib/domain';
import type { FlowDoc } from '$lib/domain/flowdoc';
import { confirmState } from '$lib/ui/confirm.svelte';
import {
	aFlow,
	anAgent,
	answer,
	aSequence,
	aStage,
	aVersion,
	fill,
	MAIN_PHASE,
	pick,
	retype
} from '$test/fixtures/flow.svelte';
import { asPhone, deferred } from '$test/helpers';
import FlowEditorPage from './FlowEditorPage.svelte';
import AssistantStub from '$test/fixtures/AssistantStub.svelte';

// The assistant's page mode, as the shell would hold it beside the page.
beforeEach(() => void render(AssistantStub));

vi.mock('@xyflow/svelte', () => import('$test/fixtures/xyflow.svelte'));
vi.mock('$lib/flow/YamlEditor.svelte', () => import('$test/fixtures/YamlEditorStub.svelte'));
vi.mock('$lib/api', () => ({
	api: {
		flows: {
			get: vi.fn(),
			versions: vi.fn(),
			validate: vi.fn(),
			schema: vi.fn(),
			save: vi.fn(),
			version: vi.fn(),
			getInWorkshop: vi.fn(),
			workshopVersions: vi.fn()
		},
		system: { actions: vi.fn(), signals: vi.fn() }
	}
}));

const plainDoc = (over: Partial<FlowDoc> = {}): FlowDoc => ({
	name: 'builder',
	parameters: {},
	stages: [aStage('build', 'command', { on_success: 'done' })],
	phases: [{ ...MAIN_PHASE }],
	...over
});
const validated = (
	doc: FlowDoc | undefined,
	over: Partial<FlowValidation> = {}
): FlowValidation => ({
	ok: true,
	errors: [],
	warnings: [],
	doc,
	stages: doc?.stages.length,
	parameters: [],
	refs: [],
	phases: [],
	...over
});

async function setup(doc: FlowDoc = plainDoc(), flow: Partial<Flow> = {}) {
	vi.mocked(api.flows.get).mockResolvedValue(aFlow(flow));
	vi.mocked(api.flows.validate).mockImplementation(async () => validated(structuredClone(doc)));
	render(FlowEditorPage, { name: 'builder' });
	await screen.findByText('nothing selected');
	return doc;
}

const inspector = () => screen.getByRole('complementary');
const clickNode = (id: string) =>
	userEvent.click(screen.getByRole('button', { name: `node ${id}` }));
const backspace = () => userEvent.keyboard('{Backspace}');
const nodeIds = () => screen.getAllByTestId('node').map((n) => n.dataset.node);
const blur = () => (document.activeElement as HTMLElement | null)?.blur();

describe('FlowEditorPage', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		session.me = { user: { id: 'u1', handle: 'ada', name: 'Ada', role: 'member' } } as Me;
		vi.mocked(api.flows.versions).mockResolvedValue([]);
		vi.mocked(api.flows.schema).mockResolvedValue({ type: 'object' });
		vi.mocked(api.system.actions).mockResolvedValue([]);
		vi.mocked(api.system.signals).mockResolvedValue([]);
	});
	afterEach(() => confirmState.settle(false));

	describe('loading', () => {
		it('holds a skeleton until the flow is in', () => {
			vi.mocked(api.flows.get).mockReturnValue(deferred<Flow>().promise);
			render(FlowEditorPage, { name: 'builder' });
			expect(document.querySelector('[aria-busy="true"]')).toBeInTheDocument();
			expect(screen.queryByTestId('node')).not.toBeInTheDocument();
		});

		it('offers a retry when it cannot load, and recovers', async () => {
			vi.mocked(api.flows.get).mockRejectedValueOnce(new Error('engine down'));
			vi.mocked(api.flows.validate).mockResolvedValue(validated(plainDoc()));
			render(FlowEditorPage, { name: 'builder' });
			expect(await screen.findByRole('alert')).toHaveTextContent('Something went wrong');
			expect(screen.getByText('engine down')).toBeInTheDocument();

			vi.mocked(api.flows.get).mockResolvedValue(aFlow());
			await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
			await waitFor(() => expect(screen.getAllByTestId('node').length).toBeGreaterThan(0));
			expect(screen.queryByRole('alert')).not.toBeInTheDocument();
		});

		it('shows the graph beside the flow’s panel', async () => {
			await setup();
			expect(nodeIds()).toContain('build');
			expect(inspector()).toHaveTextContent('nothing selected');
			expect(api.flows.get).toHaveBeenCalledExactlyOnceWith('builder');
		});

		it('says a template is one', async () => {
			await setup(plainDoc(), { builtin: true });
			expect(screen.getByText('Built-in template.')).toBeInTheDocument();
		});

		it('opens on the YAML of a flow that does not parse', async () => {
			vi.mocked(api.flows.get).mockResolvedValue(aFlow({ yaml: 'nope: [' }));
			vi.mocked(api.flows.validate).mockResolvedValue(
				validated(undefined, { ok: false, errors: ['flow:1: bad'] })
			);
			render(FlowEditorPage, { name: 'builder' });
			expect(await screen.findByRole('textbox', { name: 'Flow YAML' })).toHaveValue('nope: [');
		});
	});

	describe('selecting', () => {
		it('opens a stage’s panel from the canvas', async () => {
			await setup();
			await clickNode('build');
			await waitFor(() => expect(inspector()).toHaveTextContent('Run if'));
		});

		it('goes back to the flow on the bare canvas', async () => {
			await setup();
			await clickNode('build');
			await waitFor(() => expect(inspector()).toHaveTextContent('Run if'));
			await userEvent.click(screen.getByRole('button', { name: 'pane' }));
			await waitFor(() => expect(inspector()).not.toHaveTextContent('Run if'));
		});

		it('leaves a trail from panel to panel', async () => {
			await setup(plainDoc({ schemas: [{ name: 'plan', json_schema: {} }] }));
			await userEvent.click(screen.getByRole('button', { name: 'plan' }));
			await waitFor(() => expect(inspector()).toHaveTextContent('Named by'));
			await userEvent.click(screen.getByRole('button', { name: /The formula/ }));
			await waitFor(() => expect(inspector()).not.toHaveTextContent('Named by'));
		});
	});

	describe('an edit', () => {
		it('marks the flow unsaved, and redraws the canvas', async () => {
			await setup();
			await clickNode('build');
			const add = await screen.findByLabelText('Id');
			await fill(add, 'compile');
			await userEvent.tab();
			expect(await screen.findByText('Unsaved changes')).toBeInTheDocument();
			await waitFor(() => expect(nodeIds()).toContain('compile'));
		});
	});

	describe('Delete and Backspace', () => {
		it('delete the selected stage, after asking', async () => {
			await setup(
				plainDoc({ stages: [aStage('build', 'command', { on_success: 'ship' }), aStage('ship')] })
			);
			await clickNode('ship');
			await waitFor(() => expect(inspector()).toHaveTextContent('Run if'));
			blur();
			await backspace();
			expect((await answer(true)).title).toBe('Delete stage ship?');
			await waitFor(() => expect(screen.getByText('Unsaved changes')).toBeInTheDocument());
			await waitFor(() => expect(inspector()).not.toHaveTextContent('Run if'));
		});

		it('delete the selected schema', async () => {
			await setup(plainDoc({ schemas: [{ name: 'plan', json_schema: {} }] }));
			await userEvent.click(screen.getByRole('button', { name: 'plan' }));
			await waitFor(() => expect(inspector()).toHaveTextContent('Named by'));
			blur();
			await userEvent.keyboard('{Delete}');
			expect((await answer(true)).title).toBe('Delete schema plan?');
			await waitFor(() =>
				expect(screen.queryByRole('button', { name: 'plan' })).not.toBeInTheDocument()
			);
		});

		it('refuse a schema a port names, asking nothing', async () => {
			await setup(
				plainDoc({
					schemas: [{ name: 'plan', json_schema: {} }],
					agents: [anAgent('a', { outputs: [{ name: 'o', schema: 'plan' }] })]
				})
			);
			await userEvent.click(screen.getByRole('button', { name: 'plan' }));
			await waitFor(() => expect(inspector()).toHaveTextContent('Named by'));
			blur();
			await backspace();
			await Promise.resolve();
			expect(confirmState.current).toBeNull();
			expect(inspector()).toHaveTextContent('Named by');
			expect(screen.queryByText('Unsaved changes')).not.toBeInTheDocument();
		});

		it('leave a selection alone while a field is being typed in', async () => {
			await setup();
			await clickNode('build');
			const field = await screen.findByLabelText('Description');
			await userEvent.click(field);
			await backspace();
			expect(confirmState.current).toBeNull();
		});

		it('leave a selection alone in the schema’s editor', async () => {
			await setup(plainDoc({ schemas: [{ name: 'plan', json_schema: {} }] }));
			await userEvent.click(screen.getByRole('button', { name: 'plan' }));
			await userEvent.click(await screen.findByRole('textbox', { name: 'JSON Schema' }));
			await backspace();
			expect(confirmState.current).toBeNull();
		});

		it('do nothing with nothing selected', async () => {
			await setup();
			blur();
			await backspace();
			expect(confirmState.current).toBeNull();
		});

		it('do nothing off the graph tab', async () => {
			await setup(plainDoc({ agents: [anAgent('planner')] }));
			await clickNode('build');
			await userEvent.click(screen.getByRole('radio', { name: 'Agents' }));
			blur();
			await backspace();
			expect(confirmState.current).toBeNull();
		});

		// The app's dropdown is a button: Backspace on one, after the type-ahead
		// say, must not reach the stage selected behind it.
		it('leave a selection alone on a dropdown', async () => {
			await setup();
			await clickNode('build');
			const field = await screen.findByRole('combobox', { name: 'Run if' });
			field.focus();
			await backspace();
			expect(confirmState.current).toBeNull();
		});
	});

	// Esc on a dropdown is the dropdown's, as Backspace is.
	it('keeps the panel open when Esc lands on a dropdown', async () => {
		await setup();
		await clickNode('build');
		const field = await screen.findByRole('combobox', { name: 'Run if' });
		field.focus();
		await userEvent.keyboard('{Escape}');
		expect(screen.getByRole('combobox', { name: 'Run if' })).toBeInTheDocument();
	});

	describe('saving', () => {
		const dirty = async () => {
			await clickNode('build');
			await fill(await screen.findByLabelText('Description'), 'x');
			await screen.findByText('Unsaved changes');
		};

		it.each([
			['⌘S', { metaKey: true }],
			['Ctrl+S', { ctrlKey: true }]
		])('saves on %s, holding back the browser’s own', async (_, mod) => {
			await setup();
			await dirty();
			vi.mocked(api.flows.save).mockResolvedValue({
				flow: aFlow({ hash: 'ffff0000' }),
				problems: []
			});
			const notPrevented = await fireEvent.keyDown(window, { key: 's', ...mod });
			expect(notPrevented).toBe(false);
			await waitFor(() => expect(api.flows.save).toHaveBeenCalledOnce());
			expect(vi.mocked(api.flows.save).mock.calls[0][0]).toBe('builder');
			await waitFor(() => expect(screen.queryByText('Unsaved changes')).not.toBeInTheDocument());
		});

		it('lists the configurations the save left with a problem, each to its workshop', async () => {
			await setup();
			await dirty();
			vi.mocked(api.flows.save).mockResolvedValue({
				flow: aFlow({ hash: 'ffff0000' }),
				problems: [
					{
						projectId: 'p1',
						projectName: 'apothecary',
						configurationId: 'c1',
						name: 'Fast builder',
						problem: 'parameter reviewer_model is unbound'
					}
				]
			});
			await fireEvent.keyDown(window, { key: 's', metaKey: true });
			expect(
				await screen.findByText('Saved. 1 configuration now has a problem:')
			).toBeInTheDocument();
			expect(screen.getByRole('link', { name: 'apothecary / Fast builder' })).toHaveAttribute(
				'href',
				'/w/p1?tab=configurations'
			);
			expect(screen.getByText(/parameter reviewer_model is unbound/)).toBeInTheDocument();
		});

		it('saves nothing with nothing changed', async () => {
			await setup();
			await fireEvent.keyDown(window, { key: 's', metaKey: true });
			expect(api.flows.save).not.toHaveBeenCalled();
		});
	});

	describe('a sequence beside the flow', () => {
		const doc = () =>
			plainDoc({
				sequences: [aSequence('lint', [aStage('fmt', 'command', { phase: undefined })])],
				stages: [aStage('run', 'sequence', { sequence: 'lint', on_success: 'done' })]
			});
		const pane = () => screen.findByRole('region', { name: 'Sequence lint' });

		it('opens from its stage', async () => {
			await setup(doc());
			await clickNode('run');
			expect(await pane()).toBeInTheDocument();
		});

		it('closes on Esc', async () => {
			await setup(doc());
			await clickNode('run');
			await pane();
			blur();
			await userEvent.keyboard('{Escape}');
			await waitFor(() =>
				expect(screen.queryByRole('region', { name: 'Sequence lint' })).not.toBeInTheDocument()
			);
		});

		it('stays on an Esc pressed in a field', async () => {
			await setup(doc());
			await clickNode('run');
			await pane();
			await userEvent.click(await screen.findByLabelText('Description'));
			await userEvent.keyboard('{Escape}');
			expect(await pane()).toBeInTheDocument();
		});
	});

	describe('its tabs', () => {
		it('shows the agents, and opens a stage back on the graph', async () => {
			await setup(
				plainDoc({
					agents: [anAgent('planner')],
					stages: [aStage('plan', 'agent', { agent: 'planner' })]
				})
			);
			await userEvent.click(screen.getByRole('radio', { name: 'Agents' }));
			expect(
				await screen.findByRole('navigation', { name: 'The flow’s agents' })
			).toBeInTheDocument();
			expect(screen.queryByRole('complementary')).not.toBeInTheDocument();

			await userEvent.click(screen.getByRole('button', { name: 'plan' }));
			await waitFor(() => expect(inspector()).toHaveTextContent('Run if'));
		});

		it('opens an agent from a stage on its tab', async () => {
			await setup(
				plainDoc({
					agents: [anAgent('planner')],
					stages: [aStage('plan', 'agent', { agent: 'planner' })]
				})
			);
			await clickNode('plan');
			await userEvent.click(await screen.findByRole('button', { name: 'Edit agent planner' }));
			expect(
				await screen.findByRole('navigation', { name: 'The flow’s agents' })
			).toBeInTheDocument();
		});

		it('gives the YAML editor its text, its schema and the parser', async () => {
			await setup();
			await userEvent.click(screen.getByRole('radio', { name: 'YAML' }));
			const editor = await screen.findByRole('textbox', { name: 'Flow YAML' });
			expect(editor).toHaveValue('name: builder\n');
			expect(editor).toHaveAttribute('data-check', 'yes');
			await waitFor(() => expect(editor).toHaveAttribute('data-schema', 'loaded'));
		});

		it('re-reads the document leaving the YAML', async () => {
			await setup();
			await userEvent.click(screen.getByRole('radio', { name: 'YAML' }));
			await screen.findByRole('textbox', { name: 'Flow YAML' });
			await userEvent.click(screen.getByRole('radio', { name: 'Graph' }));
			await waitFor(() => expect(nodeIds()).toContain('build'));
		});
	});

	describe('its side column', () => {
		it('swaps the inspector for the versions and back', async () => {
			vi.mocked(api.flows.versions).mockResolvedValue([aVersion('abcdef0123456789')]);
			await setup();
			await userEvent.click(screen.getByRole('button', { name: /Versions/ }));
			expect(await screen.findByRole('button', { name: 'Close versions' })).toBeInTheDocument();
			expect(inspector()).not.toHaveTextContent('nothing selected');

			await userEvent.click(screen.getByRole('button', { name: 'Close versions' }));
			await waitFor(() => expect(inspector()).toHaveTextContent('nothing selected'));
		});
	});

	describe('cloning', () => {
		it('asks for a name, refusing the flow’s own', async () => {
			await setup();
			await userEvent.click(screen.getByRole('button', { name: 'Clone' }));
			const dialog = await screen.findByRole('dialog', { name: 'Clone builder' });
			expect(dialog).toBeInTheDocument();
			expect(screen.getByLabelText('Name')).toHaveValue('builder-copy');
			await fill(screen.getByLabelText('Name'), 'builder');
			expect(screen.getByRole('button', { name: 'Clone & open' })).toBeDisabled();
		});

		it('closes on Cancel', async () => {
			await setup();
			await userEvent.click(screen.getByRole('button', { name: 'Clone' }));
			await screen.findByRole('dialog');
			await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
			await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
		});
	});

	it('shows a notice until it is dismissed', async () => {
		const version = aVersion('0011223344556677');
		vi.mocked(api.flows.versions).mockResolvedValue([version]);
		vi.mocked(api.flows.version).mockResolvedValue(version as never);
		await setup();
		await userEvent.click(screen.getByRole('button', { name: /Versions/ }));
		await userEvent.click(await screen.findByRole('button', { name: 'Load into editor' }));
		expect(await screen.findByText(/Loaded @00112233 into the editor/)).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: /Dismiss/i }));
		await waitFor(() => expect(screen.queryByText(/Loaded @00112233/)).not.toBeInTheDocument());
	});

	it('picks routes through the real panels', async () => {
		await setup(
			plainDoc({ stages: [aStage('a', 'command', { on_success: 'done' }), aStage('b')] })
		);
		await clickNode('a');
		await screen.findByLabelText('Id');
		await pick(/^success:/, 'b');
		await screen.findByText('Unsaved changes');
	});

	describe('the assistant', () => {
		const fillButton = () => screen.getByRole('button', { name: 'Fill with the assistant' });
		const modal = () => screen.queryByRole('region', { name: 'Fill assistant' });
		const offer = async (yaml: string) => {
			const fill = screen.getByRole('textbox', { name: 'fill' });
			await userEvent.clear(fill);
			fill.focus();
			await userEvent.paste(JSON.stringify({ yaml }));
			await userEvent.click(screen.getByRole('button', { name: 'offer the fill' }));
		};
		const readPage = async () => {
			await userEvent.click(screen.getByRole('button', { name: 'read the page' }));
			return JSON.parse(screen.getByRole('status', { name: 'page state' }).textContent!);
		};

		it('opens on the flow, reads it as it stands, fills its text unsaved and undoes', async () => {
			await setup();
			expect(modal()).not.toBeInTheDocument();
			await userEvent.click(fillButton());
			// A flow is the person's own: its session names no workshop.
			expect(modal()!.dataset).toMatchObject({ kind: 'flow', subject: 'builder', workshop: '' });

			const read = await readPage();
			expect(read.yaml).toContain('name: builder');
			expect(read.errors).toEqual([]);
			expect(read.params).toBeUndefined();

			await offer('name: builder\nstages: {}\n');
			expect(await screen.findByRole('textbox', { name: 'Flow YAML' })).toHaveValue(
				'name: builder\nstages: {}\n'
			);
			expect(screen.getByText('Filled: yaml')).toBeInTheDocument();
			expect(screen.getByText('Unsaved changes')).toBeInTheDocument();
			expect(api.flows.save).not.toHaveBeenCalled();

			await userEvent.click(screen.getByRole('button', { name: 'Undo' }));
			expect(screen.getByRole('textbox', { name: 'Flow YAML' })).toHaveValue(read.yaml);
			expect(screen.queryByText('Filled: yaml')).not.toBeInTheDocument();
		});

		it('reads the parser’s errors with the text', async () => {
			await setup();
			vi.mocked(api.flows.validate).mockResolvedValue(
				validated(undefined, { ok: false, errors: ['no stages'] })
			);
			await userEvent.click(screen.getByRole('button', { name: /^Validate/ }));
			await userEvent.click(fillButton());
			const read = await readPage();
			expect(read.errors).toEqual(['no stages']);
		});

		it('has nothing to undo once the flow is saved', async () => {
			await setup();
			await userEvent.click(fillButton());
			await offer('name: builder\nstages: {}\n');
			expect(screen.getByText('Filled: yaml')).toBeInTheDocument();
			vi.mocked(api.flows.save).mockResolvedValue({
				flow: aFlow({ hash: 'ffff0000' }),
				problems: []
			});
			await fireEvent.keyDown(window, { key: 's', ctrlKey: true });
			await waitFor(() => expect(api.flows.save).toHaveBeenCalledOnce());
			await waitFor(() => expect(screen.queryByText('Filled: yaml')).not.toBeInTheDocument());
		});

		it('takes a change the assistant proposed from a run, once, with its undo', async () => {
			sessionStorage.setItem('apothecary.flowFill..builder', 'name: builder\nstages: {}\n');
			vi.mocked(api.flows.get).mockResolvedValue(aFlow());
			vi.mocked(api.flows.validate).mockImplementation(async () => validated(plainDoc()));
			render(FlowEditorPage, { name: 'builder' });
			// Taken once the flow has loaded whole: the YAML tab holding it,
			// marked with its Undo, and nothing opened.
			expect(await screen.findByText('Filled: yaml')).toBeInTheDocument();
			expect(screen.getByRole('radio', { name: 'YAML' })).toHaveAttribute('aria-checked', 'true');
			expect(modal()).not.toBeInTheDocument();
			expect(sessionStorage.getItem('apothecary.flowFill..builder')).toBeNull();
			await userEvent.click(fillButton());
			expect((await readPage()).yaml).toBe('name: builder\nstages: {}\n');
			await userEvent.click(screen.getByRole('button', { name: 'Undo' }));
			expect(screen.queryByText('Filled: yaml')).not.toBeInTheDocument();
			expect((await readPage()).yaml).not.toBe('name: builder\nstages: {}\n');
		});

		it('keeps a handed-off change through a failed load, and fills it once Retry loads', async () => {
			sessionStorage.setItem('apothecary.flowFill..builder', 'name: builder\nstages: {}\n');
			vi.mocked(api.flows.get).mockRejectedValueOnce(new Error('engine down'));
			vi.mocked(api.flows.validate).mockImplementation(async () => validated(plainDoc()));
			render(FlowEditorPage, { name: 'builder' });
			expect(await screen.findByRole('alert')).toBeInTheDocument();
			expect(sessionStorage.getItem('apothecary.flowFill..builder')).toBe(
				'name: builder\nstages: {}\n'
			);
			expect(screen.queryByText('Filled: yaml')).not.toBeInTheDocument();

			vi.mocked(api.flows.get).mockResolvedValue(aFlow());
			await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
			expect(await screen.findByText('Filled: yaml')).toBeInTheDocument();
			expect(sessionStorage.getItem('apothecary.flowFill..builder')).toBeNull();
			expect(api.flows.save).not.toHaveBeenCalled();
			await userEvent.click(fillButton());
			expect((await readPage()).yaml).toBe('name: builder\nstages: {}\n');
			await userEvent.click(screen.getByRole('button', { name: 'Undo' }));
			expect(screen.queryByText('Filled: yaml')).not.toBeInTheDocument();
		});
	});

	describe('read through a workshop', () => {
		it('shows the owner’s flow read-only, with its stages, and offers no assistant', async () => {
			vi.mocked(api.flows.getInWorkshop).mockResolvedValue(aFlow());
			vi.mocked(api.flows.workshopVersions).mockResolvedValue([]);
			vi.mocked(api.flows.validate).mockImplementation(async () => validated(plainDoc()));
			render(FlowEditorPage, { name: 'builder', workshop: 'p1' });
			await screen.findByText('nothing selected');
			expect(api.flows.getInWorkshop).toHaveBeenCalledWith('p1', 'builder');
			expect(nodeIds()).toContain('build');
			expect(screen.getByText(/You can read it here; only its owner edits it/)).toBeInTheDocument();
			expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
			expect(
				screen.queryByRole('button', { name: 'Fill with the assistant' })
			).not.toBeInTheDocument();
		});
	});

	describe('on a phone', () => {
		async function phone(doc: FlowDoc = plainDoc()) {
			asPhone();
			vi.mocked(api.flows.get).mockResolvedValue(aFlow());
			// A copy of this realm (structuredClone's is Node's): deep $state,
			// as the editor's document is in a browser.
			vi.mocked(api.flows.validate).mockImplementation(async () =>
				validated(JSON.parse(JSON.stringify(doc)) as FlowDoc)
			);
			render(FlowEditorPage, { name: 'builder' });
			return screen.findByRole('region', { name: 'The flow’s stages' });
		}

		it('lists the stages in place of the canvas, and opens one in a sheet', async () => {
			const list = await phone();
			expect(screen.queryByTestId('node')).not.toBeInTheDocument();
			expect(screen.queryByRole('complementary')).not.toBeInTheDocument();

			await userEvent.click(within(list).getByRole('button', { name: /build/ }));
			const sheet = await screen.findByRole('dialog', { name: 'Settings' });
			expect(within(sheet).getByDisplayValue('build')).toBeInTheDocument();

			await userEvent.click(within(sheet).getByRole('button', { name: 'Close' }));
			await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
		});

		it('edits a stage in the sheet, goes into its sequence and back, and closes on Esc', async () => {
			const list = await phone(
				plainDoc({
					stages: [aStage('run-lint', 'sequence', { sequence: 'lint', on_success: 'done' })],
					sequences: [aSequence('lint', [aStage('fmt', 'command', { on_success: 'done' })])]
				})
			);
			await userEvent.click(within(list).getByRole('button', { name: /run-lint/ }));
			const sheet = await screen.findByRole('dialog', { name: 'Settings' });
			expect(screen.getByRole('button', { name: /^Save/ })).toBeDisabled();
			await userEvent.type(within(sheet).getByLabelText('Description'), 'Lints');
			expect(screen.getByRole('button', { name: /^Save/ })).toBeEnabled();

			const id = within(sheet).getByDisplayValue('run-lint');
			await retype(id, 'lint-all');
			await waitFor(() => expect(within(list).getByText('lint-all')).toBeInTheDocument());

			// The panel the rename left may still be fading out: the live one is last.
			await userEvent.click(
				within(sheet).getAllByRole('button', { name: 'Edit sequence' }).at(-1)!
			);
			const back = await within(sheet).findByRole('button', { name: /stage lint-all/ });
			await userEvent.click(back);
			await waitFor(() => expect(within(sheet).getByDisplayValue('lint-all')).toBeInTheDocument());

			await userEvent.keyboard('{Escape}');
			await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
		});

		it('opens the flow’s settings, and closes them on another tab', async () => {
			const list = await phone();
			await userEvent.click(within(list).getByRole('button', { name: /The flow’s settings/ }));
			expect(await screen.findByRole('dialog', { name: 'Settings' })).toHaveTextContent(
				'nothing selected'
			);
			await userEvent.click(screen.getByRole('radio', { name: 'YAML' }));
			await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
		});

		it('shows the versions in the list’s place, one at a time', async () => {
			const list = await phone();
			await userEvent.click(screen.getByRole('button', { name: 'More actions' }));
			await userEvent.click(screen.getByRole('menuitem', { name: /Versions/ }));
			await screen.findByRole('button', { name: 'Close versions' });
			expect(list).not.toBeVisible();

			await userEvent.click(screen.getByRole('button', { name: 'Close versions' }));
			await waitFor(() => expect(list).toBeVisible());
		});
	});
});
