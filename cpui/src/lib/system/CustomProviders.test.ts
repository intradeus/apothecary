import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { CustomProvider } from '$lib/domain';
import { confirmState } from '$lib/ui/confirm.svelte';
import { toasts } from '$lib/ui/toast.svelte';
import { confirmed } from '$test/fixtures/app.svelte';
import { deferred } from '$test/helpers';
import CustomProviders from './CustomProviders.svelte';

vi.mock('$lib/api', () => ({
	api: {
		customProviders: {
			list: vi.fn(),
			create: vi.fn(),
			update: vi.fn(),
			remove: vi.fn(),
			test: vi.fn()
		}
	}
}));

const gpu: CustomProvider = {
	id: 'custom-gpu',
	name: 'GPU box',
	baseUrl: 'http://10.0.0.5:11434/v1',
	keyRequired: false
};
const hosted: CustomProvider = {
	id: 'custom-hosted',
	name: 'Hosted',
	baseUrl: 'https://llm.example.test/v1',
	keyRequired: true
};
const setup = async (list: CustomProvider[] = [gpu]) => {
	vi.mocked(api.customProviders.list).mockResolvedValue(list);
	const onchanged = vi.fn();
	render(CustomProviders, { onchanged });
	await waitFor(() => expect(api.customProviders.list).toHaveBeenCalled());
	return { onchanged };
};
const card = async (name: string) =>
	(await screen.findByText(name, { selector: '.nm' })).closest('article') as HTMLElement;

beforeEach(() => {
	vi.resetAllMocks();
	toasts.list = [];
	confirmState.current = null;
});

describe('CustomProviders, the list', () => {
	it('shows each endpoint: its id, base URL and whether it takes a key', async () => {
		await setup([gpu, hosted]);
		const g = within(await card('GPU box'));
		expect(g.getByText('custom-gpu')).toBeInTheDocument();
		expect(g.getByText('http://10.0.0.5:11434/v1')).toBeInTheDocument();
		expect(g.getByText('none needed')).toBeInTheDocument();
		expect(g.getByText('not tested')).toBeInTheDocument();
		expect(within(await card('Hosted')).getByText('required')).toBeInTheDocument();
	});

	it('says when there are none', async () => {
		await setup([]);
		expect(await screen.findByText('No custom endpoints')).toBeInTheDocument();
	});

	it('shows a failed load, and retries', async () => {
		vi.mocked(api.customProviders.list).mockRejectedValueOnce(new Error('down'));
		render(CustomProviders, { onchanged: vi.fn() });
		expect(await screen.findByText('down')).toBeInTheDocument();
		vi.mocked(api.customProviders.list).mockResolvedValue([gpu]);
		await userEvent.click(screen.getByRole('button', { name: /retry/i }));
		expect(await card('GPU box')).toBeInTheDocument();
	});
});

describe('CustomProviders, adding and editing', () => {
	it('opens the add form, and a saved endpoint reloads the list and tells the page', async () => {
		const { onchanged } = await setup([]);
		await userEvent.click(screen.getByRole('button', { name: 'Add endpoint' }));
		expect(screen.queryByText('No custom endpoints')).not.toBeInTheDocument();
		vi.mocked(api.customProviders.create).mockResolvedValue(gpu);
		vi.mocked(api.customProviders.list).mockResolvedValue([gpu]);
		await userEvent.type(screen.getByLabelText('ID'), 'gpu');
		await userEvent.type(screen.getByLabelText('Name'), 'GPU box');
		await userEvent.type(screen.getByLabelText('Base URL'), 'http://10.0.0.5:11434/v1');
		await userEvent.click(screen.getByRole('button', { name: 'Save endpoint' }));

		expect(await card('GPU box')).toBeInTheDocument();
		expect(onchanged).toHaveBeenCalledOnce();
		expect(screen.queryByRole('button', { name: 'Save endpoint' })).not.toBeInTheDocument();
	});

	it('closes the add form on cancel', async () => {
		await setup([]);
		await userEvent.click(screen.getByRole('button', { name: 'Add endpoint' }));
		await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		await waitFor(() =>
			expect(screen.queryByRole('button', { name: 'Save endpoint' })).not.toBeInTheDocument()
		);
	});

	it('edits one in place, and closes the editor on cancel', async () => {
		await setup();
		const c = within(await card('GPU box'));
		await userEvent.click(c.getByRole('button', { name: 'Edit' }));
		expect(c.getByLabelText('ID')).toHaveValue('gpu');
		await userEvent.click(c.getByRole('button', { name: 'Cancel' }));
		await waitFor(() => expect(c.queryByLabelText('ID')).not.toBeInTheDocument());
	});
});

describe('CustomProviders, testing', () => {
	it('shows the models the engine listed', async () => {
		vi.mocked(api.customProviders.test).mockResolvedValue({
			ok: true,
			models: ['acme-large', 'acme-small']
		});
		await setup();
		const c = within(await card('GPU box'));
		await userEvent.click(c.getByRole('button', { name: 'Test' }));
		expect(await c.findByText('2 models')).toBeInTheDocument();
		expect(c.getByText('acme-large, acme-small')).toBeInTheDocument();
		expect(api.customProviders.test).toHaveBeenCalledWith('custom-gpu');
	});

	it('runs visibly', async () => {
		const answer = deferred<{ ok: boolean; models: string[] }>();
		vi.mocked(api.customProviders.test).mockReturnValue(answer.promise);
		await setup();
		const c = within(await card('GPU box'));
		await userEvent.click(c.getByRole('button', { name: 'Test' }));
		expect(c.getByText('testing…')).toBeInTheDocument();
		expect(c.getByRole('button', { name: 'Test' })).toBeDisabled();
		answer.resolve({ ok: true, models: [] });
		expect(await c.findByText('0 models')).toBeInTheDocument();
	});

	it('warns when it asks for a key to list them', async () => {
		vi.mocked(api.customProviders.test).mockResolvedValue({
			ok: true,
			models: [],
			warning: 'asks for an API key'
		});
		await setup();
		const c = within(await card('GPU box'));
		await userEvent.click(c.getByRole('button', { name: 'Test' }));
		expect(await c.findByText('ok, unverified')).toBeInTheDocument();
		expect(c.getByText('asks for an API key')).toBeInTheDocument();
	});

	it.each([
		[
			'the engine reports it out of reach',
			() => Promise.resolve({ ok: false, error: 'unreachable', models: [] })
		],
		['the request fails', () => Promise.reject(new Error('unreachable'))]
	])('shows a failure when %s', async (_, answer) => {
		vi.mocked(api.customProviders.test).mockImplementation(answer);
		await setup();
		const c = within(await card('GPU box'));
		await userEvent.click(c.getByRole('button', { name: 'Test' }));
		expect(await c.findByText('unreachable')).toBeInTheDocument();
	});
});

describe('CustomProviders, deleting', () => {
	it('does nothing when the dialog is declined', async () => {
		await setup();
		await userEvent.click(within(await card('GPU box')).getByRole('button', { name: 'Delete' }));
		await confirmed(false);
		await Promise.resolve();
		expect(api.customProviders.remove).not.toHaveBeenCalled();
	});

	it('removes it, reloads and tells the page', async () => {
		vi.mocked(api.customProviders.remove).mockResolvedValue(undefined as never);
		const { onchanged } = await setup();
		await userEvent.click(within(await card('GPU box')).getByRole('button', { name: 'Delete' }));
		vi.mocked(api.customProviders.list).mockResolvedValue([]);
		await confirmed(true);
		await waitFor(() => expect(onchanged).toHaveBeenCalledOnce());
		expect(api.customProviders.remove).toHaveBeenCalledWith('custom-gpu');
		expect(toasts.list.at(-1)?.text).toBe('GPU box deleted');
		expect(await screen.findByText('No custom endpoints')).toBeInTheDocument();
	});

	it('shows the refusal while a credential uses it', async () => {
		vi.mocked(api.customProviders.remove).mockRejectedValue(new Error('used by 1 credential(s)'));
		const { onchanged } = await setup();
		const c = within(await card('GPU box'));
		await userEvent.click(c.getByRole('button', { name: 'Delete' }));
		await confirmed(true);
		expect(await c.findByText('used by 1 credential(s)')).toBeInTheDocument();
		expect(onchanged).not.toHaveBeenCalled();
	});
});
