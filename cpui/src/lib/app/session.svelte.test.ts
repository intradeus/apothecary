import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { client } from '$lib/api/generated/client.gen';
import type { Me } from '$lib/domain';
import { session } from './session.svelte';

vi.mock('$lib/api', () => ({
	api: {
		auth: {
			status: vi.fn(),
			me: vi.fn(),
			setup: vi.fn(),
			login: vi.fn(),
			logout: vi.fn(),
			passkeyChallenge: vi.fn(),
			passkeyLogin: vi.fn()
		}
	}
}));

const me = (over: Partial<Me['user']> = {}) =>
	({ user: { id: 'u1', handle: 'lu', name: 'Lu', role: 'member', ...over } }) as Me;

beforeEach(() => {
	vi.resetAllMocks();
	session.ready = false;
	session.setupRequired = false;
	session.methods = [];
	session.me = null;
	session.error = '';
});

describe('session.load', () => {
	it('signs a browser with a session in', async () => {
		vi.mocked(api.auth.status).mockResolvedValue({
			setupRequired: false,
			methods: ['password'],
			version: 'v1'
		});
		vi.mocked(api.auth.me).mockResolvedValue(me({ name: 'Lucas' }));

		await session.load();

		expect(session.ready).toBe(true);
		expect(session.methods).toEqual(['password']);
		expect(session.user?.name).toBe('Lucas');
	});

	it('treats a failed me as signed out, not as an outage', async () => {
		vi.mocked(api.auth.status).mockResolvedValue({
			setupRequired: false,
			methods: ['password'],
			version: 'v1'
		});
		vi.mocked(api.auth.me).mockRejectedValue(new Error('401 Unauthorized'));

		await session.load();

		expect(session.ready).toBe(true);
		expect(session.me).toBeNull();
		expect(session.error).toBe('');
	});

	it('does not ask who is signed in when the instance has no account yet', async () => {
		vi.mocked(api.auth.status).mockResolvedValue({
			setupRequired: true,
			methods: [],
			version: 'v1'
		});

		await session.load();

		expect(session.setupRequired).toBe(true);
		expect(session.ready).toBe(true);
		expect(api.auth.me).not.toHaveBeenCalled();
	});

	it('stays not ready and says why when the engine is down', async () => {
		vi.mocked(api.auth.status).mockRejectedValue(new Error('engine unreachable'));

		await session.load();

		expect(session.ready).toBe(false);
		expect(session.error).toBe('engine unreachable');
	});

	it('clears the outage on a retry that works', async () => {
		vi.mocked(api.auth.status).mockRejectedValueOnce(new Error('engine unreachable'));
		await session.load();

		vi.mocked(api.auth.status).mockResolvedValue({
			setupRequired: false,
			methods: [],
			version: 'v1'
		});
		vi.mocked(api.auth.me).mockResolvedValue(me());
		await session.load();

		expect(session.error).toBe('');
		expect(session.ready).toBe(true);
	});
});

describe('session.user, role and admin', () => {
	it('derives them from me', () => {
		expect(session.user).toBeNull();
		expect(session.role).toBeNull();
		expect(session.admin).toBe(false);
		expect(session.guest).toBe(false);

		session.me = me({ role: 'admin', handle: 'root' });
		expect(session.user?.handle).toBe('root');
		expect(session.role).toBe('admin');
		expect(session.admin).toBe(true);
	});

	it.each(['member', 'guest'] as const)('does not make a %s an admin', (role) => {
		session.me = me({ role });
		expect(session.role).toBe(role);
		expect(session.admin).toBe(false);
	});

	it.each([
		['admin', false],
		['member', false],
		['guest', true]
	] as const)('reads an account whose role is %s as a guest: %s', (role, guest) => {
		session.me = me({ role });
		expect(session.guest).toBe(guest);
	});
});

describe('signing in and out', () => {
	it('signs in with what the page sends', async () => {
		vi.mocked(api.auth.login).mockResolvedValue(me());
		await session.login('lu', 'hunter22');
		expect(api.auth.login).toHaveBeenCalledWith('lu', 'hunter22');
		expect(session.user?.handle).toBe('lu');
	});

	it('lets a refused sign-in through to the page', async () => {
		vi.mocked(api.auth.login).mockRejectedValue(new Error('invalid credentials'));
		await expect(session.login('lu', 'nope')).rejects.toThrow('invalid credentials');
		expect(session.me).toBeNull();
	});

	it('ends the setup requirement once the first account exists', async () => {
		session.setupRequired = true;
		vi.mocked(api.auth.setup).mockResolvedValue(me({ role: 'admin' }));
		const account = { handle: 'lu', email: 'l@test', name: 'Lu', password: 'hunter22' };

		await session.setup(account);

		expect(api.auth.setup).toHaveBeenCalledWith(account);
		expect(session.setupRequired).toBe(false);
		expect(session.admin).toBe(true);
	});

	it('keeps the setup page up when the account is refused', async () => {
		session.setupRequired = true;
		vi.mocked(api.auth.setup).mockRejectedValue(new Error('handle taken'));
		await expect(
			session.setup({ handle: 'lu', email: 'l@test', name: '', password: 'hunter22' })
		).rejects.toThrow('handle taken');
		expect(session.setupRequired).toBe(true);
	});

	it('signs out', async () => {
		session.me = me();
		vi.mocked(api.auth.logout).mockResolvedValue(undefined);
		await session.logout();
		expect(session.me).toBeNull();
	});

	it('signs this browser out even when the engine cannot be told', async () => {
		session.me = me();
		vi.mocked(api.auth.logout).mockRejectedValue(new Error('engine down'));
		await expect(session.logout()).rejects.toThrow('engine down');
		expect(session.me).toBeNull();
	});

	it('picks up a profile edit', async () => {
		session.me = me({ name: 'Old' });
		vi.mocked(api.auth.me).mockResolvedValue(me({ name: 'New' }));
		await session.refresh();
		expect(session.user?.name).toBe('New');
	});
});

describe('signing in with a passkey', () => {
	const options = { publicKey: { challenge: 'AQID', timeout: 120000, rpId: 'apo.example' } };
	const assertion = {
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
	let get: ReturnType<typeof vi.fn>;
	beforeEach(() => {
		get = vi.fn();
		vi.stubGlobal('navigator', { credentials: { get } });
		vi.mocked(api.auth.passkeyChallenge).mockResolvedValue({ ceremony: 'cer', options });
	});
	afterEach(() => vi.unstubAllGlobals());

	it('begins, asks the browser with the decoded options, finishes and signs in', async () => {
		get.mockResolvedValue(assertion);
		vi.mocked(api.auth.passkeyLogin).mockResolvedValue(me({ name: 'Pk' }));
		const onBegin = vi.fn();
		const onChosen = vi.fn(() => expect(api.auth.passkeyLogin).not.toHaveBeenCalled());
		await session.loginWithPasskey({ onBegin, onChosen });
		expect(onBegin).toHaveBeenCalledWith(120000);
		expect(onChosen).toHaveBeenCalledOnce();
		const arg = get.mock.calls[0][0];
		expect(arg.mediation).toBeUndefined();
		expect(arg.signal).toBeUndefined();
		expect(Array.from(new Uint8Array(arg.publicKey.challenge))).toEqual([1, 2, 3]);
		expect(arg.publicKey.rpId).toBe('apo.example');
		expect(api.auth.passkeyLogin).toHaveBeenCalledWith('cer', {
			id: 'c',
			rawId: 'AQ',
			type: 'public-key',
			clientExtensionResults: {},
			response: { clientDataJSON: 'Ag', authenticatorData: 'Aw', signature: 'BA', userHandle: null }
		});
		expect(session.user?.name).toBe('Pk');
	});

	it('asks in the autofill when conditional, with the signal', async () => {
		get.mockResolvedValue(assertion);
		vi.mocked(api.auth.passkeyLogin).mockResolvedValue(me());
		const signal = new AbortController().signal;
		await session.loginWithPasskey({ conditional: true, signal });
		expect(get.mock.calls[0][0]).toMatchObject({ mediation: 'conditional', signal });
	});

	it('rejects a cancel without finishing', async () => {
		const onChosen = vi.fn();
		get.mockRejectedValue(new DOMException('no', 'NotAllowedError'));
		await expect(session.loginWithPasskey({ onChosen })).rejects.toMatchObject({
			name: 'NotAllowedError'
		});
		get.mockResolvedValue(null);
		await expect(session.loginWithPasskey({ onChosen })).rejects.toMatchObject({
			name: 'NotAllowedError'
		});
		expect(onChosen).not.toHaveBeenCalled();
		expect(api.auth.passkeyLogin).not.toHaveBeenCalled();
		expect(session.me).toBeNull();
	});

	it('offers passkeys only when the instance has them and the browser can', () => {
		vi.stubGlobal('PublicKeyCredential', undefined);
		session.methods = ['password', 'passkey'];
		expect(session.passkeyOffered).toBe(false);
		vi.stubGlobal('PublicKeyCredential', function () {});
		expect(session.passkeyOffered).toBe(true);
		session.methods = ['password'];
		expect(session.passkeyOffered).toBe(false);
	});
});

describe('a 401 from any later call', () => {
	const answer = (status: number) =>
		client.get({
			baseUrl: 'http://engine.test',
			url: '/api/anything',
			fetch: async () => new Response('{}', { status })
		});

	it('drops the shell back to sign-in, through the real transport', async () => {
		session.ready = true;
		session.me = me();

		await answer(401);

		expect(session.user).toBeNull();
		expect(session.ready).toBe(true);
		expect(session.error).toBe('');
	});

	it('leaves the session alone on any other failure', async () => {
		session.me = me();
		await answer(403);
		await answer(500);
		expect(session.user).not.toBeNull();
	});

	it('is harmless while signed out', () => {
		session.setupRequired = true;
		session.expire();
		expect(session.me).toBeNull();
		expect(session.setupRequired).toBe(true);
	});
});
