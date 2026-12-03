import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { flushSync } from 'svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { Configuration } from '$lib/domain';
import { aConfiguration } from '$test/fixtures';
import { bindable } from '$test/fixtures/app.svelte';
import { deferred } from '$test/helpers';
import SaveConfigurationDialog from './SaveConfigurationDialog.svelte';

vi.mock('$lib/api', () => ({ api: { configurations: { create: vi.fn() } } }));

function mount(over: Record<string, unknown> = {}) {
	const props = bindable({
		open: true,
		projectId: 'p1',
		flowName: 'builder',
		params: { verify: 'test-all' },
		skillsets: ['o1'],
		foreign: 0,
		onsaved: vi.fn(),
		...over
	});
	render(SaveConfigurationDialog, { props });
	return props;
}
const save = () => screen.getByRole('button', { name: 'Save' });

beforeEach(() => {
	vi.resetAllMocks();
});

describe('SaveConfigurationDialog', () => {
	it('says what it keeps', () => {
		mount();
		expect(screen.getByText(/Keeps builder with these values and skillsets/)).toBeInTheDocument();
	});

	it('needs a name', async () => {
		mount();
		expect(save()).toBeDisabled();
		await userEvent.type(screen.getByLabelText('Name'), '   ');
		expect(save()).toBeDisabled();
	});

	it('saves the start as a configuration of the workshop, then hands it back', async () => {
		const made = aConfiguration({ id: 'c9', name: 'Fast builder, all tests' });
		vi.mocked(api.configurations.create).mockResolvedValue(made);
		const props = mount();

		await userEvent.type(screen.getByLabelText('Name'), ' Fast builder, all tests ');
		await userEvent.type(screen.getByLabelText('Description'), 'every test');
		await userEvent.click(save());

		expect(api.configurations.create).toHaveBeenCalledExactlyOnceWith('p1', {
			name: 'Fast builder, all tests',
			description: 'every test',
			flowName: 'builder',
			params: { verify: 'test-all' },
			skillsets: ['o1']
		});
		await vi.waitFor(() => expect(props.onsaved).toHaveBeenCalledExactlyOnceWith(made));
		expect(props.open).toBe(false);
	});

	it('says why the engine refused it, and stays open', async () => {
		vi.mocked(api.configurations.create).mockRejectedValue(
			new Error('parameter reviewer_model is unbound')
		);
		const props = mount();
		await userEvent.type(screen.getByLabelText('Name'), 'Mine');
		await userEvent.click(save());

		expect(await screen.findByRole('alert')).toHaveTextContent(
			'parameter reviewer_model is unbound'
		);
		expect(props.open).toBe(true);
		expect(props.onsaved).not.toHaveBeenCalled();
	});

	it('holds Save while it saves', async () => {
		vi.mocked(api.configurations.create).mockReturnValue(deferred<Configuration>().promise);
		mount();
		await userEvent.type(screen.getByLabelText('Name'), 'Mine');
		await userEvent.click(save());
		expect(save()).toBeDisabled();
		expect(save()).toHaveAttribute('aria-busy', 'true');
	});

	it('refuses a skillset that is not the owner’s', async () => {
		mount({ foreign: 2 });
		await userEvent.type(screen.getByLabelText('Name'), 'Mine');

		expect(screen.getByRole('alert')).toHaveTextContent(
			'A configuration lists only the workshop owner’s skillsets: untick the 2 of yours under Customize to save.'
		);
		expect(save()).toBeDisabled();
		expect(api.configurations.create).not.toHaveBeenCalled();
	});

	it('starts afresh on each opening', async () => {
		vi.mocked(api.configurations.create).mockRejectedValue(new Error('nope'));
		const props = mount();
		await userEvent.type(screen.getByLabelText('Name'), 'Mine');
		await userEvent.click(save());
		await screen.findByText('nope');

		flushSync(() => (props.open = false));
		flushSync(() => (props.open = true));

		expect(await screen.findByLabelText('Name')).toHaveValue('');
		expect(screen.queryByText('nope')).not.toBeInTheDocument();
	});

	it('closes on Cancel', async () => {
		const props = mount();
		await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		expect(props.open).toBe(false);
	});
});
