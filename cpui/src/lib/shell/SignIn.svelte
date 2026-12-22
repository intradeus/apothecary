<script lang="ts">
	// The sign-in page: the one thing a browser without a session sees. A
	// handle or an email, and a password; or a passkey, when the instance
	// has them on and the browser can use one: from the login field's
	// autofill (a conditional request, armed while the page is open) or from
	// its own button. The engine throttles guessing; the page only relays
	// what it says.
	import { onMount } from 'svelte';
	import { errorMessage } from '$lib/core/errors';
	import { autofillAvailable, cancelled } from '$lib/core/webauthn';
	import { session } from '$lib/app/session.svelte';
	import { t } from '$lib/i18n/index.svelte';
	import AuthGate from './AuthGate.svelte';

	let login = $state('');
	let password = $state('');
	let busy = $state(false);
	let error = $state('');

	let pkBusy = $state(false);
	let pkError = $state('');

	// The autofill's conditional request. One at a time: it is aborted when
	// its ceremony lapses (and armed again), before the button's own request,
	// and when the page goes; and none is armed while the button's request
	// owns the browser (a second one is refused as already pending).
	let autofill = false;
	let gone = false;
	let pending: AbortController | null = null;
	let lapse: ReturnType<typeof setTimeout> | undefined;

	function disarm() {
		clearTimeout(lapse);
		pending?.abort();
		pending = null;
	}

	function arm() {
		disarm();
		if (gone || !autofill || pkBusy) return;
		const ctl = new AbortController();
		pending = ctl;
		let chosen = false;
		session
			.loginWithPasskey({
				conditional: true,
				signal: ctl.signal,
				onBegin: (ms) => {
					if (ms && !ctl.signal.aborted) lapse = setTimeout(arm, ms);
				},
				onChosen: () => (chosen = true)
			})
			.catch((err) => {
				if (ctl.signal.aborted) return; // ours: whoever aborted it goes on
				if (!cancelled(err)) pkError = errorMessage(err);
				// Offer the autofill again after an attempt that failed: the
				// engine refused the passkey (its throttle bounds those), or the
				// person dismissed the prompt. Anything else would fail the same
				// way at once, and ask the engine for ceremonies forever: no
				// ceremony at all (passkeys off, throttled), or the browser
				// refusing the request itself (SecurityError, OperationError…).
				if (chosen || (err as { name?: unknown } | null)?.name === 'NotAllowedError') arm();
			});
	}

	onMount(() => {
		if (session.passkeyOffered) {
			void autofillAvailable().then((ok) => {
				autofill = ok;
				arm();
			});
		}
		return () => {
			gone = true;
			disarm();
		};
	});

	async function withPasskey() {
		pkBusy = true;
		disarm();
		pkError = '';
		try {
			await session.loginWithPasskey();
			return;
		} catch (err) {
			pkError = cancelled(err) ? t('auth.signIn.passkeyCancelled') : errorMessage(err);
		} finally {
			pkBusy = false;
		}
		arm(); // a failed attempt: the autofill may ask again
	}

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			await session.login(login.trim(), password);
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<svelte:head><title>{t('auth.signIn.docTitle')}</title></svelte:head>

<AuthGate
	title={t('auth.signIn.title')}
	lede={t('auth.signIn.lede')}
	action={t('auth.signIn.action')}
	{busy}
	{error}
	onsubmit={submit}
>
	<div class="field">
		<label for="si-login">{t('auth.signIn.login')}</label>
		<!-- A handle or an email: the email keyboard has both, and no capitals. -->
		<input
			id="si-login"
			bind:value={login}
			required
			autocomplete="username webauthn"
			inputmode="email"
			autocapitalize="none"
			spellcheck="false"
			enterkeyhint="next"
		/>
	</div>
	<div class="field">
		<label for="si-pw">{t('auth.password')}</label>
		<input
			id="si-pw"
			type="password"
			bind:value={password}
			required
			autocomplete="current-password"
			enterkeyhint="go"
		/>
	</div>

	{#snippet foot()}
		{#if session.passkeyOffered}
			<button
				type="button"
				class="passkey"
				disabled={pkBusy}
				aria-busy={pkBusy}
				onclick={withPasskey}>{t('auth.signIn.passkey')}</button
			>
		{/if}
		{#if pkError}<div class="error">{pkError}</div>{/if}
		<p class="help">{t('auth.signIn.lockedOut')}</p>
	{/snippet}
</AuthGate>

<style>
	.passkey {
		min-height: var(--hit);
	}
	.help {
		margin: 0;
		font-size: var(--fs-meta);
		color: var(--text-faint);
	}
</style>
