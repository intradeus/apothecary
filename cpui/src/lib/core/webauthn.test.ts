import { afterEach, describe, expect, it, vi } from 'vitest';
import {
	assertionJSON,
	attestationJSON,
	autofillAvailable,
	cancelled,
	ceremonyTimeout,
	creationOptions,
	fromBase64url,
	passkeysSupported,
	requestOptions,
	toBase64url
} from './webauthn';

const bytes = (...b: number[]) => new Uint8Array(b).buffer;
const arr = (b: ArrayBuffer | BufferSource) => Array.from(new Uint8Array(b as ArrayBuffer));

afterEach(() => vi.unstubAllGlobals());

describe('base64url', () => {
	it.each([
		[[], ''],
		[[0xfb], '-w'],
		[[0xfb, 0xff], '-_8'],
		[[0xfb, 0xff, 0xbf], '-_-_'],
		[[1, 2, 3, 4], 'AQIDBA']
	])('round-trips %j as %s, without padding', (b, s) => {
		expect(toBase64url(bytes(...b))).toBe(s);
		expect(arr(fromBase64url(s))).toEqual(b);
	});

	it('encodes a view over part of a buffer', () => {
		expect(toBase64url(new Uint8Array([9, 1, 2, 9]).subarray(1, 3))).toBe('AQI');
	});
});

describe('options', () => {
	it('decodes the registration challenge, user id and excluded ids, passing the rest', () => {
		const o = creationOptions({
			publicKey: {
				rp: { name: 'Apothecary', id: 'apo.example' },
				user: { name: 'lu', displayName: 'lu', id: 'AQI' },
				challenge: 'AQIDBA',
				pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
				timeout: 120000,
				excludeCredentials: [{ type: 'public-key', id: '-w' }],
				attestation: 'none'
			}
		});
		expect(arr(o.challenge)).toEqual([1, 2, 3, 4]);
		expect(arr(o.user.id)).toEqual([1, 2]);
		expect(o.user.name).toBe('lu');
		expect(arr(o.excludeCredentials![0].id)).toEqual([0xfb]);
		expect(o.excludeCredentials![0].type).toBe('public-key');
		expect(o.rp).toEqual({ name: 'Apothecary', id: 'apo.example' });
		expect(o.attestation).toBe('none');
		expect(o.timeout).toBe(120000);
	});

	it('leaves an absent exclude list absent', () => {
		const o = creationOptions({ publicKey: { user: { id: 'AQ' }, challenge: 'AQ' } });
		expect(o.excludeCredentials).toBeUndefined();
	});

	it('decodes the login challenge and allowed ids, passing the rest', () => {
		const o = requestOptions({
			publicKey: {
				challenge: 'AQID',
				timeout: 120000,
				rpId: 'apo.example',
				userVerification: 'required',
				allowCredentials: [{ type: 'public-key', id: 'AQ' }]
			},
			mediation: 'conditional'
		});
		expect(arr(o.challenge)).toEqual([1, 2, 3]);
		expect(arr(o.allowCredentials![0].id)).toEqual([1]);
		expect(o.rpId).toBe('apo.example');
		expect(o.userVerification).toBe('required');
	});

	it('takes bare options, without the publicKey wrapper, and no allow list', () => {
		const o = requestOptions({ challenge: 'AQ' });
		expect(arr(o.challenge)).toEqual([1]);
		expect(o.allowCredentials).toBeUndefined();
		expect(() => requestOptions(null)).toThrow();
	});

	it('reads the ceremony timeout', () => {
		expect(ceremonyTimeout({ publicKey: { timeout: 120000 } })).toBe(120000);
		expect(ceremonyTimeout({ publicKey: { timeout: 0 } })).toBeUndefined();
		expect(ceremonyTimeout({ publicKey: {} })).toBeUndefined();
	});
});

const credential = (response: object, extra: object = {}) =>
	({
		id: 'cred',
		rawId: bytes(1, 2),
		type: 'public-key',
		response,
		...extra
	}) as unknown as PublicKeyCredential;

describe('credentials', () => {
	it('encodes an attestation with its transports and extension results', () => {
		const c = credential(
			{
				clientDataJSON: bytes(1),
				attestationObject: bytes(2),
				getTransports: () => ['internal', 'hybrid']
			},
			{ authenticatorAttachment: 'platform', getClientExtensionResults: () => ({ credProps: {} }) }
		);
		expect(attestationJSON(c)).toEqual({
			id: 'cred',
			rawId: 'AQI',
			type: 'public-key',
			authenticatorAttachment: 'platform',
			clientExtensionResults: { credProps: {} },
			response: {
				clientDataJSON: 'AQ',
				attestationObject: 'Ag',
				transports: ['internal', 'hybrid']
			}
		});
	});

	it('encodes an attestation without getTransports or extension results', () => {
		const c = credential({ clientDataJSON: bytes(1), attestationObject: bytes(2) });
		expect(attestationJSON(c)).toEqual({
			id: 'cred',
			rawId: 'AQI',
			type: 'public-key',
			clientExtensionResults: {},
			response: { clientDataJSON: 'AQ', attestationObject: 'Ag' }
		});
	});

	it('encodes an assertion, with and without a user handle', () => {
		const r = { clientDataJSON: bytes(1), authenticatorData: bytes(2), signature: bytes(3) };
		expect(assertionJSON(credential({ ...r, userHandle: bytes(4) }))).toEqual({
			id: 'cred',
			rawId: 'AQI',
			type: 'public-key',
			clientExtensionResults: {},
			response: { clientDataJSON: 'AQ', authenticatorData: 'Ag', signature: 'Aw', userHandle: 'BA' }
		});
		expect(assertionJSON(credential({ ...r, userHandle: null }))).toMatchObject({
			response: { userHandle: null }
		});
	});
});

describe('support', () => {
	it('has no passkeys without PublicKeyCredential', async () => {
		vi.stubGlobal('PublicKeyCredential', undefined);
		expect(passkeysSupported()).toBe(false);
		await expect(autofillAvailable()).resolves.toBe(false);
	});

	it('has passkeys but no autofill without isConditionalMediationAvailable', async () => {
		vi.stubGlobal('PublicKeyCredential', function () {});
		expect(passkeysSupported()).toBe(true);
		await expect(autofillAvailable()).resolves.toBe(false);
	});

	it('asks the browser about autofill', async () => {
		const pkc = Object.assign(function () {}, {
			isConditionalMediationAvailable: vi.fn().mockResolvedValue(true)
		});
		vi.stubGlobal('PublicKeyCredential', pkc);
		await expect(autofillAvailable()).resolves.toBe(true);
		pkc.isConditionalMediationAvailable.mockRejectedValue(new Error('no'));
		await expect(autofillAvailable()).resolves.toBe(false);
	});
});

describe('cancelled', () => {
	it.each([
		[new DOMException('x', 'NotAllowedError'), true],
		[new DOMException('x', 'AbortError'), true],
		[new DOMException('x', 'InvalidStateError'), false],
		[new Error('x'), false],
		[null, false]
	])('classifies %s', (err, want) => {
		expect(cancelled(err)).toBe(want);
	});
});
