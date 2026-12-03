import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { flushSync } from 'svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { Configuration } from '$lib/domain';
import { aConfiguration, aDefault } from '$test/fixtures';
import { bindable } from '$test/fixtures/app.svelte';
import { optionsOf } from '$test/fixtures/flow.svelte';
import { deferred } from '$test/helpers';
import ConfigurationPicker from './ConfigurationPicker.svelte';

vi.mock('$lib/api', () => ({
	api: { configurations: { list: vi.fn(), defaults: vi.fn() } }
}));

const careful = aConfiguration({
	id: 'c-careful',
	name: 'Builder — careful review',
	description: 'Two reviewers, full verify'
});
const fast = aConfiguration({
	id: 'c-fast',
	name: 'Fast builder',
	description: 'One reviewer, unit tests only'
});
const reviewer = aConfiguration({
	id: 'c-review',
	name: 'One-time reviewer',
	flowName: 'reviewer',
	operatesOn: 'merge_request'
});
const nightly = aConfiguration({ id: 'c-night', name: 'Nightly', operatesOn: 'nothing' });
const all = [careful, fast, reviewer, nightly];

function mount(over: Record<string, unknown> = {}) {
	const props = bindable({
		projectId: 'p1',
		id: 'cp',
		kinds: ['ticket', 'merge_request'] as ('ticket' | 'merge_request' | 'nothing')[],
		opensOn: { kind: 'ticket' as const, type: 'fix' } as
			{ kind: 'ticket' | 'merge_request' | 'nothing'; type?: string } | undefined,
		value: '',
		chosen: undefined as Configuration | undefined,
		loaded: false,
		...over
	});
	const r = render(ConfigurationPicker, { props });
	return { props, ...r };
}
const field = () => screen.getByRole('combobox', { name: 'Configuration' });
const ready = () => vi.waitFor(() => expect(field()).toBeEnabled());

beforeEach(() => {
	vi.resetAllMocks();
	vi.mocked(api.configurations.list).mockResolvedValue(all);
	vi.mocked(api.configurations.defaults).mockResolvedValue([
		aDefault({ kind: 'ticket', type: '', configurationId: careful.id }),
		aDefault({ kind: 'ticket', type: 'fix', configurationId: fast.id })
	]);
});

describe('ConfigurationPicker', () => {
	it('waits for the list, disabled', () => {
		vi.mocked(api.configurations.list).mockReturnValue(deferred<Configuration[]>().promise);
		const { props } = mount();
		expect(field()).toBeDisabled();
		expect(field()).toHaveTextContent('Loading configurations…');
		expect(props.loaded).toBe(false);
	});

	describe('opened on the item’s default', () => {
		it('takes its type’s own', async () => {
			const { props } = mount();
			await ready();
			expect(props.value).toBe(fast.id);
			expect(props.chosen).toEqual(fast);
			expect(props.loaded).toBe(true);
			expect(field()).toHaveTextContent('Fast builder');
			expect(api.configurations.defaults).toHaveBeenCalledWith('p1');
		});

		it('else the kind’s any-type default', async () => {
			const { props } = mount({ opensOn: { kind: 'ticket', type: 'docs' } });
			await ready();
			expect(props.value).toBe(careful.id);
		});

		it('else none, though configurations start on the kind: no default is no pick', async () => {
			vi.mocked(api.configurations.defaults).mockResolvedValue([]);
			const { props } = mount();
			await ready();
			expect(props.value).toBe('');
			expect(props.chosen).toBeUndefined();
			expect(field()).toHaveTextContent('No configuration — pick a flow by hand');
			expect(await optionsOf('Configuration')).toEqual([
				expect.stringMatching(/^Builder — careful review/),
				expect.stringMatching(/^Fast builder/),
				expect.stringMatching(/^One-time reviewer/),
				'No configuration — pick a flow by hand'
			]);
		});

		it('else none, with nothing starting on the kind', async () => {
			vi.mocked(api.configurations.defaults).mockResolvedValue([]);
			const { props } = mount({ opensOn: { kind: 'merge_request' }, kinds: ['nothing'] });
			await ready();
			expect(props.value).toBe('');
			expect(field()).toHaveTextContent('No configuration — pick a flow by hand');
		});

		it('passes over a default whose flow no longer starts on the kind, to none', async () => {
			vi.mocked(api.configurations.defaults).mockResolvedValue([
				aDefault({ kind: 'ticket', type: '', configurationId: nightly.id })
			]);
			const { props } = mount({ opensOn: { kind: 'ticket' } });
			await ready();
			expect(props.value).toBe('');
		});

		it('passes over a type default now on merge requests, though listed, to the any-type one', async () => {
			vi.mocked(api.configurations.defaults).mockResolvedValue([
				aDefault({ kind: 'ticket', type: '', configurationId: careful.id }),
				aDefault({ kind: 'ticket', type: 'fix', configurationId: reviewer.id })
			]);
			const { props } = mount();
			await ready();
			expect(props.value).toBe(careful.id);
			await userEvent.click(field());
			expect(screen.getByRole('option', { name: /careful review/ })).toHaveTextContent(
				'builder · Two reviewers, full verify · default'
			);
			expect(screen.getByRole('option', { name: /One-time reviewer/ })).not.toHaveTextContent(
				'default'
			);
		});

		it('passes over a type default not in the list, to the any-type one', async () => {
			vi.mocked(api.configurations.defaults).mockResolvedValue([
				aDefault({ kind: 'ticket', type: '', configurationId: careful.id }),
				aDefault({ kind: 'ticket', type: 'fix', configurationId: nightly.id })
			]);
			const { props } = mount();
			await ready();
			expect(props.value).toBe(careful.id);
			expect(props.chosen).toEqual(careful);
		});

		describe('a type default whose flow is gone', () => {
			const orphan = aConfiguration({
				id: 'c-orphan',
				name: 'Fixes — gone flow',
				flowName: 'deleted-builder',
				operatesOn: '',
				problem: 'flow "deleted-builder" not found'
			});

			it('keeps it, saying why, rather than falling through to the any-type one', async () => {
				vi.mocked(api.configurations.list).mockResolvedValue([...all, orphan]);
				vi.mocked(api.configurations.defaults).mockResolvedValue([
					aDefault({ kind: 'ticket', type: '', configurationId: careful.id }),
					aDefault({ kind: 'ticket', type: 'fix', configurationId: orphan.id })
				]);
				const { props } = mount();
				await ready();
				expect(props.value).toBe(orphan.id);
				expect(props.chosen).toEqual(orphan);
				expect(screen.getByRole('alert')).toHaveTextContent(
					'This configuration has a problem: flow "deleted-builder" not found.'
				);
			});

			it('lists it only as the item’s default', async () => {
				vi.mocked(api.configurations.list).mockResolvedValue([...all, orphan]);
				mount();
				await ready();
				expect(await optionsOf('Configuration')).not.toContainEqual(
					expect.stringMatching(/gone flow/)
				);
			});
		});
	});

	it('lists the default first, then the page’s kind, then the others, with none last', async () => {
		mount();
		await ready();
		const labels = await optionsOf('Configuration');
		expect(labels).toHaveLength(4);
		expect(labels[0]).toMatch(/^Fast builder/);
		expect(labels[1]).toMatch(/^Builder — careful review/);
		expect(labels[2]).toMatch(/^One-time reviewer/);
		expect(labels[3]).toBe('No configuration — pick a flow by hand');
	});

	it('names each one’s flow and description, marks the default and the other kind', async () => {
		mount();
		await ready();
		await userEvent.click(field());
		expect(screen.getByRole('option', { name: /Fast builder/ })).toHaveTextContent(
			'builder · One reviewer, unit tests only · default for fix'
		);
		expect(screen.getByRole('option', { name: /One-time reviewer/ })).toHaveTextContent(
			'reviewer · merge request'
		);
	});

	it('marks the any-type default as the default', async () => {
		mount({ opensOn: { kind: 'ticket' } });
		await ready();
		await userEvent.click(field());
		expect(screen.getByRole('option', { name: /careful review/ })).toHaveTextContent(
			'builder · Two reviewers, full verify · default'
		);
	});

	it('keeps to the kinds it is given', async () => {
		mount({ kinds: ['nothing'], opensOn: { kind: 'nothing' } });
		await ready();
		expect(await optionsOf('Configuration')).toEqual([
			expect.stringMatching(/^Nightly/),
			'No configuration — pick a flow by hand'
		]);
	});

	it('takes a pick, and says what was picked', async () => {
		const { props } = mount();
		await ready();
		await userEvent.click(field());
		await userEvent.click(screen.getByRole('option', { name: /One-time reviewer/ }));
		expect(props.value).toBe(reviewer.id);
		expect(props.chosen).toEqual(reviewer);
	});

	it('says what the picked one’s problem is', async () => {
		const broken = aConfiguration({
			id: 'c-docs',
			name: 'Builder — docs',
			problem: 'run_ref $verify is not a command of this workshop'
		});
		vi.mocked(api.configurations.list).mockResolvedValue([broken]);
		vi.mocked(api.configurations.defaults).mockResolvedValue([
			aDefault({ kind: 'ticket', type: '', configurationId: broken.id })
		]);
		mount();
		expect(await screen.findByRole('alert')).toHaveTextContent(
			'This configuration has a problem: run_ref $verify is not a command of this workshop.'
		);
	});

	it('says when no configuration fits yet, and opens on none', async () => {
		vi.mocked(api.configurations.list).mockResolvedValue([]);
		vi.mocked(api.configurations.defaults).mockResolvedValue([]);
		const { props } = mount();
		expect(
			await screen.findByText(
				'This workshop has no configuration for tickets yet. Start with a flow by hand, or ask a maintainer to configure one.'
			)
		).toBeInTheDocument();
		expect(props.value).toBe('');
		expect(props.loaded).toBe(true);
	});

	it('says why the list could not be had, and opens on none', async () => {
		vi.mocked(api.configurations.list).mockRejectedValue(new Error('store down'));
		const { props } = mount({ value: 'stale' });
		expect(
			await screen.findByText('Couldn’t list the configurations: store down')
		).toBeInTheDocument();
		expect(props.value).toBe('');
		expect(props.loaded).toBe(true);
	});

	describe('without an item to open on (an automation)', () => {
		it('reads no defaults and leaves the value alone', async () => {
			const { props } = mount({ opensOn: undefined, value: reviewer.id });
			await ready();
			expect(api.configurations.defaults).not.toHaveBeenCalled();
			expect(props.value).toBe(reviewer.id);
		});

		it('can leave "No configuration" out, showing its placeholder', async () => {
			mount({ opensOn: undefined, none: false, placeholder: '— choose —' });
			await ready();
			expect(field()).toHaveTextContent('— choose —');
			expect(await optionsOf('Configuration')).not.toContain(
				'No configuration — pick a flow by hand'
			);
		});

		it('keeps a failure quiet about the value', async () => {
			vi.mocked(api.configurations.list).mockRejectedValue(new Error('down'));
			const { props } = mount({ opensOn: undefined, value: reviewer.id });
			await screen.findByText(/Couldn’t list/);
			expect(props.value).toBe(reviewer.id);
		});
	});

	it('takes a configuration saved from the form into its list', async () => {
		const { props, component } = mount();
		await ready();
		const saved = aConfiguration({ id: 'c-new', name: 'Mine' });
		flushSync(() => {
			component.add(saved);
			props.value = saved.id;
		});
		await vi.waitFor(() => expect(props.chosen).toEqual(saved));
		expect(field()).toHaveTextContent('Mine');
	});

	it('ignores the answer for a workshop no longer in hand', async () => {
		const slow = deferred<Configuration[]>();
		vi.mocked(api.configurations.list)
			.mockReturnValueOnce(slow.promise)
			.mockResolvedValueOnce([fast]);
		const { props } = mount();
		flushSync(() => (props.projectId = 'p2'));
		await ready();
		slow.resolve([careful]);
		await Promise.resolve();
		await Promise.resolve();
		expect(props.value).toBe(fast.id);
		expect(api.configurations.list).toHaveBeenLastCalledWith('p2');
	});
});
