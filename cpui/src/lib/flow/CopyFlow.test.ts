import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { Flow } from '$lib/domain';
import { aFlow, fill } from '$test/fixtures/flow.svelte';
import { deferred } from '$test/helpers';
import CopyFlow from './CopyFlow.svelte';

vi.mock('$lib/api', () => ({ api: { flows: { copy: vi.fn() } } }));

const setup = (over: Partial<Parameters<typeof CopyFlow>[1]> = {}) => {
	const onclose = vi.fn();
	const oncopied = vi.fn();
	render(CopyFlow, { props: { flow: aFlow(), taken: ['builder'], onclose, oncopied, ...over } });
	return { onclose, oncopied };
};
const name = () => screen.getByLabelText('Name');
const submit = () => screen.getByRole('button', { name: 'Copy' });

describe('CopyFlow', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		vi.mocked(api.flows.copy).mockResolvedValue(aFlow({ name: 'builder-copy' }));
	});

	it('offers one’s own flow under a new name', () => {
		setup();
		expect(screen.getByRole('dialog', { name: 'Copy builder' })).toBeInTheDocument();
		expect(name()).toHaveValue('builder-copy');
		expect(submit()).toBeEnabled();
	});

	it('refuses a name the library already has', async () => {
		setup({ taken: ['builder', 'taken'] });
		await fill(name(), 'taken');
		expect(screen.getByText('Your library already has a flow called taken.')).toBeInTheDocument();
		expect(submit()).toBeDisabled();
	});

	it('refuses the flow’s own name', async () => {
		setup({ taken: [] });
		await fill(name(), 'builder');
		expect(submit()).toBeDisabled();
	});

	it('refuses a name that is no slug, or none', async () => {
		setup();
		await fill(name(), 'Not Ok');
		expect(submit()).toBeDisabled();
		await fill(name(), '');
		expect(submit()).toBeDisabled();
	});

	it('copies within the library', async () => {
		const { oncopied } = setup();
		await fill(name(), ' fork ');
		vi.mocked(api.flows.copy).mockResolvedValue(aFlow({ name: 'fork' }));
		await userEvent.click(submit());
		expect(api.flows.copy).toHaveBeenCalledExactlyOnceWith('builder', 'fork');
		expect(oncopied).toHaveBeenCalledExactlyOnceWith('fork');
	});

	it('adopts a built-in under its own name, saying it takes its place everywhere', async () => {
		const { oncopied } = setup({ flow: aFlow({ builtin: true }), taken: [] });
		expect(screen.getByRole('dialog', { name: 'Use builder' })).toBeInTheDocument();
		expect(name()).toHaveValue('builder');
		expect(screen.getByText(/takes its place in every workshop of yours/)).toBeInTheDocument();
		vi.mocked(api.flows.copy).mockResolvedValue(aFlow({ name: 'builder' }));
		await userEvent.click(submit());
		expect(api.flows.copy).toHaveBeenCalledExactlyOnceWith('builder', undefined);
		expect(oncopied).toHaveBeenCalledExactlyOnceWith('builder');
	});

	it('copies a built-in under another name', async () => {
		setup({ flow: aFlow({ builtin: true }), taken: [] });
		await fill(name(), 'mine');
		expect(screen.queryByText(/takes its place/)).not.toBeInTheDocument();
		await userEvent.click(submit());
		expect(api.flows.copy).toHaveBeenCalledExactlyOnceWith('builder', 'mine');
	});

	it('holds the button while it copies', async () => {
		const copy = deferred<Flow>();
		vi.mocked(api.flows.copy).mockReturnValue(copy.promise);
		setup();
		await userEvent.click(submit());
		const busy = screen.getByRole('button', { name: 'Copying…' });
		expect(busy).toBeDisabled();
		expect(busy).toHaveAttribute('aria-busy', 'true');
		copy.resolve(aFlow());
	});

	it('shows a failure and lets it be tried again', async () => {
		vi.mocked(api.flows.copy).mockRejectedValue(new Error('no space'));
		const { oncopied } = setup();
		await userEvent.click(submit());
		expect(await screen.findByText('no space')).toBeInTheDocument();
		expect(oncopied).not.toHaveBeenCalled();
		expect(submit()).toBeEnabled();
	});

	it('closes on Cancel', async () => {
		const { onclose } = setup();
		await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		expect(onclose).toHaveBeenCalledOnce();
	});
});
