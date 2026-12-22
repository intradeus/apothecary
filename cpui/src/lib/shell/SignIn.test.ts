import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { Me } from '$lib/domain';
import { session } from '$lib/app/session.svelte';
import { settled } from '$test/fixtures/run-components';
import { deferred } from '$test/helpers';
import SignIn from './SignIn.svelte';

vi.mock('$lib/api', () => ({
	api: { auth: { login: vi.fn(), passkeyChallenge: vi.fn(), passkeyLogin: vi.fn() } }
}));

const me = { user: { id: 'u', handle: 'lu', name: 'Lu', role: 'member' } } as Me;
const action = () => screen.getByRole('button', { name: 'Sign in' });

async function fill(login: string, password: string) {
	await userEvent.type(screen.getByLabelText('Handle or email'), login);
	await userEvent.type(screen.getByLabelText('Password'), password);
}

beforeEach(() => {
	vi.resetAllMocks();
	session.me = null;
	session.methods = ['password'];
});

describe('SignIn', () => {
	it('signs in with the login trimmed and the password as typed', async () => {
		vi.mocked(api.auth.login).mockResolvedValue(me);
		render(SignIn);
		await fill('  lu ', ' secret ');
		await userEvent.click(action());

		expect(api.auth.login).toHaveBeenCalledWith('lu', ' secret ');
		expect(session.user?.handle).toBe('lu');
	});

	it('submits on Enter in a field', async () => {
		vi.mocked(api.auth.login).mockResolvedValue(me);
		render(SignIn);
		await fill('lu', 'secret{Enter}');
		expect(api.auth.login).toHaveBeenCalledOnce();
	});

	it('does not send an empty form', async () => {
		render(SignIn);
		await userEvent.click(action());
		expect(api.auth.login).not.toHaveBeenCalled();
	});

	it('holds the button while the engine answers', async () => {
		const login = deferred<Me>();
		vi.mocked(api.auth.login).mockReturnValue(login.promise);
		render(SignIn);
		await fill('lu', 'secret');
		await userEvent.click(action());

		expect(action()).toBeDisabled();
		login.resolve(me);
		await waitFor(() => expect(action()).toBeEnabled());
	});

	it('relays what the engine said and lets the person try again', async () => {
		vi.mocked(api.auth.login).mockRejectedValueOnce(new Error('too many attempts'));
		render(SignIn);
		await fill('lu', 'wrong');
		await userEvent.click(action());

		expect(await screen.findByText('too many attempts')).toBeInTheDocument();
		expect(action()).toBeEnabled();

		vi.mocked(api.auth.login).mockResolvedValueOnce(me);
		await userEvent.click(action());
		await waitFor(() => expect(screen.queryByText('too many attempts')).not.toBeInTheDocument());
	});

	it('names the page', () => {
		render(SignIn);
		expect(document.title).toBe('Sign in · Apothecary');
	});

	it('asks a phone for the right keyboard and lets the password manager fill it', () => {
		render(SignIn);
		const login = screen.getByLabelText('Handle or email');
		expect(login).toHaveAttribute('autocomplete', 'username webauthn');
		expect(login).toHaveAttribute('inputmode', 'email');
		expect(login).toHaveAttribute('autocapitalize', 'none');
		expect(login).toHaveAttribute('enterkeyhint', 'next');
		const pw = screen.getByLabelText('Password');
		expect(pw).toHaveAttribute('autocomplete', 'current-password');
		expect(pw).toHaveAttribute('enterkeyhint', 'go');
	});
});

// --- passkeys ------------------------------------------------------------------

const OPTIONS = { publicKey: { challenge: 'AQID', timeout: 120000, rpId: 'apo.example' } };
const ASSERTION = {
	id: 'c',
	rawId: new Uint8Array([1]).buffer,
	type: 'public-key',
	response: {
		clientDataJSON: new Uint8Array([2]).buffer,
		authenticatorData: new Uint8Array([3]).buffer,
		signature: new Uint8Array([4]).buffer,
		userHandle: null
	}
};
const passkeyButton = () => screen.queryByRole('button', { name: 'Sign in with a passkey' });

let get: ReturnType<typeof vi.fn>;
/** A request that waits until it is aborted, as the autofill's does. */
const waitsForAbort = (o: CredentialRequestOptions) =>
	new Promise((_, reject) =>
		o.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
	);

function browser(autofill: boolean | Promise<boolean> | undefined) {
	const pkc = Object.assign(function () {}, {
		...(autofill === undefined
			? {}
			: { isConditionalMediationAvailable: vi.fn().mockResolvedValue(autofill) })
	});
	vi.stubGlobal('PublicKeyCredential', pkc);
	get = vi.fn();
	Object.defineProperty(navigator, 'credentials', { value: { get }, configurable: true });
}

describe('SignIn with a passkey', () => {
	beforeEach(() => {
		session.methods = ['password', 'passkey'];
		vi.mocked(api.auth.passkeyChallenge).mockResolvedValue({ ceremony: 'cer', options: OPTIONS });
	});
	afterEach(() => {
		vi.unstubAllGlobals();
		vi.useRealTimers();
	});

	it('offers no button when the instance has passkeys off', () => {
		browser(false);
		session.methods = ['password'];
		render(SignIn);
		expect(passkeyButton()).toBeNull();
	});

	it('offers no button when the browser cannot use a passkey', () => {
		browser(false);
		vi.stubGlobal('PublicKeyCredential', undefined);
		render(SignIn);
		expect(passkeyButton()).toBeNull();
		expect(api.auth.passkeyChallenge).not.toHaveBeenCalled();
	});

	it('signs in with the button', async () => {
		browser(undefined);
		get.mockResolvedValue(ASSERTION);
		vi.mocked(api.auth.passkeyLogin).mockResolvedValue(me);
		render(SignIn);
		const b = passkeyButton()!;
		expect(b).toHaveAttribute('type', 'button');
		await userEvent.click(b);
		expect(get.mock.calls[0][0].mediation).toBeUndefined();
		expect(api.auth.passkeyLogin).toHaveBeenCalledWith('cer', expect.objectContaining({ id: 'c' }));
		expect(session.user?.handle).toBe('lu');
	});

	it('holds only its own button while the passkey is asked for', async () => {
		browser(undefined);
		const asked = deferred<unknown>();
		get.mockReturnValue(asked.promise);
		vi.mocked(api.auth.passkeyLogin).mockResolvedValue(me);
		render(SignIn);
		await userEvent.click(passkeyButton()!);
		expect(passkeyButton()).toBeDisabled();
		expect(action()).toBeEnabled();
		expect(screen.getByLabelText('Password')).toBeEnabled();
		asked.resolve(ASSERTION);
		await waitFor(() => expect(passkeyButton()).toBeEnabled());
	});

	it('says a cancel, then the engine’s refusal, and the password still signs in', async () => {
		browser(undefined);
		get.mockRejectedValueOnce(new DOMException('no', 'NotAllowedError'));
		render(SignIn);
		await userEvent.click(passkeyButton()!);
		expect(await screen.findByText('Passkey sign-in was cancelled')).toBeInTheDocument();
		expect(api.auth.passkeyLogin).not.toHaveBeenCalled();

		get.mockResolvedValueOnce(ASSERTION);
		vi.mocked(api.auth.passkeyLogin).mockRejectedValueOnce(new Error('invalid credentials'));
		await userEvent.click(passkeyButton()!);
		expect(await screen.findByText('invalid credentials')).toBeInTheDocument();
		expect(screen.queryByText('Passkey sign-in was cancelled')).not.toBeInTheDocument();

		vi.mocked(api.auth.login).mockResolvedValue(me);
		await fill('lu', 'secret');
		await userEvent.click(action());
		expect(api.auth.login).toHaveBeenCalledWith('lu', 'secret');
	});

	it('arms no autofill when the browser has none', async () => {
		browser(false);
		render(SignIn);
		await Promise.resolve();
		await Promise.resolve();
		expect(api.auth.passkeyChallenge).not.toHaveBeenCalled();
		expect(passkeyButton()).toBeInTheDocument();
	});

	it('arms one conditional request and signs in from the autofill', async () => {
		browser(true);
		get.mockResolvedValue(ASSERTION);
		vi.mocked(api.auth.passkeyLogin).mockResolvedValue(me);
		render(SignIn);
		await waitFor(() => expect(session.user?.handle).toBe('lu'));
		expect(get).toHaveBeenCalledOnce();
		expect(get.mock.calls[0][0].mediation).toBe('conditional');
		expect(screen.getByLabelText('Handle or email').getAttribute('autocomplete')).toContain(
			'webauthn'
		);
	});

	it('aborts the autofill when the page goes', async () => {
		browser(true);
		get.mockImplementation(waitsForAbort);
		const { unmount } = render(SignIn);
		await waitFor(() => expect(get).toHaveBeenCalledOnce());
		const signal: AbortSignal = get.mock.calls[0][0].signal;
		unmount();
		expect(signal.aborted).toBe(true);
		await Promise.resolve();
		expect(get).toHaveBeenCalledOnce();
	});

	it('aborts the autofill before the button asks, and arms it again after a failure', async () => {
		browser(true);
		get.mockImplementationOnce(waitsForAbort);
		render(SignIn);
		await waitFor(() => expect(get).toHaveBeenCalledOnce());
		const first: AbortSignal = get.mock.calls[0][0].signal;

		get.mockImplementationOnce(async (o: CredentialRequestOptions) => {
			expect(first.aborted).toBe(true);
			expect(o.mediation).toBeUndefined();
			throw new DOMException('no', 'NotAllowedError');
		});
		get.mockImplementation(waitsForAbort);
		await userEvent.click(passkeyButton()!);
		expect(await screen.findByText('Passkey sign-in was cancelled')).toBeInTheDocument();
		await waitFor(() => expect(get).toHaveBeenCalledTimes(3));
		expect(get.mock.calls[2][0].mediation).toBe('conditional');
	});

	it('arms the autofill again after a failed attempt from it', async () => {
		browser(true);
		get.mockResolvedValueOnce(ASSERTION).mockImplementation(waitsForAbort);
		vi.mocked(api.auth.passkeyLogin).mockRejectedValueOnce(new Error('invalid credentials'));
		render(SignIn);
		expect(await screen.findByText('invalid credentials')).toBeInTheDocument();
		await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
		expect(get.mock.calls[1][0].mediation).toBe('conditional');
	});

	it('arms it again, silently, after the autofill was dismissed', async () => {
		browser(true);
		get.mockRejectedValueOnce(new DOMException('no', 'NotAllowedError'));
		get.mockImplementation(waitsForAbort);
		render(SignIn);
		await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
		expect(screen.queryByText('Passkey sign-in was cancelled')).not.toBeInTheDocument();
	});

	it('stops the autofill when no ceremony can begin', async () => {
		browser(true);
		vi.mocked(api.auth.passkeyChallenge).mockRejectedValue(new Error('passkeys are off'));
		render(SignIn);
		expect(await screen.findByText('passkeys are off')).toBeInTheDocument();
		expect(api.auth.passkeyChallenge).toHaveBeenCalledOnce();
	});

	it('says a request the browser refuses outright, and asks no more', async () => {
		browser(true);
		get.mockRejectedValueOnce(new DOMException('bad rp id', 'SecurityError'));
		get.mockImplementation(waitsForAbort);
		render(SignIn);
		expect(await screen.findByText('bad rp id')).toBeInTheDocument();
		await settled();
		expect(api.auth.passkeyChallenge).toHaveBeenCalledOnce();
		expect(get).toHaveBeenCalledOnce();
	});

	it('arms no autofill under the button’s request, however late it is found', async () => {
		const found = deferred<boolean>();
		browser(found.promise);
		const asked = deferred<unknown>();
		get.mockReturnValueOnce(asked.promise).mockImplementation(waitsForAbort);
		render(SignIn);
		await userEvent.click(passkeyButton()!);
		await waitFor(() => expect(get).toHaveBeenCalledOnce());

		found.resolve(true);
		await settled();
		expect(get).toHaveBeenCalledOnce();
		expect(api.auth.passkeyChallenge).toHaveBeenCalledOnce();

		asked.reject(new DOMException('no', 'NotAllowedError'));
		expect(await screen.findByText('Passkey sign-in was cancelled')).toBeInTheDocument();
		await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
		expect(get.mock.calls[1][0].mediation).toBe('conditional');
		expect(passkeyButton()).toBeEnabled();
	});

	it('arms the autofill again when its ceremony lapses', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		browser(true);
		get.mockImplementation(waitsForAbort);
		render(SignIn);
		await vi.waitFor(() => expect(get).toHaveBeenCalledOnce());
		const first: AbortSignal = get.mock.calls[0][0].signal;
		await vi.advanceTimersByTimeAsync(120000);
		expect(first.aborted).toBe(true);
		await vi.waitFor(() => expect(get).toHaveBeenCalledTimes(2));
		expect(get.mock.calls[1][0].mediation).toBe('conditional');
	});

	it('keeps to one ceremony with no timeout', async () => {
		browser(true);
		vi.mocked(api.auth.passkeyChallenge).mockResolvedValue({
			ceremony: 'cer',
			options: { publicKey: { challenge: 'AQ' } }
		});
		get.mockImplementation(waitsForAbort);
		render(SignIn);
		await waitFor(() => expect(get).toHaveBeenCalledOnce());
	});
});
