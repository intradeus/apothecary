import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { CustomProvider } from '$lib/domain';
import { toasts } from '$lib/ui/toast.svelte';
import { deferred } from '$test/helpers';
import CustomProviderForm from './CustomProviderForm.svelte';

vi.mock('$lib/api', () => ({
	api: { customProviders: { create: vi.fn(), update: vi.fn() } }
}));

const gpu: CustomProvider = {
	id: 'custom-gpu',
	name: 'GPU box',
	baseUrl: 'http://10.0.0.5:11434/v1',
	keyRequired: false
};
const setup = (editing?: CustomProvider) => {
	const onsaved = vi.fn();
	const oncancel = vi.fn();
	render(CustomProviderForm, { editing, onsaved, oncancel });
	return { onsaved, oncancel };
};
const save = () => screen.getByRole('button', { name: 'Save endpoint' });

beforeEach(() => {
	vi.resetAllMocks();
	toasts.list = [];
});

describe('CustomProviderForm, a new endpoint', () => {
	it('sends the prefixed id, the fields trimmed and the key switch', async () => {
		vi.mocked(api.customProviders.create).mockResolvedValue(gpu);
		const { onsaved } = setup();
		await userEvent.type(screen.getByLabelText('ID'), 'gpu');
		await userEvent.type(screen.getByLabelText('Name'), ' GPU box ');
		await userEvent.type(screen.getByLabelText('Base URL'), 'http://10.0.0.5:11434/v1');
		await userEvent.click(screen.getByRole('switch', { name: 'Requires an API key' }));
		await userEvent.click(save());

		await waitFor(() => expect(onsaved).toHaveBeenCalledWith(gpu));
		expect(api.customProviders.create).toHaveBeenCalledWith({
			id: 'custom-gpu',
			name: 'GPU box',
			baseUrl: 'http://10.0.0.5:11434/v1',
			keyRequired: true
		});
		expect(toasts.list.at(-1)?.text).toBe('GPU box added');
	});

	it('shows the engine refusing the URL, and stays open', async () => {
		vi.mocked(api.customProviders.create).mockRejectedValue(new Error('use an IPv4 address'));
		const { onsaved } = setup();
		await userEvent.type(screen.getByLabelText('ID'), 'lan');
		await userEvent.type(screen.getByLabelText('Name'), 'LAN');
		await userEvent.type(screen.getByLabelText('Base URL'), 'http://gpu.lan:11434/v1');
		await userEvent.click(save());

		expect(await screen.findByText('use an IPv4 address')).toBeInTheDocument();
		expect(onsaved).not.toHaveBeenCalled();
		expect(save()).toBeEnabled();
	});

	it('says it is saving while the engine answers', async () => {
		const answer = deferred<CustomProvider>();
		vi.mocked(api.customProviders.create).mockReturnValue(answer.promise);
		setup();
		await userEvent.type(screen.getByLabelText('ID'), 'gpu');
		await userEvent.type(screen.getByLabelText('Name'), 'GPU');
		await userEvent.type(screen.getByLabelText('Base URL'), 'http://10.0.0.5:11434/v1');
		await userEvent.click(save());
		expect(await screen.findByRole('button', { name: 'Saving…' })).toBeDisabled();
		answer.resolve(gpu);
	});

	it('cancels', async () => {
		const { oncancel } = setup();
		await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		expect(oncancel).toHaveBeenCalledOnce();
	});
});

describe('CustomProviderForm, changing one', () => {
	it('starts from it, keeps the id fixed and updates', async () => {
		vi.mocked(api.customProviders.update).mockResolvedValue({ ...gpu, name: 'GPU 2' });
		const { onsaved } = setup(gpu);
		expect(screen.getByLabelText('ID')).toBeDisabled();
		expect(screen.getByLabelText('ID')).toHaveValue('gpu');
		expect(screen.getByLabelText('Base URL')).toHaveValue('http://10.0.0.5:11434/v1');
		const name = screen.getByLabelText('Name');
		await userEvent.clear(name);
		await userEvent.type(name, 'GPU 2');
		await userEvent.click(save());

		await waitFor(() => expect(onsaved).toHaveBeenCalled());
		expect(api.customProviders.update).toHaveBeenCalledWith({ ...gpu, name: 'GPU 2' });
		expect(api.customProviders.create).not.toHaveBeenCalled();
		expect(toasts.list.at(-1)?.text).toBe('GPU 2 saved');
	});
});
