package auth

// Passkeys: WebAuthn discoverable credentials a person registers on their
// account and signs in with, beside the password. A passkey is an
// auth_methods row of KindPasskey: Subject the base64url credential id,
// Secret the library's whole Credential as JSON (public key, flags, sign
// count, AAGUID), Config["label"] its display name.
//
// Both ceremonies are two steps: begin hands the browser options holding a
// fresh challenge, finish verifies what the authenticator signed over it.
// The challenge is held here, in memory, under an opaque ceremony id, for
// passkeyCeremonyTTL and one finish: the engine is one replica, and a
// restart costs a retry.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

const (
	// passkeyCeremonyTTL is how long a begun ceremony waits for its finish;
	// the browser is told the same timeout.
	passkeyCeremonyTTL = 2 * time.Minute
	// passkeyCeremonyMax caps the pending ceremonies: a login's begin is
	// public.
	passkeyCeremonyMax = 1000
	// passkeyLabelMax bounds a passkey's label (in runes).
	passkeyLabelMax = 64
)

var (
	// ErrPasskeysOff is a ceremony on an instance with no public URL a
	// browser can use as a relying party (503).
	ErrPasskeysOff = errors.New("passkeys are off: the instance has no public URL a browser accepts for them")
	// ErrCeremoniesFull refuses a ceremony while too many wait (503).
	ErrCeremoniesFull = errors.New("too many passkey ceremonies are waiting; try again in a few minutes")
)

type ceremonyPurpose int

const (
	ceremonyRegister ceremonyPurpose = iota + 1
	ceremonyLogin
)

// ceremony is one begun register or login, waiting for its finish.
type ceremony struct {
	purpose ceremonyPurpose
	userID  string // register only: whose passkey it adds
	session webauthn.SessionData
	expires time.Time
}

// passkeys is the relying party and its pending ceremonies, by the sha256
// of their ids.
type passkeys struct {
	wa         *webauthn.WebAuthn
	mu         sync.Mutex
	ceremonies map[string]ceremony
}

// EnablePasskeys turns passkey sign-in on, as the relying party publicURL
// names: its host is the RP ID, its scheme://host[:port] the one origin.
// A URL a browser refuses for WebAuthn — an IP address, or plain http on
// anything but localhost — is an error, and passkeys stay off.
func (s *Service) EnablePasskeys(publicURL, displayName string) error {
	u, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil {
		return fmt.Errorf("passkeys: public URL %q: %w", publicURL, err)
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case u.Scheme != "https" && u.Scheme != "http", host == "":
		return fmt.Errorf("passkeys: public URL %q is not an http(s) URL with a host", publicURL)
	case net.ParseIP(host) != nil:
		return fmt.Errorf("passkeys: public URL %q is an IP address, which browsers refuse as a relying party", publicURL)
	case u.Scheme == "http" && host != "localhost":
		return fmt.Errorf("passkeys: public URL %q is plain http, which browsers allow only on localhost", publicURL)
	}
	timeout := webauthn.TimeoutConfig{Enforce: true, Timeout: passkeyCeremonyTTL, TimeoutUVD: passkeyCeremonyTTL}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:                  host,
		RPDisplayName:         displayName,
		RPOrigins:             []string{u.Scheme + "://" + strings.ToLower(u.Host)},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
	})
	if err != nil {
		return fmt.Errorf("passkeys: %w", err)
	}
	s.passkeys = &passkeys{wa: wa, ceremonies: map[string]ceremony{}}
	return nil
}

func ceremonyKey(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

// begin keeps a ceremony and returns its id, sweeping the expired ones
// first; a full store is ErrCeremoniesFull.
func (s *Service) begin(c ceremony) (string, error) {
	id, err := randomSecret(32)
	if err != nil {
		return "", err
	}
	p := s.passkeys
	p.mu.Lock()
	defer p.mu.Unlock()
	now := s.now()
	for k, have := range p.ceremonies {
		if !now.Before(have.expires) {
			delete(p.ceremonies, k)
		}
	}
	if len(p.ceremonies) >= passkeyCeremonyMax {
		return "", ErrCeremoniesFull
	}
	c.expires = now.Add(passkeyCeremonyTTL)
	p.ceremonies[ceremonyKey(id)] = c
	return id, nil
}

// take removes a ceremony and returns it while it is live and of the
// purpose asked: a finish has one try, whatever its outcome.
func (s *Service) take(id string, purpose ceremonyPurpose) (ceremony, bool) {
	p := s.passkeys
	p.mu.Lock()
	defer p.mu.Unlock()
	k := ceremonyKey(id)
	c, ok := p.ceremonies[k]
	delete(p.ceremonies, k)
	return c, ok && c.purpose == purpose && s.now().Before(c.expires)
}

// passkeyUser is an account as the WebAuthn library sees it: the handle is
// the user's id.
type passkeyUser struct {
	u     User
	creds []webauthn.Credential
}

func (p passkeyUser) WebAuthnID() []byte   { return []byte(p.u.ID) }
func (p passkeyUser) WebAuthnName() string { return p.u.Handle }
func (p passkeyUser) WebAuthnDisplayName() string {
	if p.u.Name != "" {
		return p.u.Name
	}
	return p.u.Handle
}
func (p passkeyUser) WebAuthnCredentials() []webauthn.Credential { return p.creds }

func credentialSubject(id []byte) string { return base64.RawURLEncoding.EncodeToString(id) }

func passkeyLabel(label string) (string, error) {
	label = strings.TrimSpace(label)
	switch {
	case label == "":
		return "", invalidf("a passkey needs a label (e.g. phone, YubiKey)")
	case !utf8.ValidString(label) || strings.ContainsFunc(label, unicode.IsControl):
		return "", invalidf("the label holds characters it cannot")
	case utf8.RuneCountInString(label) > passkeyLabelMax:
		return "", invalidf("the label is longer than %d characters", passkeyLabelMax)
	}
	return label, nil
}

func passkeyOf(m Method) Passkey {
	label, _ := m.Config["label"].(string)
	return Passkey{ID: m.ID, Label: label, CreatedAt: m.CreatedAt, LastUsedAt: m.LastUsedAt}
}

// --- registering ----------------------------------------------------------------

// BeginPasskeyRegistration opens a ceremony adding a passkey to the user:
// its id, and the options (a CredentialCreation, JSON) for
// navigator.credentials.create. The user's passkeys are excluded, so an
// authenticator holding one says so rather than making a second.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, userID string) (string, json.RawMessage, error) {
	if s.passkeys == nil {
		return "", nil, ErrPasskeysOff
	}
	u, err := s.db.GetUser(ctx, userID)
	if err != nil {
		return "", nil, err
	}
	ms, err := s.db.ListMethods(ctx, userID)
	if err != nil {
		return "", nil, err
	}
	var exclude []protocol.CredentialDescriptor
	for _, m := range ms {
		if m.Kind != KindPasskey {
			continue
		}
		if id, err := base64.RawURLEncoding.DecodeString(m.Subject); err == nil {
			exclude = append(exclude, protocol.CredentialDescriptor{Type: protocol.PublicKeyCredentialType, CredentialID: id})
		}
	}
	creation, session, err := s.passkeys.wa.BeginRegistration(passkeyUser{u: u},
		webauthn.WithExclusions(exclude),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation))
	if err != nil {
		return "", nil, err
	}
	return s.beginWith(ceremony{purpose: ceremonyRegister, userID: userID, session: *session}, creation)
}

func (s *Service) beginWith(c ceremony, options any) (string, json.RawMessage, error) {
	opts, err := json.Marshal(options)
	if err != nil {
		return "", nil, err
	}
	id, err := s.begin(c)
	if err != nil {
		return "", nil, err
	}
	return id, opts, nil
}

// FinishPasskeyRegistration verifies the browser's new credential against
// the user's ceremony and keeps it under label. A ceremony that is
// unknown, spent, expired, another user's or a login's is ErrInvalid, as
// is a credential that does not verify; one already registered (here or
// on another account) is ErrConflict.
func (s *Service) FinishPasskeyRegistration(ctx context.Context, userID, ceremonyID, label string, credential json.RawMessage) (Passkey, error) {
	if s.passkeys == nil {
		return Passkey{}, ErrPasskeysOff
	}
	label, err := passkeyLabel(label)
	if err != nil {
		return Passkey{}, err
	}
	c, ok := s.take(ceremonyID, ceremonyRegister)
	if !ok || c.userID != userID {
		return Passkey{}, invalidf("this passkey registration expired or is unknown: start again")
	}
	u, err := s.db.GetUser(ctx, userID)
	if err != nil {
		return Passkey{}, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(credential)
	if err != nil {
		return Passkey{}, invalidf("the passkey's response is not one: %s", protocolDetail(err))
	}
	cred, err := s.passkeys.wa.CreateCredential(passkeyUser{u: u}, c.session, parsed)
	if err != nil {
		return Passkey{}, invalidf("the passkey did not verify: %s", protocolDetail(err))
	}
	secret, err := json.Marshal(cred)
	if err != nil {
		return Passkey{}, err
	}
	now := s.now().UTC()
	m := Method{
		ID: s.newID(), UserID: userID, Kind: KindPasskey, Subject: credentialSubject(cred.ID),
		Secret: secret, Config: map[string]any{"label": label}, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.db.PutMethod(ctx, m); err != nil {
		return Passkey{}, err
	}
	return passkeyOf(m), nil
}

// protocolDetail is what a protocol error says to a person: its details
// when it has them.
func protocolDetail(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) && pe.Details != "" {
		return pe.Details
	}
	return err.Error()
}

// --- signing in -------------------------------------------------------------------

// BeginPasskeyLogin opens a discoverable sign-in: the browser offers the
// person whichever of the instance's passkeys they hold, so no login is
// asked. Its options are a CredentialAssertion, JSON, for
// navigator.credentials.get.
func (s *Service) BeginPasskeyLogin(context.Context) (string, json.RawMessage, error) {
	if s.passkeys == nil {
		return "", nil, ErrPasskeysOff
	}
	assertion, session, err := s.passkeys.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return "", nil, err
	}
	return s.beginWith(ceremony{purpose: ceremonyLogin, session: *session}, assertion)
}

// FinishPasskeyLogin verifies a signed assertion against its ceremony and
// starts a session, returning the cookie value as SignIn does. Anything
// that does not check out — the ceremony unknown, spent or expired, the
// credential unknown or another user's, the signature, origin or RP ID
// wrong, a sign count that did not move on — is ErrUnauthorized; a
// disabled account is ErrDisabled, and only once the assertion verifies.
func (s *Service) FinishPasskeyLogin(ctx context.Context, ceremonyID string, credential json.RawMessage, userAgent string) (User, string, error) {
	if s.passkeys == nil {
		return User{}, "", ErrPasskeysOff
	}
	c, ok := s.take(ceremonyID, ceremonyLogin)
	if !ok {
		return User{}, "", ErrUnauthorized
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(credential)
	if err != nil {
		return User{}, "", ErrUnauthorized
	}
	var (
		m      Method
		u      User
		stored webauthn.Credential
		failed error // a store failure, not a refusal
	)
	lookup := func(rawID, userHandle []byte) (webauthn.User, error) {
		var err error
		if m, err = s.db.FindMethodBySubject(ctx, KindPasskey, credentialSubject(rawID)); err != nil {
			if !errors.Is(err, ErrNotFound) {
				failed = err
			}
			return nil, err
		}
		if string(userHandle) != m.UserID {
			return nil, errors.New("the user handle is not the credential's owner")
		}
		if u, err = s.db.GetUser(ctx, m.UserID); err != nil {
			failed = err
			return nil, err
		}
		if err := json.Unmarshal(m.Secret, &stored); err != nil {
			return nil, err
		}
		return passkeyUser{u: u, creds: []webauthn.Credential{stored}}, nil
	}
	_, cred, err := s.passkeys.wa.ValidatePasskeyLogin(lookup, c.session, parsed)
	if failed != nil {
		return User{}, "", failed
	}
	if err != nil {
		return User{}, "", ErrUnauthorized
	}
	// WebAuthn's rule: the count moves on, unless the authenticator keeps
	// none (0 then, every time). The library only flags it.
	if count := parsed.Response.AuthenticatorData.Counter; count <= stored.Authenticator.SignCount && (count != 0 || stored.Authenticator.SignCount != 0) {
		return User{}, "", ErrUnauthorized
	}
	if u.Disabled() {
		return User{}, "", ErrDisabled
	}
	next, err := json.Marshal(cred)
	if err != nil {
		return User{}, "", err
	}
	// Another use of the same passkey that landed first moved the count:
	// this one is stale.
	if err := s.db.UseMethod(ctx, m.ID, m.Secret, next, s.now().UTC()); err != nil {
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
			return User{}, "", ErrUnauthorized
		}
		return User{}, "", err
	}
	raw, _, err := s.NewSession(ctx, u.ID, userAgent)
	if err != nil {
		return User{}, "", err
	}
	return u, raw, nil
}

// --- managing -------------------------------------------------------------------------

// ListPasskeys is a user's passkeys, oldest first. It works while passkeys
// are off, so a person can still clear out the ones they hold.
func (s *Service) ListPasskeys(ctx context.Context, userID string) ([]Passkey, error) {
	ms, err := s.db.ListMethods(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := []Passkey{}
	for _, m := range ms {
		if m.Kind == KindPasskey {
			out = append(out, passkeyOf(m))
		}
	}
	return out, nil
}

// myPasskey is the user's passkey of that id; anything else (another
// user's, or their password) is ErrNotFound.
func (s *Service) myPasskey(ctx context.Context, userID, id string) (Method, error) {
	ms, err := s.db.ListMethods(ctx, userID)
	if err != nil {
		return Method{}, err
	}
	for _, m := range ms {
		if m.ID == id && m.Kind == KindPasskey {
			return m, nil
		}
	}
	return Method{}, fmt.Errorf("passkey %s: %w", id, ErrNotFound)
}

// RenamePasskey changes a passkey's label, and nothing else of it.
func (s *Service) RenamePasskey(ctx context.Context, userID, id, label string) (Passkey, error) {
	label, err := passkeyLabel(label)
	if err != nil {
		return Passkey{}, err
	}
	m, err := s.myPasskey(ctx, userID, id)
	if err != nil {
		return Passkey{}, err
	}
	cfg := map[string]any{}
	maps.Copy(cfg, m.Config)
	cfg["label"] = label
	if err := s.db.SetMethodConfig(ctx, userID, id, cfg, s.now().UTC()); err != nil {
		return Passkey{}, err
	}
	m.Config = cfg
	return passkeyOf(m), nil
}

// DeletePasskey removes one of the user's passkeys; their last way to sign
// in is ErrLastMethod.
func (s *Service) DeletePasskey(ctx context.Context, userID, id string) error {
	if _, err := s.myPasskey(ctx, userID, id); err != nil {
		return err
	}
	return s.db.DeleteMethod(ctx, userID, id)
}
