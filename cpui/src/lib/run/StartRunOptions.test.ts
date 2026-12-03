import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { createRawSnippet, flushSync } from 'svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { Flow, Model, OpenMergeRequest, SkillsetRef } from '$lib/domain';
import { aFlow, anOpenMr, aParam, bound, settled } from '$test/fixtures/run-components';
import { deferred } from '$test/helpers';
import StartRunOptions from './StartRunOptions.svelte';

vi.mock('$lib/api', () => ({
	api: {
		flows: { getInWorkshop: vi.fn() },
		projects: { harnesses: vi.fn(), harnessModels: vi.fn(), mergeRequests: vi.fn() },
		skillsets: { list: vi.fn(), versions: vi.fn() }
	}
}));

// Every prop a test writes or reads back is listed, so `bound` binds it.
const defaults = {
	projectId: 'p1',
	flowName: 'builder',
	params: {} as Record<string, string>,
	mr: 0,
	ready: true,
	skillsets: undefined as SkillsetRef[] | undefined,
	baseSkillsets: [] as { id: string; name: string }[],
	open: false
};

type Props = typeof defaults & {
	askMR?: boolean;
	under?: Record<string, string>;
	layer?: 'configuration' | 'run' | 'flow';
	layerId?: string;
};

function mount(over: Partial<Props> & Record<string, unknown> = {}) {
	const props = bound<Props>({ ...defaults, ...over });
	render(StartRunOptions, { props });
	return props;
}
const flowIs = (over: Partial<Flow>) =>
	vi.mocked(api.flows.getInWorkshop).mockResolvedValue(aFlow(over));
const openMrs = (...list: OpenMergeRequest[]) =>
	vi.mocked(api.projects.mergeRequests).mockResolvedValue(list.map((mr) => ({ mr, runs: 0 })));
const onMrFlow = { operatesOn: 'merge_request' } as Partial<Flow>;
const loaded = () => screen.findByText(/Change the|Starts on the flow’s own/);
const customize = () => screen.getByText('Customize').closest('details')!;
const aSet = (id: string, name: string) =>
	({ id, name, description: '', headSeq: 1, skillIds: [] }) as never;

describe('StartRunOptions', () => {
	beforeEach(() => {
		vi.resetAllMocks();
		flowIs({});
		vi.mocked(api.projects.harnesses).mockResolvedValue([]);
		vi.mocked(api.projects.harnessModels).mockResolvedValue([]);
		vi.mocked(api.projects.mergeRequests).mockResolvedValue([]);
		vi.mocked(api.skillsets.list).mockResolvedValue([]);
		vi.mocked(api.skillsets.versions).mockResolvedValue([]);
	});

	describe('Customize', () => {
		it('is closed by default', async () => {
			mount();
			await loaded();
			expect(customize()).not.toHaveAttribute('open');
		});

		it('opens by itself when asked to (a problem, a flow by hand)', async () => {
			mount({ open: true });
			await loaded();
			expect(customize()).toHaveAttribute('open');
		});

		it('opens once the reason arrives', async () => {
			const props = mount();
			await loaded();
			flushSync(() => (props.open = true));
			await waitFor(() => expect(customize()).toHaveAttribute('open'));
		});

		it('renders what it is given above and below the fields', async () => {
			const snippet = (text: string) =>
				createRawSnippet(() => ({ render: () => `<p>${text}</p>` }));
			mount({ top: snippet('the flow picker'), bottom: snippet('save as') });
			await loaded();
			expect(screen.getByText('the flow picker')).toBeInTheDocument();
			expect(screen.getByText('save as')).toBeInTheDocument();
		});

		it('shows only the top while no flow is chosen', async () => {
			const snippet = createRawSnippet(() => ({ render: () => '<p>the flow picker</p>' }));
			mount({ flowName: '', top: snippet });
			expect(screen.getByText('the flow picker')).toBeInTheDocument();
			expect(screen.queryByText('Skillsets')).not.toBeInTheDocument();
			expect(api.flows.getInWorkshop).not.toHaveBeenCalled();
		});
	});

	describe('loading the flow', () => {
		it('shows no fields until the flow is known', () => {
			vi.mocked(api.flows.getInWorkshop).mockReturnValue(deferred<Flow>().promise);
			mount();
			expect(screen.queryByText('Skillsets')).not.toBeInTheDocument();
		});

		it('asks the workshop for the flow it is given', async () => {
			mount({ flowName: 'hotfix' });
			await loaded();
			expect(api.flows.getInWorkshop).toHaveBeenCalledExactlyOnceWith('p1', 'hotfix');
		});

		it('says why when the flow cannot be read', async () => {
			vi.mocked(api.flows.getInWorkshop).mockRejectedValue(new Error('gone'));
			mount();
			expect(
				await screen.findByText('Couldn’t load the flow’s parameters: gone')
			).toBeInTheDocument();
		});

		it('clears that once a flow loads, or none is chosen', async () => {
			vi.mocked(api.flows.getInWorkshop).mockRejectedValueOnce(new Error('gone'));
			const props = mount();
			await screen.findByText(/Couldn’t load/);

			flushSync(() => (props.flowName = 'hotfix'));
			await loaded();
			expect(screen.queryByText(/Couldn’t load/)).not.toBeInTheDocument();

			flushSync(() => (props.flowName = ''));
			await settled();
			expect(screen.queryByText(/Couldn’t load/)).not.toBeInTheDocument();
		});

		it('ignores the answer for a flow no longer chosen', async () => {
			const slow = deferred<Flow>();
			vi.mocked(api.flows.getInWorkshop).mockImplementation((_, name) =>
				name === 'slow'
					? slow.promise
					: Promise.resolve(aFlow({ parameters: [aParam({ name: 'fresh' })] }))
			);
			const props = mount({ flowName: 'slow' });

			flushSync(() => (props.flowName = 'quick'));
			await screen.findByLabelText(/^fresh/);

			slow.resolve(aFlow({ parameters: [aParam({ name: 'stale' })] }));
			await settled();

			expect(screen.getByLabelText(/^fresh/)).toBeInTheDocument();
			expect(screen.queryByLabelText(/^stale/)).not.toBeInTheDocument();
		});

		it('ignores the failure of a flow no longer chosen', async () => {
			const slow = deferred<Flow>();
			vi.mocked(api.flows.getInWorkshop).mockImplementation((_, name) =>
				name === 'slow' ? slow.promise : Promise.resolve(aFlow())
			);
			const props = mount({ flowName: 'slow' });

			flushSync(() => (props.flowName = 'quick'));
			await loaded();

			slow.reject(new Error('gone'));
			await settled();

			expect(screen.queryByText(/Couldn’t load/)).not.toBeInTheDocument();
		});
	});

	describe('the layer underneath', () => {
		const depth = { parameters: [aParam({ name: 'depth', default: 'shallow' })] };

		it('shows the configuration’s values', async () => {
			flowIs(depth);
			mount({ under: { depth: 'deep' } });
			expect(await screen.findByText('configuration: deep')).toBeInTheDocument();
			expect(screen.getByText(/Change the configuration’s values/)).toBeInTheDocument();
		});

		it('falls back to the flow’s default where the layer says nothing', async () => {
			flowIs(depth);
			mount();
			expect(await screen.findByText('flow default: shallow')).toBeInTheDocument();
		});

		it('shows the run a rerun comes from', async () => {
			flowIs(depth);
			mount({ under: { depth: 'medium' }, layer: 'run' });
			expect(await screen.findByText('this run: medium')).toBeInTheDocument();
			expect(
				screen.getByText(/Change what the run you are starting from used/)
			).toBeInTheDocument();
		});

		it('says a flow by hand starts on its own defaults', async () => {
			mount({ layer: 'flow' });
			expect(
				await screen.findByText('Starts on the flow’s own defaults, with your skillsets.')
			).toBeInTheDocument();
		});
	});

	describe('parameters', () => {
		it('lists the engine’s parameters first, then the flow’s own', async () => {
			flowIs({
				parameters: [
					aParam({ name: 'depth' }),
					aParam({ name: 'max_turns', type: 'int', known: true, default: '10' }),
					aParam({ name: 'timeout', known: true, default: '1h' })
				]
			});
			const { container } = render(StartRunOptions, { props: bound({ ...defaults }) });
			await loaded();

			const names = [...container.querySelectorAll('.pf label .mono')].map((n) => n.textContent);
			expect(names).toEqual(['timeout', 'max_turns', 'depth']);
		});

		it('sets an override and counts it as a change', async () => {
			flowIs({ parameters: [aParam({ name: 'depth' })] });
			const props = mount();

			await userEvent.type(await screen.findByLabelText(/^depth/), 'deep');

			expect(props.params).toEqual({ depth: 'deep' });
			expect(screen.getByText('1 change')).toBeInTheDocument();
		});

		it('drops an override emptied again: empty values never travel', async () => {
			flowIs({ parameters: [aParam({ name: 'depth' })] });
			const props = mount();
			const field = await screen.findByLabelText(/^depth/);

			await userEvent.type(field, 'd');
			await userEvent.clear(field);

			expect(props.params).toEqual({});
			expect(screen.queryByText(/change/)).not.toBeInTheDocument();
		});

		it('treats blanks as empty', async () => {
			flowIs({ parameters: [aParam({ name: 'depth' })] });
			const props = mount();
			await userEvent.type(await screen.findByLabelText(/^depth/), '   ');
			expect(props.params).toEqual({});
		});

		it('keeps overrides of parameters the flow declares', async () => {
			flowIs({ parameters: [aParam({ name: 'depth' })] });
			const props = mount({ params: { depth: 'deep' } });
			await loaded();

			expect(props.params).toEqual({ depth: 'deep' });
			expect(screen.getByLabelText(/^depth/)).toHaveValue('deep');
		});

		it('drops overrides the chosen flow does not declare, again when it changes', async () => {
			flowIs({ parameters: [aParam({ name: 'depth' })] });
			const props = mount({ params: { depth: 'deep', old: 'x' } });
			await vi.waitFor(() => expect(props.params).toEqual({ depth: 'deep' }));

			flowIs({ parameters: [aParam({ name: 'other' })] });
			flushSync(() => (props.flowName = 'hotfix'));
			await vi.waitFor(() => expect(props.params).toEqual({}));
		});

		it('drops the overrides typed over one configuration when another of the same flow is chosen', async () => {
			flowIs({ parameters: [aParam({ name: 'depth' })] });
			const props = mount({ layerId: 'cfg-a', under: { depth: 'shallow' } });
			await userEvent.type(await screen.findByLabelText(/^depth/), 'deep');
			expect(props.params).toEqual({ depth: 'deep' });

			flushSync(() => {
				props.layerId = 'cfg-b';
				props.under = { depth: 'medium' };
			});

			await vi.waitFor(() => expect(props.params).toEqual({}));
			expect(await screen.findByText('configuration: medium')).toBeInTheDocument();
			expect(screen.queryByText(/change/)).not.toBeInTheDocument();
		});

		it('drops them when the start leaves the configuration for a flow by hand', async () => {
			flowIs({ parameters: [aParam({ name: 'depth' })] });
			const props = mount({ layerId: 'cfg-a' });
			await userEvent.type(await screen.findByLabelText(/^depth/), 'deep');

			flushSync(() => {
				props.layer = 'flow';
				props.layerId = '';
			});

			await vi.waitFor(() => expect(props.params).toEqual({}));
		});
	});

	describe('the merge request', () => {
		it('does not come up for a flow started on a ticket', async () => {
			mount();
			await loaded();
			expect(screen.queryByText('Merge request')).not.toBeInTheDocument();
			expect(api.projects.mergeRequests).not.toHaveBeenCalled();
		});

		it('is not asked where the page is the merge request', async () => {
			flowIs(onMrFlow);
			const props = mount({ askMR: false });
			await loaded();
			expect(screen.queryByText('Merge request')).not.toBeInTheDocument();
			expect(props.ready).toBe(true);
		});

		it('says it is listing them', async () => {
			flowIs(onMrFlow);
			vi.mocked(api.projects.mergeRequests).mockReturnValue(deferred<never>().promise);
			mount();
			expect(await screen.findByText('Listing open merge requests…')).toBeInTheDocument();
		});

		it('picks none for the person, and holds the start until they do', async () => {
			flowIs(onMrFlow);
			openMrs(anOpenMr({ iid: 20 }), anOpenMr({ iid: 21, title: 'Other' }));
			const props = mount();

			const field = await screen.findByRole('combobox', { name: 'Merge request' });
			expect(field).toHaveTextContent('Pick a merge request');
			expect(props.mr).toBe(0);
			expect(props.ready).toBe(false);

			await userEvent.click(field);
			await userEvent.click(screen.getByRole('option', { name: /!21/ }));

			expect(props.mr).toBe(21);
			expect(props.ready).toBe(true);
		});

		it('keeps the pick while the list is read again for another flow on one', async () => {
			flowIs(onMrFlow);
			openMrs(anOpenMr({ iid: 20 }));
			const props = mount();
			await userEvent.click(await screen.findByRole('combobox', { name: 'Merge request' }));
			await userEvent.click(screen.getByRole('option', { name: /!20/ }));

			flushSync(() => (props.flowName = 'other-reviewer'));
			await settled();

			expect(props.mr).toBe(20);
		});

		it('marks a draft and a fork', async () => {
			flowIs(onMrFlow);
			openMrs(anOpenMr({ iid: 20, draft: true, fork: true }));
			mount();
			await userEvent.click(await screen.findByRole('combobox', { name: 'Merge request' }));
			expect(
				screen.getByRole('option', {
					name: /!20 · Add idempotency keys — ada · draft · from a fork/
				})
			).toBeInTheDocument();
		});

		it('says there are none', async () => {
			flowIs(onMrFlow);
			const props = mount();
			expect(
				await screen.findByText('The repository has no open merge request to start on.')
			).toBeInTheDocument();
			expect(props.mr).toBe(0);
		});

		it('shows why they cannot be listed', async () => {
			flowIs(onMrFlow);
			vi.mocked(api.projects.mergeRequests).mockRejectedValue(new Error('host down'));
			mount();
			expect(await screen.findByText('host down')).toBeInTheDocument();
			expect(screen.queryByRole('combobox', { name: 'Merge request' })).not.toBeInTheDocument();
		});

		it('lets go of it when the flow is no longer started on one', async () => {
			flowIs(onMrFlow);
			openMrs(anOpenMr({ iid: 20 }));
			const props = mount();
			await userEvent.click(await screen.findByRole('combobox', { name: 'Merge request' }));
			await userEvent.click(screen.getByRole('option', { name: /!20/ }));
			expect(props.mr).toBe(20);

			flowIs({});
			flushSync(() => (props.flowName = 'hotfix'));

			await vi.waitFor(() => expect(props.mr).toBe(0));
			await waitFor(() => expect(screen.queryByText('Merge request')).not.toBeInTheDocument());
			expect(props.ready).toBe(true);
		});

		it('ignores a list that arrives after the flow changed', async () => {
			const late = deferred<never>();
			flowIs(onMrFlow);
			vi.mocked(api.projects.mergeRequests).mockReturnValue(late.promise);
			const props = mount();
			await screen.findByText('Listing open merge requests…');

			flowIs({});
			flushSync(() => (props.flowName = 'hotfix'));
			await waitFor(() => expect(screen.queryByText(/^Listing/)).not.toBeInTheDocument());

			late.resolve([{ mr: anOpenMr({ iid: 20 }), runs: 0 }] as never);
			await settled();
			expect(props.mr).toBe(0);
		});
	});

	describe('skillsets', () => {
		const base = [
			{ id: 'o1', name: 'go-backend' },
			{ id: 'o2', name: 'svelte-ui' }
		];

		it('shows the layer’s by name, ticked, and sends nothing until touched', async () => {
			const props = mount({ baseSkillsets: base });
			await loaded();
			const group = screen.getByRole('group', { name: 'Skillsets it brings' });
			expect(within(group).getByRole('checkbox', { name: /go-backend/ })).toBeChecked();
			expect(within(group).getByRole('checkbox', { name: /svelte-ui/ })).toBeChecked();
			expect(props.skillsets).toBeUndefined();
		});

		it('sends the rest once one is unticked, counted as a change', async () => {
			const props = mount({ baseSkillsets: base });
			await loaded();
			await userEvent.click(screen.getByRole('checkbox', { name: /svelte-ui/ }));

			expect(props.skillsets).toEqual([{ id: 'o1' }]);
			expect(screen.getByText('1 change')).toBeInTheDocument();
		});

		it('sends none when every one is unticked', async () => {
			const props = mount({ baseSkillsets: [base[0]] });
			await loaded();
			await userEvent.click(screen.getByRole('checkbox', { name: /go-backend/ }));
			expect(props.skillsets).toEqual([]);
		});

		it('adds the starter’s own after the layer’s, once each', async () => {
			vi.mocked(api.skillsets.list).mockResolvedValue([
				aSet('o1', 'go-backend'),
				aSet('m1', 'my-debug-tricks')
			]);
			const props = mount({ baseSkillsets: [base[0]] });
			await loaded();
			const picker = await screen.findByRole('group', { name: 'Skillsets' });

			await userEvent.click(within(picker).getByRole('checkbox', { name: /go-backend/ }));
			await userEvent.click(within(picker).getByRole('checkbox', { name: /my-debug-tricks/ }));

			expect(props.skillsets).toEqual([{ id: 'o1' }, { id: 'm1' }]);
			expect(screen.getByText('1 change')).toBeInTheDocument();
		});

		it('counts skillsets and parameters together', async () => {
			flowIs({ parameters: [aParam({ name: 'depth' })] });
			vi.mocked(api.skillsets.list).mockResolvedValue([aSet('m1', 'my-debug-tricks')]);
			mount();
			await userEvent.click(await screen.findByRole('checkbox', { name: /my-debug-tricks/ }));
			await userEvent.type(screen.getByLabelText(/^depth/), 'deep');
			expect(screen.getByText('2 changes')).toBeInTheDocument();
		});

		it('starts untouched again on another layer', async () => {
			const props = mount({ baseSkillsets: base });
			await loaded();
			await userEvent.click(screen.getByRole('checkbox', { name: /svelte-ui/ }));
			expect(props.skillsets).toBeDefined();

			flushSync(() => (props.baseSkillsets = [{ id: 'o3', name: 'docs' }]));

			await vi.waitFor(() => expect(props.skillsets).toBeUndefined());
			expect(screen.getByRole('checkbox', { name: /docs/ })).toBeChecked();
		});

		it('starts untouched again on another configuration listing the same sets', async () => {
			const props = mount({ baseSkillsets: base, layerId: 'cfg-a' });
			await loaded();
			await userEvent.click(screen.getByRole('checkbox', { name: /svelte-ui/ }));
			expect(props.skillsets).toEqual([{ id: 'o1' }]);

			flushSync(() => {
				props.layerId = 'cfg-b';
				props.baseSkillsets = [...base];
			});

			await vi.waitFor(() => expect(props.skillsets).toBeUndefined());
			expect(screen.getByRole('checkbox', { name: /svelte-ui/ })).toBeChecked();
			expect(screen.queryByText('1 change')).not.toBeInTheDocument();
		});
	});

	describe('harnesses and models', () => {
		const model = aParam({
			name: 'model',
			known: true,
			role: 'model',
			default: '',
			required: true,
			harness: 'claude'
		});
		const models = (...ids: string[]) => ids.map((id) => ({ id, name: id })) as unknown as Model[];
		const suggestions = () =>
			[...document.querySelectorAll('datalist option')].map((o) => o.getAttribute('value'));

		beforeEach(() => {
			flowIs({ parameters: [model] });
			vi.mocked(api.projects.harnesses).mockResolvedValue([
				{ id: 'h1', kind: 'claude', name: 'h1' }
			]);
		});

		it('suggests what the workshop’s harness lists for the model parameter', async () => {
			vi.mocked(api.projects.harnessModels).mockResolvedValue(models('acme/m1', 'acme/m2'));
			mount();

			await vi.waitFor(() => expect(suggestions()).toEqual(['acme/m1', 'acme/m2']));
			expect(api.projects.harnessModels).toHaveBeenCalledExactlyOnceWith('p1', 'h1');
		});

		it('leaves the field free when the harness cannot list', async () => {
			vi.mocked(api.projects.harnessModels).mockRejectedValue(new Error('nope'));
			mount();
			const field = await screen.findByLabelText(/^model/);

			await vi.waitFor(() => expect(api.projects.harnessModels).toHaveBeenCalled());
			await userEvent.type(field, 'acme/m3');

			expect(suggestions()).toEqual([]);
			expect(field).toHaveValue('acme/m3');
		});

		it('asks each harness once, however the form changes', async () => {
			vi.mocked(api.projects.harnessModels).mockResolvedValue(models('acme/m1'));
			flowIs({ parameters: [model, aParam({ name: 'depth' })] });
			mount();

			await userEvent.type(await screen.findByLabelText(/^depth/), 'deep');
			expect(api.projects.harnessModels).toHaveBeenCalledOnce();
		});

		it('asks nothing for a harness the workshop does not have', async () => {
			flowIs({ parameters: [{ ...model, harness: 'codex' }] });
			mount();
			await loaded();
			expect(api.projects.harnessModels).not.toHaveBeenCalled();
		});

		it('offers the workshop’s harnesses for a harness parameter', async () => {
			flowIs({
				parameters: [aParam({ name: 'harness', known: true, role: 'harness', default: '' })]
			});
			mount();

			await userEvent.click(await screen.findByRole('combobox', { name: /^harness/ }));
			expect(
				within(screen.getByRole('listbox')).getByRole('option', { name: 'claude · h1' })
			).toBeInTheDocument();
		});

		it('still asks for a model when the harnesses cannot be listed', async () => {
			vi.mocked(api.projects.harnesses).mockRejectedValue(new Error('nope'));
			mount();
			expect(await screen.findByLabelText(/^model/)).toBeInTheDocument();
			expect(api.projects.harnessModels).not.toHaveBeenCalled();
		});
	});
});
