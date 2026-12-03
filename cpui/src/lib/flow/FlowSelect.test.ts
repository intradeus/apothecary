import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { aFlow, optionsOf, pick } from '$test/fixtures/flow.svelte';
import { deferred } from '$test/helpers';
import type { Flow } from '$lib/domain';
import FlowSelect from './FlowSelect.svelte';

vi.mock('$lib/api', () => ({ api: { flows: { inWorkshop: vi.fn() } } }));

const LABEL = 'Default · builder';
const flows = [
	aFlow({ name: 'zeta' }),
	aFlow({ name: 'builder', shadowsBuiltin: true }),
	aFlow({ name: 'reviewer', builtin: true, operatesOn: 'merge_request' }),
	aFlow({ name: 'alpha', builtin: true })
];

const setup = (over: Partial<Parameters<typeof FlowSelect>[1]> = {}) =>
	render(FlowSelect, { projectId: 'p1', id: 'fs', fallbackLabel: LABEL, ...over });
const field = () => screen.getByRole('combobox');

describe('FlowSelect', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		vi.mocked(api.flows.inWorkshop).mockResolvedValue(flows);
	});

	it('waits for the list, disabled', () => {
		vi.mocked(api.flows.inWorkshop).mockReturnValue(deferred<Flow[]>().promise);
		setup();
		expect(field()).toBeDisabled();
		expect(field()).toHaveTextContent('Loading flows…');
	});

	it('asks for nothing without a project', () => {
		setup({ projectId: '' });
		expect(api.flows.inWorkshop).not.toHaveBeenCalled();
	});

	it('lists the default, the workshop’s flows, then the templates, each by name', async () => {
		setup();
		await vi.waitFor(() => expect(field()).toBeEnabled());
		expect(await optionsOf(/.*/)).toEqual([
			LABEL,
			'builder (customised template)',
			'zeta',
			'alpha',
			'reviewer'
		]);
		expect(api.flows.inWorkshop).toHaveBeenCalledExactlyOnceWith('p1');
	});

	it('heads each group', async () => {
		setup();
		await vi.waitFor(() => expect(field()).toBeEnabled());
		await userEvent.click(field());
		expect(await screen.findByText('Workshop flows')).toBeInTheDocument();
		expect(screen.getByText('Built-in templates')).toBeInTheDocument();
	});

	it('takes a pick', async () => {
		setup();
		await vi.waitFor(() => expect(field()).toBeEnabled());
		await pick(/.*/, 'zeta');
		expect(field()).toHaveTextContent('zeta');
	});

	it('degrades to free text when the list cannot be loaded', async () => {
		vi.mocked(api.flows.inWorkshop).mockRejectedValue(new Error('down'));
		setup();
		const input = await screen.findByPlaceholderText(LABEL);
		expect(input).toHaveAttribute('id', 'fs');
		expect(screen.queryByRole('combobox')).not.toBeInTheDocument();
	});

	it('loads again for another project, and recovers from a failure', async () => {
		vi.mocked(api.flows.inWorkshop).mockRejectedValueOnce(new Error('down'));
		const { rerender } = setup();
		await screen.findByPlaceholderText(LABEL);
		await rerender({ projectId: 'p2' });
		await vi.waitFor(() => expect(field()).toBeEnabled());
		expect(api.flows.inWorkshop).toHaveBeenLastCalledWith('p2');
	});

	it('leaves out the flows started on what it is told to exclude', async () => {
		vi.mocked(api.flows.inWorkshop).mockResolvedValue([
			...flows,
			aFlow({ name: 'workspace-only', builtin: true, operatesOn: 'nothing' })
		]);
		setup({ exclude: 'nothing', value: 'workspace-only' });
		// The choice that no longer fits moves to the default, and is not offered.
		await vi.waitFor(() => expect(field()).toHaveTextContent(LABEL));
		expect(await optionsOf(/.*/)).not.toContain('workspace-only');
		expect(await optionsOf(/.*/)).toContain('reviewer');
	});

	describe('narrowed to what its runs are started on', () => {
		const narrowed = { operatesOn: 'merge_request' as const };

		it('offers only those flows', async () => {
			setup(narrowed);
			await vi.waitFor(() => expect(field()).toBeEnabled());
			expect(await optionsOf(/.*/)).toEqual([LABEL, 'reviewer']);
		});

		it('moves a choice that no longer fits to the fallback', async () => {
			setup({ ...narrowed, value: 'zeta' });
			await vi.waitFor(() => expect(field()).toHaveTextContent(LABEL));
		});
	});

	describe('without a fallback', () => {
		const bare = { fallbackLabel: undefined };

		it('offers only flows', async () => {
			setup(bare);
			await vi.waitFor(() => expect(field()).toBeEnabled());
			expect(await optionsOf(/.*/)).toEqual([
				'builder (customised template)',
				'zeta',
				'alpha',
				'reviewer'
			]);
		});

		it('picks the first flow when none is chosen', async () => {
			setup(bare);
			await vi.waitFor(() => expect(field()).toHaveTextContent('builder'));
		});

		it('moves a choice that does not fit to the first that does', async () => {
			setup({ ...bare, operatesOn: 'merge_request', value: 'zeta' });
			await vi.waitFor(() => expect(field()).toHaveTextContent('reviewer'));
		});

		it('picks the first built-in when the owner has none of their own', async () => {
			vi.mocked(api.flows.inWorkshop).mockResolvedValue([aFlow({ name: 'alpha', builtin: true })]);
			setup(bare);
			await vi.waitFor(() => expect(field()).toHaveTextContent('alpha'));
		});

		it('leaves the pick empty when nothing fits', async () => {
			setup({ ...bare, operatesOn: 'nothing', value: 'zeta' });
			await vi.waitFor(() => expect(field()).toBeEnabled());
			expect(field()).not.toHaveTextContent('zeta');
		});
	});

	describe('narrowed, keeping a choice', () => {
		const narrowed = { operatesOn: 'merge_request' as const };

		it('leaves a choice that fits', async () => {
			setup({ ...narrowed, value: 'reviewer' });
			await vi.waitFor(() => expect(field()).toBeEnabled());
			expect(field()).toHaveTextContent('reviewer');
		});
	});

	it('keeps to the project in hand when an older answer arrives late', async () => {
		const first = deferred<Flow[]>();
		const second = deferred<Flow[]>();
		vi.mocked(api.flows.inWorkshop)
			.mockReturnValueOnce(first.promise)
			.mockReturnValueOnce(second.promise);
		const { rerender } = setup();
		await rerender({ projectId: 'p2' });

		second.resolve([aFlow({ name: 'mine' })]);
		await vi.waitFor(() => expect(field()).toBeEnabled());
		first.resolve([aFlow({ name: 'theirs' })]);
		await Promise.resolve();
		await Promise.resolve();

		const offered = await optionsOf(/.*/);
		expect(offered).toContain('mine');
		expect(offered).not.toContain('theirs');
	});

	it('takes no failure for the project in hand from an older answer', async () => {
		const first = deferred<Flow[]>();
		const second = deferred<Flow[]>();
		vi.mocked(api.flows.inWorkshop)
			.mockReturnValueOnce(first.promise)
			.mockReturnValueOnce(second.promise);
		const { rerender } = setup();
		await rerender({ projectId: 'p2' });

		second.resolve([aFlow({ name: 'mine' })]);
		await vi.waitFor(() => expect(field()).toBeEnabled());
		first.reject(new Error('gone'));
		await Promise.resolve();
		await Promise.resolve();

		expect(await optionsOf(/.*/)).toContain('mine');
	});
});
