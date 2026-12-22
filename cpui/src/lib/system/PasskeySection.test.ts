import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { session } from '$lib/app/session.svelte';
import type { Me, Passkey } from '$lib/domain';
import { confirmState } from '$lib/ui/confirm.svelte';
import { toasts } from '$lib/ui/toast.svelte';
import { confirmed } from '$test/fixtures/app.svelte';
import { deferred } from '$test/helpers';
import PasskeySection from './PasskeySection.svelte';

vi.mock('$lib/api', () => ({
	api: {
		auth: {
			me: vi.fn(),
			passkeys: vi.fn(),
			passkeyRegistration: vi.fn(),
			addPasskey: vi.fn(),
			renamePasskey: vi.fn(),
			removePasskey: vi.fn()
		}
	}
}));

const aKey = (over: Partial<Passkey> = {}): Passkey => ({
	id: 'k1',
	label: 'laptop',
	createdAt: new Date(Date.now() - 2 * 86_400_000).toISOString(),
	...over
});
const OPTIONS = {
	publicKey: {
		rp: { name: 'Apothecary', id: 'apo.example' },
		user: { name: 'lu', displayName: 'lu', id: 'AQI' },
		challenge: 'AQID',
		pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
		timeout: 120000,
		excludeCredentials: [{ type: 'public-key', id: 'AQ' }]
	}
};
const ATTESTATION = {
	id: 'c',
	rawId: new Uint8Array([1]).buffer,
	type: 'public-key',
	response: {
		clientDataJSON: new Uint8Array([2]).buffer,
		attestationObject: new Uint8Array([3]).buffer
	}
};

let create: ReturnType<typeof vi.fn>;
const nameField = () => screen.getByLabelText('Name');
const addButton = () => screen.getByRole('button', { name: /Add a passkey/ });

beforeEach(() => {
	vi.resetAllMocks();
	confirmState.current = null;
	toasts.list = [];
	session.methods = ['password', 'passkey'];
	vi.stubGlobal('PublicKeyCredential', function () {});
	create = vi.fn();
	Object.defineProperty(navigator, 'credentials', { value: { create }, configurable: true });
	vi.mocked(api.auth.me).mockResolvedValue({ user: { id: 'u' }, methods: ['password'] } as Me);
	vi.mocked(api.auth.passkeyRegistration).mockResolvedValue({ ceremony: 'cer', options: OPTIONS });
});
afterEach(() => vi.unstubAllGlobals());

describe('PasskeySection', () => {
	it('lists each passkey with when it was made and last used', async () => {
		vi.mocked(api.auth.passkeys).mockResolvedValue([
			aKey(),
			aKey({ id: 'k2', label: 'phone', lastUsedAt: new Date().toISOString() })
		]);
		render(PasskeySection);
		expect(await screen.findByText('laptop')).toBeInTheDocument();
		expect(screen.getByText('phone')).toBeInTheDocument();
		expect(screen.getByText(/created .* · never used/)).toHaveClass('wide-only');
		expect(screen.getByText(/· last used/)).toBeInTheDocument();
	});

	it('says there are none yet', async () => {
		vi.mocked(api.auth.passkeys).mockResolvedValue([]);
		render(PasskeySection);
		expect(await screen.findByText('No passkeys yet')).toBeInTheDocument();
	});

	it('adds a passkey: challenge, the browser, then the engine, and refreshes the session', async () => {
		vi.mocked(api.auth.passkeys).mockResolvedValueOnce([]).mockResolvedValue([aKey()]);
		create.mockResolvedValue(ATTESTATION);
		vi.mocked(api.auth.addPasskey).mockResolvedValue(aKey());
		render(PasskeySection);
		await screen.findByText('No passkeys yet');
		await userEvent.type(nameField(), '  laptop ');
		await userEvent.click(addButton());

		await waitFor(() => expect(api.auth.me).toHaveBeenCalled());
		const pk = create.mock.calls[0][0].publicKey;
		expect(Array.from(new Uint8Array(pk.challenge))).toEqual([1, 2, 3]);
		expect(Array.from(new Uint8Array(pk.user.id))).toEqual([1, 2]);
		expect(api.auth.addPasskey).toHaveBeenCalledWith('cer', 'laptop', {
			id: 'c',
			rawId: 'AQ',
			type: 'public-key',
			clientExtensionResults: {},
			response: { clientDataJSON: 'Ag', attestationObject: 'Aw' }
		});
		expect(await screen.findByText('laptop')).toBeInTheDocument();
		expect(toasts.list.map((x) => x.text)).toContain('Passkey added');
		expect(nameField()).toHaveValue('');
	});

	it('holds Add while the passkey is made', async () => {
		vi.mocked(api.auth.passkeys).mockResolvedValue([]);
		const made = deferred<unknown>();
		create.mockReturnValue(made.promise);
		vi.mocked(api.auth.addPasskey).mockResolvedValue(aKey());
		render(PasskeySection);
		await userEvent.type(nameField(), 'laptop');
		await userEvent.click(addButton());
		expect(addButton()).toBeDisabled();
		made.resolve(ATTESTATION);
		await waitFor(() => expect(addButton()).toBeEnabled());
	});

	it('says a cancelled add inline and posts nothing', async () => {
		vi.mocked(api.auth.passkeys).mockResolvedValue([]);
		create.mockRejectedValueOnce(new DOMException('no', 'NotAllowedError'));
		render(PasskeySection);
		await userEvent.type(nameField(), 'laptop');
		await userEvent.click(addButton());
		expect(await screen.findByText('Adding the passkey was cancelled')).toBeInTheDocument();
		create.mockResolvedValueOnce(null);
		await userEvent.click(addButton());
		await waitFor(() => expect(create).toHaveBeenCalledTimes(2));
		expect(await screen.findByText('Adding the passkey was cancelled')).toBeInTheDocument();
		expect(api.auth.addPasskey).not.toHaveBeenCalled();
	});

	it('relays the engine’s refusal of an add', async () => {
		vi.mocked(api.auth.passkeys).mockResolvedValue([]);
		create.mockResolvedValue(ATTESTATION);
		vi.mocked(api.auth.addPasskey).mockRejectedValue(new Error('already registered'));
		render(PasskeySection);
		await userEvent.type(nameField(), 'laptop');
		await userEvent.click(addButton());
		expect(await screen.findByText('already registered')).toBeInTheDocument();
	});

	it('renames a passkey in its row, or leaves it', async () => {
		vi.mocked(api.auth.passkeys)
			.mockResolvedValueOnce([aKey()])
			.mockResolvedValue([aKey({ label: 'work laptop' })]);
		vi.mocked(api.auth.renamePasskey).mockResolvedValue(aKey({ label: 'work laptop' }));
		render(PasskeySection);
		await screen.findByText('laptop');

		await userEvent.click(screen.getByRole('button', { name: 'Rename' }));
		await userEvent.type(screen.getByLabelText('New name for laptop'), 'x');
		await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		expect(screen.queryByLabelText('New name for laptop')).not.toBeInTheDocument();
		expect(api.auth.renamePasskey).not.toHaveBeenCalled();

		await userEvent.click(screen.getByRole('button', { name: 'Rename' }));
		const field = screen.getByLabelText('New name for laptop');
		expect(field).toHaveValue('laptop');
		await userEvent.clear(field);
		await userEvent.type(field, ' work laptop ');
		await userEvent.click(screen.getByRole('button', { name: 'Save' }));
		expect(api.auth.renamePasskey).toHaveBeenCalledWith('k1', 'work laptop');
		expect(await screen.findByText('work laptop')).toBeInTheDocument();
		expect(toasts.list.map((x) => x.text)).toContain('Passkey renamed');
	});

	it('shows a refused rename in the pane', async () => {
		vi.mocked(api.auth.passkeys).mockResolvedValue([aKey()]);
		vi.mocked(api.auth.renamePasskey).mockRejectedValue(new Error('label too long'));
		render(PasskeySection);
		await screen.findByText('laptop');
		await userEvent.click(screen.getByRole('button', { name: 'Rename' }));
		await userEvent.click(screen.getByRole('button', { name: 'Save' }));
		expect(await screen.findByText('label too long')).toBeInTheDocument();
	});

	it('removes a passkey after the confirm', async () => {
		vi.mocked(api.auth.passkeys).mockResolvedValueOnce([aKey()]).mockResolvedValue([]);
		vi.mocked(api.auth.removePasskey).mockResolvedValue(undefined);
		render(PasskeySection);
		await screen.findByText('laptop');

		await userEvent.click(screen.getByRole('button', { name: 'Remove' }));
		expect((await confirmed(false)).title).toBe('Remove · laptop');
		expect(api.auth.removePasskey).not.toHaveBeenCalled();

		await userEvent.click(screen.getByRole('button', { name: 'Remove' }));
		await confirmed(true);
		await waitFor(() => expect(api.auth.removePasskey).toHaveBeenCalledWith('k1'));
		expect(await screen.findByText('No passkeys yet')).toBeInTheDocument();
		expect(api.auth.me).toHaveBeenCalled();
	});

	it('shows the engine’s refusal to remove the last way to sign in', async () => {
		vi.mocked(api.auth.passkeys).mockResolvedValue([aKey()]);
		vi.mocked(api.auth.removePasskey).mockRejectedValue(
			new Error('this is your last way to sign in: add another before removing it')
		);
		render(PasskeySection);
		await screen.findByText('laptop');
		await userEvent.click(screen.getByRole('button', { name: 'Remove' }));
		await confirmed(true);
		expect(
			await screen.findByText('this is your last way to sign in: add another before removing it')
		).toBeInTheDocument();
		expect(screen.getByText('laptop')).toBeInTheDocument();
	});

	it('hides Add when passkeys are not offered, and still lists the rows', async () => {
		session.methods = ['password'];
		vi.mocked(api.auth.passkeys).mockResolvedValue([aKey()]);
		render(PasskeySection);
		const row = (await screen.findByText('laptop')).closest('.prow') as HTMLElement;
		expect(within(row).getByRole('button', { name: 'Remove' })).toBeInTheDocument();
		expect(screen.queryByRole('button', { name: /Add a passkey/ })).not.toBeInTheDocument();
	});

	it('shows nothing when passkeys are not offered and there are none', async () => {
		vi.stubGlobal('PublicKeyCredential', undefined);
		vi.mocked(api.auth.passkeys).mockResolvedValue([]);
		const { container } = render(PasskeySection);
		await waitFor(() => expect(api.auth.passkeys).toHaveBeenCalled());
		expect(container.querySelector('section')).toBeNull();
	});

	it('says when the list cannot be read', async () => {
		session.methods = ['password'];
		vi.mocked(api.auth.passkeys).mockRejectedValue(new Error('engine down'));
		render(PasskeySection);
		expect(await screen.findByText('engine down')).toBeInTheDocument();
	});
});
