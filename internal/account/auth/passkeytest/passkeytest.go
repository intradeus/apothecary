// Package passkeytest is a virtual WebAuthn authenticator for tests: it
// answers the options a relying party hands the browser with the responses
// a browser would send back, an ECDSA P-256 passkey and "none" attestation.
// Its knobs make the responses wrong the ways the tests need: another
// origin or RP ID, a sign count, flags, a user handle, a bad signature.
package passkeytest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
)

// Authenticator holds one passkey.
type Authenticator struct {
	// Origin is what the client data says the ceremony ran at.
	Origin string
	// RPID, when set, is hashed into the authenticator data in place of
	// the options' RP ID.
	RPID string
	// SignCount is the counter the next response carries; Get moves it on
	// by one first, unless KeepCount (an authenticator that counts
	// nothing, as a synced passkey does).
	SignCount uint32
	KeepCount bool
	// Flags are set beside user present and verified (backup flags).
	Flags protocol.AuthenticatorFlags
	// UserHandle is what Get returns as the user handle: Create sets it
	// from the options' user.
	UserHandle []byte
	// CorruptSignature breaks the next assertions' signatures.
	CorruptSignature bool

	ID  []byte
	key *ecdsa.PrivateKey
}

// New is an authenticator for a relying party at origin, with a fresh key
// and credential id.
func New(t testing.TB, origin string) *Authenticator {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		t.Fatal(err)
	}
	return &Authenticator{Origin: origin, ID: id, key: key}
}

// options is what of a CredentialCreation or CredentialAssertion the
// authenticator reads.
type options struct {
	PublicKey struct {
		Challenge string `json:"challenge"`
		RP        struct {
			ID string `json:"id"`
		} `json:"rp"`
		RPID string `json:"rpId"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	} `json:"publicKey"`
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (a *Authenticator) read(t testing.TB, raw []byte) options {
	t.Helper()
	var o options
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatalf("passkeytest: options: %v", err)
	}
	return o
}

func (a *Authenticator) authData(rpID string, flags protocol.AuthenticatorFlags, attested []byte) []byte {
	if a.RPID != "" {
		rpID = a.RPID
	}
	hash := sha256.Sum256([]byte(rpID))
	data := append([]byte{}, hash[:]...)
	data = append(data, byte(flags|a.Flags|protocol.FlagUserPresent|protocol.FlagUserVerified))
	data = binary.BigEndian.AppendUint32(data, a.SignCount)
	return append(data, attested...)
}

func (a *Authenticator) clientData(t testing.TB, typ, challenge string) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": a.Origin, "crossOrigin": false})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func marshal(t testing.TB, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Create answers registration options (a CredentialCreation, JSON) with
// the PublicKeyCredential JSON a browser posts back.
func (a *Authenticator) Create(t testing.TB, raw []byte) json.RawMessage {
	t.Helper()
	o := a.read(t, raw)
	handle, err := base64.RawURLEncoding.DecodeString(o.PublicKey.User.ID)
	if err != nil {
		t.Fatalf("passkeytest: user id: %v", err)
	}
	a.UserHandle = handle
	pub, err := webauthncbor.Marshal(map[int64]any{
		1:  int64(webauthncose.EllipticKey),
		3:  int64(webauthncose.AlgES256),
		-1: int64(webauthncose.P256),
		-2: a.key.X.FillBytes(make([]byte, 32)),
		-3: a.key.Y.FillBytes(make([]byte, 32)),
	})
	if err != nil {
		t.Fatal(err)
	}
	attested := make([]byte, 16) // a zero AAGUID
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(a.ID)))
	attested = append(attested, a.ID...)
	attested = append(attested, pub...)
	object, err := webauthncbor.Marshal(map[string]any{
		"fmt":      "none",
		"attStmt":  map[string]any{},
		"authData": a.authData(o.PublicKey.RP.ID, protocol.FlagAttestedCredentialData, attested),
	})
	if err != nil {
		t.Fatal(err)
	}
	return marshal(t, map[string]any{
		"id": b64(a.ID), "rawId": b64(a.ID), "type": "public-key",
		"authenticatorAttachment": "platform",
		"clientExtensionResults":  map[string]any{},
		"response": map[string]any{
			"attestationObject": b64(object),
			"clientDataJSON":    b64(a.clientData(t, "webauthn.create", o.PublicKey.Challenge)),
			"transports":        []string{"internal"},
		},
	})
}

// Get answers sign-in options (a CredentialAssertion, JSON) with a signed
// assertion's PublicKeyCredential JSON.
func (a *Authenticator) Get(t testing.TB, raw []byte) json.RawMessage {
	t.Helper()
	o := a.read(t, raw)
	if !a.KeepCount {
		a.SignCount++
	}
	authData := a.authData(o.PublicKey.RPID, 0, nil)
	clientData := a.clientData(t, "webauthn.get", o.PublicKey.Challenge)
	clientHash := sha256.Sum256(clientData)
	digest := sha256.Sum256(append(append([]byte{}, authData...), clientHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	if a.CorruptSignature {
		sig[len(sig)-1] ^= 0xff
	}
	return marshal(t, map[string]any{
		"id": b64(a.ID), "rawId": b64(a.ID), "type": "public-key",
		"authenticatorAttachment": "platform",
		"clientExtensionResults":  map[string]any{},
		"response": map[string]any{
			"authenticatorData": b64(authData),
			"clientDataJSON":    b64(clientData),
			"signature":         b64(sig),
			"userHandle":        b64(a.UserHandle),
		},
	})
}
