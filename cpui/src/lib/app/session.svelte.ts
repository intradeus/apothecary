// Who is signed in (TODO 25). The shell asks the engine once at boot: does
// the instance need its first account, and is this browser signed in? Until
// it knows, nothing renders; then the setup page, the sign-in page or the
// app. A 401 from any later call (signed out elsewhere, session expired,
// account disabled) drops the shell back to sign-in without a reload.

import { errorMessage } from '$lib/core/errors';
import { api } from '$lib/api';
import { onUnauthorized } from '$lib/api/client';
import {
	assertionJSON,
	ceremonyTimeout,
	passkeysSupported,
	requestOptions
} from '$lib/core/webauthn';
import type { Me, User, UserRole } from '$lib/domain';

class Session {
	/** The boot check has answered. */
	ready = $state(false);
	/** No account exists yet: the setup page is the only page. */
	setupRequired = $state(false);
	/** Authentication methods the instance offers ('password', …). */
	methods = $state<string[]>([]);
	me = $state<Me | null>(null);
	/** The boot check failed (the engine is down): shown instead of a page. */
	error = $state('');

	readonly user = $derived<User | null>(this.me?.user ?? null);
	/** The instance role; null while signed out. */
	readonly role = $derived<UserRole | null>(this.me?.user.role ?? null);
	/** Administers the instance: accounts, limits, the provisioner. */
	readonly admin = $derived(this.role === 'admin');
	/** Creates no workshop of its own (the engine answers 403): works only in
	 *  the ones shared with it. */
	readonly guest = $derived(this.role === 'guest');

	/** The instance has passkeys on and this browser can use one. */
	get passkeyOffered(): boolean {
		return this.methods.includes('passkey') && passkeysSupported();
	}

	constructor() {
		onUnauthorized(() => this.expire());
	}

	/** The boot check. Safe to call again (a retry after an outage). */
	async load() {
		this.error = '';
		try {
			const status = await api.auth.status();
			this.setupRequired = status.setupRequired;
			this.methods = status.methods;
			if (!status.setupRequired) {
				try {
					this.me = await api.auth.me();
				} catch {
					this.me = null; // not signed in: the sign-in page
				}
			}
			this.ready = true;
		} catch (e) {
			this.error = errorMessage(e);
		}
	}

	async setup(d: { handle: string; email: string; name: string; password: string }) {
		this.me = await api.auth.setup(d);
		this.setupRequired = false;
	}

	async login(login: string, password: string) {
		this.me = await api.auth.login(login, password);
	}

	/** Sign in with a passkey: begin a ceremony, let the browser ask for a
	 *  passkey (in the login field's autofill when `conditional`), finish.
	 *  `onBegin` hears how long the ceremony lives, so a conditional request
	 *  can be re-armed when it lapses; `onChosen`, that the browser gave a
	 *  passkey and the engine is asked to finish with it. A cancel rejects
	 *  with the browser's error (core/webauthn: cancelled) and finishes
	 *  nothing. */
	async loginWithPasskey(
		opts: {
			conditional?: boolean;
			signal?: AbortSignal;
			onBegin?: (timeoutMs?: number) => void;
			onChosen?: () => void;
		} = {}
	) {
		const { ceremony, options } = await api.auth.passkeyChallenge();
		opts.onBegin?.(ceremonyTimeout(options));
		const credential = (await navigator.credentials.get({
			publicKey: requestOptions(options),
			...(opts.conditional ? { mediation: 'conditional' as CredentialMediationRequirement } : {}),
			...(opts.signal ? { signal: opts.signal } : {})
		})) as PublicKeyCredential | null;
		if (!credential) throw new DOMException('no passkey was chosen', 'NotAllowedError');
		opts.onChosen?.();
		this.me = await api.auth.passkeyLogin(ceremony, assertionJSON(credential));
	}

	async logout() {
		try {
			await api.auth.logout();
		} finally {
			this.me = null;
		}
	}

	/** The engine said 401: whatever we thought, we are signed out. */
	expire() {
		if (this.me) this.me = null;
	}

	/** After a profile edit. */
	async refresh() {
		this.me = await api.auth.me();
	}
}

export const session = new Session();
