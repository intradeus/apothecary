// Passkeys (WebAuthn) without a library. The engine speaks the JSON form of
// the browser's options and credentials: every binary field is base64url
// without padding. These helpers turn its options into what
// `navigator.credentials` takes, and the browser's answer back into JSON.

type Json = Record<string, unknown>;

/** The browser can create and use passkeys at all. */
export function passkeysSupported(): boolean {
	return typeof window !== 'undefined' && typeof window.PublicKeyCredential === 'function';
}

/** The browser can offer passkeys in the login field's autofill (a
 *  conditional request). */
export async function autofillAvailable(): Promise<boolean> {
	if (!passkeysSupported()) return false;
	const check = window.PublicKeyCredential.isConditionalMediationAvailable;
	if (typeof check !== 'function') return false;
	try {
		return await check.call(window.PublicKeyCredential);
	} catch {
		return false;
	}
}

export function fromBase64url(s: string): ArrayBuffer {
	const b64 = s.replace(/-/g, '+').replace(/_/g, '/');
	const bin = atob(b64 + '='.repeat((4 - (b64.length % 4)) % 4));
	const out = new Uint8Array(bin.length);
	for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
	return out.buffer;
}

export function toBase64url(buf: ArrayBuffer | ArrayBufferView): string {
	const bytes =
		buf instanceof ArrayBuffer
			? new Uint8Array(buf)
			: new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength);
	let bin = '';
	for (const b of bytes) bin += String.fromCharCode(b);
	return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

const publicKeyOf = (options: unknown): Json =>
	((options as Json | null)?.publicKey as Json | undefined) ?? ((options as Json | null) || {});

const decodeIds = (list: unknown) =>
	Array.isArray(list)
		? list.map((d: Json) => ({ ...d, id: fromBase64url(d.id as string) }))
		: undefined;

/** The engine's registration options → what `credentials.create` takes. */
export function creationOptions(options: unknown): PublicKeyCredentialCreationOptions {
	const pk = publicKeyOf(options);
	const user = pk.user as Json;
	const exclude = decodeIds(pk.excludeCredentials);
	return {
		...pk,
		challenge: fromBase64url(pk.challenge as string),
		user: { ...user, id: fromBase64url(user.id as string) },
		...(exclude ? { excludeCredentials: exclude } : {})
	} as unknown as PublicKeyCredentialCreationOptions;
}

/** The engine's login options → what `credentials.get` takes. */
export function requestOptions(options: unknown): PublicKeyCredentialRequestOptions {
	const pk = publicKeyOf(options);
	const allow = decodeIds(pk.allowCredentials);
	return {
		...pk,
		challenge: fromBase64url(pk.challenge as string),
		...(allow ? { allowCredentials: allow } : {})
	} as unknown as PublicKeyCredentialRequestOptions;
}

/** How long the engine holds the ceremony, in milliseconds. */
export function ceremonyTimeout(options: unknown): number | undefined {
	const t = publicKeyOf(options).timeout;
	return typeof t === 'number' && t > 0 ? t : undefined;
}

function common(c: PublicKeyCredential): Json {
	return {
		id: c.id,
		rawId: toBase64url(c.rawId),
		type: c.type,
		...(c.authenticatorAttachment ? { authenticatorAttachment: c.authenticatorAttachment } : {}),
		clientExtensionResults:
			typeof c.getClientExtensionResults === 'function' ? c.getClientExtensionResults() : {}
	};
}

/** A new passkey (`credentials.create`'s answer) → the engine's JSON. */
export function attestationJSON(c: PublicKeyCredential): Json {
	const r = c.response as AuthenticatorAttestationResponse;
	const transports = typeof r.getTransports === 'function' ? r.getTransports() : undefined;
	return {
		...common(c),
		response: {
			clientDataJSON: toBase64url(r.clientDataJSON),
			attestationObject: toBase64url(r.attestationObject),
			...(transports ? { transports } : {})
		}
	};
}

/** A sign-in (`credentials.get`'s answer) → the engine's JSON. */
export function assertionJSON(c: PublicKeyCredential): Json {
	const r = c.response as AuthenticatorAssertionResponse;
	return {
		...common(c),
		response: {
			clientDataJSON: toBase64url(r.clientDataJSON),
			authenticatorData: toBase64url(r.authenticatorData),
			signature: toBase64url(r.signature),
			userHandle: r.userHandle ? toBase64url(r.userHandle) : null
		}
	};
}

/** The person dismissed the prompt, or it was aborted: not an error to show. */
export function cancelled(err: unknown): boolean {
	const name = (err as { name?: unknown } | null)?.name;
	return name === 'NotAllowedError' || name === 'AbortError';
}
