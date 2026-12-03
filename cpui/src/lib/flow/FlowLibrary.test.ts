import { render, screen, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { api } from '$lib/api';
import { session } from '$lib/app/session.svelte';
import type { Me } from '$lib/domain';
import { aFlow, fill } from '$test/fixtures/flow.svelte';
import { deferred } from '$test/helpers';
import FlowLibrary from './FlowLibrary.svelte';
import WithHeader from '$test/fixtures/WithHeader.svelte';

vi.mock('$lib/api', () => ({ api: { flows: { list: vi.fn(), create: vi.fn(), copy: vi.fn() } } }));
vi.mock('$lib/ui/toast.svelte', () => ({ toast: vi.fn() }));

const signIn = (role: 'member' | 'guest') =>
	(session.me = { user: { id: 'u1', handle: 'ada', name: 'Ada', role } } as Me);

const library = [
	aFlow({
		name: 'builder',
		shadowsBuiltin: true,
		operatesOn: 'ticket',
		configuredIn: [
			{ projectId: 'p1', projectName: 'apothecary', configurations: ['Fast', 'Careful', 'Docs'] },
			{ projectId: 'p2', projectName: 'docs-site', configurations: ['Docs builder'] }
		]
	}),
	aFlow({ name: 'nightly-audit', operatesOn: 'nothing' }),
	aFlow({ name: 'reviewer', builtin: true, operatesOn: 'merge_request' })
];
const row = (name: string) => screen.getByRole('link', { name }).closest('.r') as HTMLElement;

describe('FlowLibrary', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		signIn('member');
		vi.mocked(api.flows.list).mockResolvedValue(library);
	});

	it('holds a skeleton until the flows are in', () => {
		vi.mocked(api.flows.list).mockReturnValue(deferred<never>().promise);
		render(WithHeader, { props: { page: FlowLibrary, props: {} } });
		expect(document.querySelector('[aria-busy="true"]')).toBeInTheDocument();
	});

	it('lists each flow with what it starts on, its tags and where it is configured', async () => {
		render(WithHeader, { props: { page: FlowLibrary, props: {} } });
		await screen.findByRole('link', { name: 'builder' });
		const builder = within(row('builder'));
		expect(builder.getByText('shadows built-in')).toBeInTheDocument();
		expect(builder.getByText('a ticket')).toBeInTheDocument();
		const ws = builder.getByRole('link', { name: 'apothecary (3)' });
		expect(ws).toHaveAttribute('href', '/w/p1?tab=configurations');
		expect(ws).toHaveAttribute('title', 'Fast, Careful, Docs');
		expect(builder.getByRole('link', { name: 'docs-site (1)' })).toBeInTheDocument();
		expect(builder.getByRole('link', { name: 'Open' })).toHaveAttribute('href', '/flows/builder');

		const audit = within(row('nightly-audit'));
		expect(audit.getByText('nothing')).toBeInTheDocument();
		expect(audit.getByText('none')).toBeInTheDocument();

		const reviewer = within(row('reviewer'));
		expect(reviewer.getByText('built-in')).toBeInTheDocument();
		expect(reviewer.getByText('a merge request')).toBeInTheDocument();
	});

	it('says when there are none', async () => {
		vi.mocked(api.flows.list).mockResolvedValue([]);
		render(WithHeader, { props: { page: FlowLibrary, props: {} } });
		expect(await screen.findByText('No flows')).toBeInTheDocument();
	});

	it('shows a failure and retries', async () => {
		vi.mocked(api.flows.list).mockRejectedValueOnce(new Error('engine down'));
		render(WithHeader, { props: { page: FlowLibrary, props: {} } });
		expect(await screen.findByText('engine down')).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		expect(await screen.findByRole('link', { name: 'builder' })).toBeInTheDocument();
	});

	it('creates a flow from the skeleton and opens it', async () => {
		vi.mocked(api.flows.create).mockResolvedValue({ flow: aFlow({ name: 'mine' }), problems: [] });
		render(WithHeader, { props: { page: FlowLibrary, props: {} } });
		await screen.findByRole('link', { name: 'builder' });
		await userEvent.click(screen.getByRole('button', { name: /New flow/ }));
		await fill(screen.getByLabelText('Name'), 'mine');
		await userEvent.click(screen.getByRole('button', { name: 'Create & open' }));
		const [name, yaml] = vi.mocked(api.flows.create).mock.calls[0];
		expect(name).toBe('mine');
		expect(yaml).toMatch(/^name: mine\n/);
		expect(goto).toHaveBeenCalledWith('/flows/mine');
	});

	it('refuses a new flow under a name the library lists', async () => {
		render(WithHeader, { props: { page: FlowLibrary, props: {} } });
		await screen.findByRole('link', { name: 'builder' });
		await userEvent.click(screen.getByRole('button', { name: /New flow/ }));
		await fill(screen.getByLabelText('Name'), 'reviewer');
		expect(screen.getByRole('button', { name: 'Create & open' })).toBeDisabled();
	});

	it('copies a flow within the library and opens the copy', async () => {
		vi.mocked(api.flows.copy).mockResolvedValue(aFlow({ name: 'audit-2' }));
		render(WithHeader, { props: { page: FlowLibrary, props: {} } });
		await screen.findByRole('link', { name: 'builder' });
		await userEvent.click(within(row('nightly-audit')).getByRole('button', { name: 'Copy' }));
		await fill(screen.getByLabelText('Name'), 'audit-2');
		await userEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Copy' }));
		expect(api.flows.copy).toHaveBeenCalledWith('nightly-audit', 'audit-2');
		expect(goto).toHaveBeenCalledWith('/flows/audit-2');
	});

	it('closes its dialogs on Cancel', async () => {
		render(WithHeader, { props: { page: FlowLibrary, props: {} } });
		await screen.findByRole('link', { name: 'builder' });
		await userEvent.click(screen.getByRole('button', { name: /New flow/ }));
		await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		await userEvent.click(within(row('reviewer')).getByRole('button', { name: 'Copy' }));
		await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		expect(api.flows.create).not.toHaveBeenCalled();
		expect(api.flows.copy).not.toHaveBeenCalled();
	});

	it('lets a guest read the library and write nothing', async () => {
		signIn('guest');
		render(WithHeader, { props: { page: FlowLibrary, props: {} } });
		await screen.findByRole('link', { name: 'builder' });
		expect(screen.getByRole('button', { name: /New flow/ })).toBeDisabled();
		expect(within(row('builder')).getByRole('button', { name: 'Copy' })).toBeDisabled();
	});
});
