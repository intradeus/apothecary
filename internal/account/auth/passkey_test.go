package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"apothecary/internal/account/auth/passkeytest"
)

const rpOrigin = "https://apo.example"

func newPasskeyService(t *testing.T) (*Service, *Mem, *time.Time) {
	t.Helper()
	s, mem, now := newService(t)
	if err := s.EnablePasskeys(rpOrigin, "Apothecary"); err != nil {
		t.Fatal(err)
	}
	return s, mem, now
}

// addPasskey runs a registration through a fresh authenticator.
func addPasskey(t *testing.T, s *Service, userID, label string) (*passkeytest.Authenticator, Passkey) {
	t.Helper()
	ctx := context.Background()
	a := passkeytest.New(t, rpOrigin)
	id, opts, err := s.BeginPasskeyRegistration(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := s.FinishPasskeyRegistration(ctx, userID, id, label, a.Create(t, opts))
	if err != nil {
		t.Fatal(err)
	}
	return a, pk
}

// passkeyLogin is one sign-in ceremony with a.
func passkeyLogin(t *testing.T, s *Service, a *passkeytest.Authenticator) (User, string, error) {
	t.Helper()
	id, opts, err := s.BeginPasskeyLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s.FinishPasskeyLogin(context.Background(), id, a.Get(t, opts), "tests")
}

func storedCredential(t *testing.T, mem *Mem, id string) (Method, webauthn.Credential) {
	t.Helper()
	m := mem.methods[id]
	var c webauthn.Credential
	if err := json.Unmarshal(m.Secret, &c); err != nil {
		t.Fatal(err)
	}
	return m, c
}

func TestPasskeyRegisterThenSignIn(t *testing.T) {
	s, mem, now := newPasskeyService(t)
	ctx := context.Background()
	u := user(t, s, "lu", false)
	if got := s.Methods(); !slices.Equal(got, []string{KindPasskey, KindPassword}) {
		t.Errorf("methods = %v", got)
	}

	a, pk := addPasskey(t, s, u.ID, "  phone  ")
	if pk.Label != "phone" || !pk.CreatedAt.Equal(*now) || pk.LastUsedAt != nil {
		t.Errorf("registered = %+v", pk)
	}
	list, err := s.ListPasskeys(ctx, u.ID)
	if err != nil || len(list) != 1 || list[0].ID != pk.ID || list[0].Label != "phone" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	m, cred := storedCredential(t, mem, pk.ID)
	if m.Kind != KindPasskey || m.Subject != base64.RawURLEncoding.EncodeToString(a.ID) || m.Config["label"] != "phone" {
		t.Errorf("stored = %+v", m)
	}
	if len(cred.PublicKey) == 0 || cred.Authenticator.SignCount != 0 || !slices.Contains(cred.Transport, protocol.Internal) {
		t.Errorf("stored credential = %+v", cred)
	}
	if out, _ := json.Marshal(list); strings.Contains(string(out), "publicKey") || strings.Contains(string(out), m.Subject) {
		t.Errorf("the list carries the credential: %s", out)
	}

	*now = now.Add(time.Minute)
	got, raw, err := passkeyLogin(t, s, a)
	if err != nil || got.ID != u.ID {
		t.Fatalf("sign in = %+v, %v", got, err)
	}
	if p, err := s.AuthenticateSession(ctx, raw); err != nil || p.User.ID != u.ID {
		t.Errorf("session = %+v, %v", p, err)
	}
	m, cred = storedCredential(t, mem, pk.ID)
	if m.LastUsedAt == nil || !m.LastUsedAt.Equal(*now) || cred.Authenticator.SignCount != 1 || m.Config["label"] != "phone" {
		t.Errorf("after sign in = %+v, count %d", m, cred.Authenticator.SignCount)
	}
	if list, _ := s.ListPasskeys(ctx, u.ID); list[0].LastUsedAt == nil {
		t.Errorf("last used not listed: %+v", list)
	}

	// A second registration excludes the passkey the user holds; the same
	// credential registered again is a conflict.
	id, opts, err := s.BeginPasskeyRegistration(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	var creation protocol.CredentialCreation
	if err := json.Unmarshal(opts, &creation); err != nil {
		t.Fatal(err)
	}
	ex := creation.Response.CredentialExcludeList
	if len(ex) != 1 || string(ex[0].CredentialID) != string(a.ID) {
		t.Errorf("exclude = %+v", ex)
	}
	if sel := creation.Response.AuthenticatorSelection; sel.ResidentKey != protocol.ResidentKeyRequirementRequired || sel.UserVerification != protocol.VerificationRequired {
		t.Errorf("selection = %+v", sel)
	}
	if creation.Response.Attestation != protocol.PreferNoAttestation || creation.Response.Timeout != int(passkeyCeremonyTTL/time.Millisecond) {
		t.Errorf("options = %+v", creation.Response)
	}
	if _, err := s.FinishPasskeyRegistration(ctx, u.ID, id, "again", a.Create(t, opts)); !errors.Is(err, ErrConflict) {
		t.Errorf("same credential twice = %v", err)
	}
	// Several passkeys per account.
	addPasskey(t, s, u.ID, "YubiKey")
	if list, _ := s.ListPasskeys(ctx, u.ID); len(list) != 2 || list[1].Label != "YubiKey" {
		t.Errorf("two passkeys = %+v", list)
	}
}

func TestPasskeyRegistrationRefusals(t *testing.T) {
	s, _, now := newPasskeyService(t)
	ctx := context.Background()
	u := user(t, s, "lu", false)
	other := user(t, s, "bo", false)
	a := passkeytest.New(t, rpOrigin)

	id, opts, err := s.BeginPasskeyRegistration(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	cred := a.Create(t, opts)
	// A bad label is refused before the ceremony is spent.
	for _, label := range []string{"", "   ", strings.Repeat("é", passkeyLabelMax+1), "a\x00b", "a\nb", "\xff"} {
		if _, err := s.FinishPasskeyRegistration(ctx, u.ID, id, label, cred); !errors.Is(err, ErrInvalid) {
			t.Errorf("label %q = %v", label, err)
		}
	}
	// Another user cannot finish it, and the try spends it.
	if _, err := s.FinishPasskeyRegistration(ctx, other.ID, id, "phone", cred); !errors.Is(err, ErrInvalid) {
		t.Errorf("another user's ceremony = %v", err)
	}
	if _, err := s.FinishPasskeyRegistration(ctx, u.ID, id, "phone", cred); !errors.Is(err, ErrInvalid) {
		t.Errorf("spent ceremony = %v", err)
	}

	for name, c := range map[string]struct {
		mutate func(*passkeytest.Authenticator)
		body   func([]byte) json.RawMessage
	}{
		"wrong origin":   {mutate: func(a *passkeytest.Authenticator) { a.Origin = "https://evil.example" }},
		"wrong RP ID":    {mutate: func(a *passkeytest.Authenticator) { a.RPID = "evil.example" }},
		"not a response": {body: func([]byte) json.RawMessage { return json.RawMessage(`{"id":"x"}`) }},
	} {
		a := passkeytest.New(t, rpOrigin)
		id, opts, err := s.BeginPasskeyRegistration(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c.mutate != nil {
			c.mutate(a)
		}
		body := a.Create(t, opts)
		if c.body != nil {
			body = c.body(opts)
		}
		if _, err := s.FinishPasskeyRegistration(ctx, u.ID, id, "phone", body); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s = %v", name, err)
		}
	}

	// Expired: the clock moved past the ceremony's life.
	id, opts, _ = s.BeginPasskeyRegistration(ctx, u.ID)
	*now = now.Add(passkeyCeremonyTTL)
	if _, err := s.FinishPasskeyRegistration(ctx, u.ID, id, "phone", passkeytest.New(t, rpOrigin).Create(t, opts)); !errors.Is(err, ErrInvalid) {
		t.Errorf("expired = %v", err)
	}
	// A sign-in ceremony registers nothing.
	id, opts, _ = s.BeginPasskeyLogin(ctx)
	if _, err := s.FinishPasskeyRegistration(ctx, u.ID, id, "phone", passkeytest.New(t, rpOrigin).Create(t, opts)); !errors.Is(err, ErrInvalid) {
		t.Errorf("a login ceremony at registration = %v", err)
	}
	if _, _, err := s.BeginPasskeyRegistration(ctx, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Errorf("registration for nobody = %v", err)
	}
	if list, _ := s.ListPasskeys(ctx, u.ID); len(list) != 0 {
		t.Errorf("a refused registration stored: %+v", list)
	}
}

func TestPasskeySignInRefusals(t *testing.T) {
	s, mem, now := newPasskeyService(t)
	ctx := context.Background()
	u := user(t, s, "lu", false)
	other := user(t, s, "bo", false)
	a, pk := addPasskey(t, s, u.ID, "phone")

	stranger := passkeytest.New(t, rpOrigin)
	stranger.UserHandle = []byte(u.ID)
	for name, c := range map[string]struct {
		a      *passkeytest.Authenticator
		mutate func(*passkeytest.Authenticator)
	}{
		"wrong origin":       {a, func(a *passkeytest.Authenticator) { a.Origin = "https://evil.example" }},
		"wrong RP ID":        {a, func(a *passkeytest.Authenticator) { a.RPID = "evil.example" }},
		"bad signature":      {a, func(a *passkeytest.Authenticator) { a.CorruptSignature = true }},
		"another user's":     {a, func(a *passkeytest.Authenticator) { a.UserHandle = []byte(other.ID) }},
		"no user handle":     {a, func(a *passkeytest.Authenticator) { a.UserHandle = nil }},
		"unknown credential": {stranger, func(*passkeytest.Authenticator) {}},
	} {
		saved := *c.a
		c.mutate(c.a)
		if _, _, err := passkeyLogin(t, s, c.a); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("%s = %v", name, err)
		}
		*c.a = saved
	}

	// A ceremony has one finish, a short life, and one purpose.
	id, opts, _ := s.BeginPasskeyLogin(ctx)
	body := a.Get(t, opts)
	if _, _, err := s.FinishPasskeyLogin(ctx, id, body, "tests"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.FinishPasskeyLogin(ctx, id, body, "tests"); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("replayed = %v", err)
	}
	id, opts, _ = s.BeginPasskeyLogin(ctx)
	*now = now.Add(passkeyCeremonyTTL)
	if _, _, err := s.FinishPasskeyLogin(ctx, id, a.Get(t, opts), "tests"); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("expired = %v", err)
	}
	if _, _, err := s.FinishPasskeyLogin(ctx, "nope", body, "tests"); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("unknown ceremony = %v", err)
	}
	id, opts, _ = s.BeginPasskeyRegistration(ctx, u.ID)
	if _, _, err := s.FinishPasskeyLogin(ctx, id, a.Get(t, opts), "tests"); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("a registration ceremony at login = %v", err)
	}
	id, _, _ = s.BeginPasskeyLogin(ctx)
	if _, _, err := s.FinishPasskeyLogin(ctx, id, json.RawMessage(`{}`), "tests"); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("not a response = %v", err)
	}
	// A credential row that no longer parses signs nobody in.
	m := mem.methods[pk.ID]
	saved := m.Secret
	m.Secret = []byte("not json")
	mem.methods[pk.ID] = m
	if _, _, err := passkeyLogin(t, s, a); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("unreadable credential = %v", err)
	}
	m.Secret = saved
	mem.methods[pk.ID] = m
	if _, _, err := passkeyLogin(t, s, a); err != nil {
		t.Errorf("after the refusals = %v", err)
	}
}

// The sign count moves on, or the authenticator counts nothing at all.
func TestPasskeySignCount(t *testing.T) {
	s, mem, _ := newPasskeyService(t)
	u := user(t, s, "lu", false)
	a, pk := addPasskey(t, s, u.ID, "key")
	a.SignCount = 4
	if _, _, err := passkeyLogin(t, s, a); err != nil { // 5
		t.Fatal(err)
	}
	for name, count := range map[string]uint32{"lower": 2, "equal": 4} {
		a.SignCount = count // Get moves it on by one
		if _, _, err := passkeyLogin(t, s, a); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("%s count = %v", name, err)
		}
	}
	if _, c := storedCredential(t, mem, pk.ID); c.Authenticator.SignCount != 5 || c.Authenticator.CloneWarning {
		t.Errorf("a refused count was stored: %+v", c.Authenticator)
	}
	a.SignCount = 9
	if _, _, err := passkeyLogin(t, s, a); err != nil {
		t.Errorf("a count that moved on = %v", err)
	}

	synced, _ := addPasskey(t, s, u.ID, "synced")
	synced.KeepCount = true
	for range 2 {
		if _, _, err := passkeyLogin(t, s, synced); err != nil {
			t.Errorf("an authenticator that counts nothing = %v", err)
		}
	}
	// Once one counts, zero is going back.
	synced.KeepCount = false
	if _, _, err := passkeyLogin(t, s, synced); err != nil { // 1
		t.Fatal(err)
	}
	synced.SignCount, synced.KeepCount = 0, true
	if _, _, err := passkeyLogin(t, s, synced); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("zero after counting = %v", err)
	}
}

func TestPasskeyDisabledAccount(t *testing.T) {
	s, mem, _ := newPasskeyService(t)
	ctx := context.Background()
	u := user(t, s, "lu", false)
	a, _ := addPasskey(t, s, u.ID, "phone")
	if _, err := s.SetDisabled(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, raw, err := passkeyLogin(t, s, a); !errors.Is(err, ErrDisabled) || raw != "" {
		t.Errorf("disabled = %q, %v", raw, err)
	}
	if len(mem.sessions) != 0 {
		t.Errorf("a disabled account got a session: %+v", mem.sessions)
	}
	// Only once the assertion verifies: a bad one is a bad one.
	a.CorruptSignature = true
	if _, _, err := passkeyLogin(t, s, a); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("disabled, bad signature = %v", err)
	}
}

// passkeyFaults fails the store calls the passkey paths make.
type passkeyFaults struct {
	DB
	find, user, list, use, session error
	useConflict                    bool
}

func (f passkeyFaults) FindMethodBySubject(ctx context.Context, kind, subject string) (Method, error) {
	if f.find != nil {
		return Method{}, f.find
	}
	return f.DB.FindMethodBySubject(ctx, kind, subject)
}
func (f passkeyFaults) GetUser(ctx context.Context, id string) (User, error) {
	if f.user != nil {
		return User{}, f.user
	}
	return f.DB.GetUser(ctx, id)
}
func (f passkeyFaults) ListMethods(ctx context.Context, userID string) ([]Method, error) {
	if f.list != nil {
		return nil, f.list
	}
	return f.DB.ListMethods(ctx, userID)
}
func (f passkeyFaults) UseMethod(ctx context.Context, id string, prev, next []byte, at time.Time) error {
	if f.useConflict {
		// Another use of the passkey lands first.
		if err := f.DB.UseMethod(ctx, id, prev, append([]byte(" "), prev...), at); err != nil {
			return err
		}
	} else if f.use != nil {
		return f.use
	}
	return f.DB.UseMethod(ctx, id, prev, next, at)
}
func (f passkeyFaults) CreateSession(ctx context.Context, se Session) error {
	if f.session != nil {
		return f.session
	}
	return f.DB.CreateSession(ctx, se)
}

func TestPasskeyStoreFailures(t *testing.T) {
	s, mem, _ := newPasskeyService(t)
	ctx := context.Background()
	u := user(t, s, "lu", false)
	a, _ := addPasskey(t, s, u.ID, "phone")
	boom := errors.New("boom")
	for name, f := range map[string]passkeyFaults{
		"find":    {find: boom},
		"user":    {user: boom},
		"use":     {use: boom},
		"session": {session: boom},
	} {
		f.DB = mem
		s.db = f
		if _, _, err := passkeyLogin(t, s, a); !errors.Is(err, boom) {
			t.Errorf("%s failing = %v", name, err)
		}
	}
	// A concurrent use of the same passkey that landed first wins.
	s.db = passkeyFaults{DB: mem, useConflict: true}
	if _, _, err := passkeyLogin(t, s, a); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("lost the race = %v", err)
	}

	s.db = passkeyFaults{DB: mem, list: boom}
	if _, _, err := s.BeginPasskeyRegistration(ctx, u.ID); !errors.Is(err, boom) {
		t.Errorf("begin, list failing = %v", err)
	}
	if _, err := s.ListPasskeys(ctx, u.ID); !errors.Is(err, boom) {
		t.Errorf("list failing = %v", err)
	}
	if _, err := s.RenamePasskey(ctx, u.ID, "x", "y"); !errors.Is(err, boom) {
		t.Errorf("rename, list failing = %v", err)
	}
	s.db = mem
	id, opts, _ := s.BeginPasskeyRegistration(ctx, u.ID)
	s.db = passkeyFaults{DB: mem, user: boom}
	if _, err := s.FinishPasskeyRegistration(ctx, u.ID, id, "phone", passkeytest.New(t, rpOrigin).Create(t, opts)); !errors.Is(err, boom) {
		t.Errorf("finish, user failing = %v", err)
	}
}

func TestPasskeyCeremonyCap(t *testing.T) {
	s, _, now := newPasskeyService(t)
	ctx := context.Background()
	for range passkeyCeremonyMax {
		if _, _, err := s.BeginPasskeyLogin(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.BeginPasskeyLogin(ctx); !errors.Is(err, ErrCeremoniesFull) {
		t.Errorf("past the cap = %v", err)
	}
	u := user(t, s, "lu", false)
	if _, _, err := s.BeginPasskeyRegistration(ctx, u.ID); !errors.Is(err, ErrCeremoniesFull) {
		t.Errorf("registration past the cap = %v", err)
	}
	// Expired ceremonies make room.
	*now = now.Add(passkeyCeremonyTTL)
	if _, _, err := s.BeginPasskeyLogin(ctx); err != nil {
		t.Errorf("after they expired = %v", err)
	}
	if n := len(s.passkeys.ceremonies); n != 1 {
		t.Errorf("%d ceremonies kept, want 1", n)
	}
}

func TestEnablePasskeys(t *testing.T) {
	for url, want := range map[string][2]string{
		"https://apo.example:8443/": {"apo.example", "https://apo.example:8443"},
		"https://Apo.Example/ui":    {"apo.example", "https://apo.example"},
		"http://localhost:18080":    {"localhost", "http://localhost:18080"},
	} {
		s, _, _ := newService(t)
		if err := s.EnablePasskeys(url, "Apothecary"); err != nil {
			t.Errorf("%s: %v", url, err)
			continue
		}
		c := s.passkeys.wa.Config
		if c.RPID != want[0] || !slices.Equal(c.RPOrigins, []string{want[1]}) || c.RPDisplayName != "Apothecary" {
			t.Errorf("%s: RP %q, origins %v", url, c.RPID, c.RPOrigins)
		}
	}
	for _, url := range []string{"", "https://10.0.0.5", "https://[::1]:8080", "http://apo.example", "ftp://apo.example", "https://", "://nope"} {
		s, _, _ := newService(t)
		if err := s.EnablePasskeys(url, "Apothecary"); err == nil {
			t.Errorf("%q enabled passkeys", url)
		}
		if got := s.Methods(); !slices.Equal(got, []string{KindPassword}) {
			t.Errorf("%q: methods = %v", url, got)
		}
	}
}

// With passkeys off no ceremony runs, but the passkeys a person holds
// still list, rename and go.
func TestPasskeysOff(t *testing.T) {
	s, mem, now := newService(t)
	ctx := context.Background()
	u := user(t, s, "lu", false)
	if _, _, err := s.BeginPasskeyRegistration(ctx, u.ID); !errors.Is(err, ErrPasskeysOff) {
		t.Errorf("begin registration = %v", err)
	}
	if _, err := s.FinishPasskeyRegistration(ctx, u.ID, "c", "phone", nil); !errors.Is(err, ErrPasskeysOff) {
		t.Errorf("finish registration = %v", err)
	}
	if _, _, err := s.BeginPasskeyLogin(ctx); !errors.Is(err, ErrPasskeysOff) {
		t.Errorf("begin login = %v", err)
	}
	if _, _, err := s.FinishPasskeyLogin(ctx, "c", nil, "tests"); !errors.Is(err, ErrPasskeysOff) {
		t.Errorf("finish login = %v", err)
	}
	if err := mem.PutMethod(ctx, Method{ID: "pk", UserID: u.ID, Kind: KindPasskey, Subject: "cred", Config: map[string]any{"label": "old"}, CreatedAt: *now, UpdatedAt: *now}); err != nil {
		t.Fatal(err)
	}
	if list, err := s.ListPasskeys(ctx, u.ID); err != nil || len(list) != 1 {
		t.Errorf("list = %+v, %v", list, err)
	}
	if pk, err := s.RenamePasskey(ctx, u.ID, "pk", "new"); err != nil || pk.Label != "new" {
		t.Errorf("rename = %+v, %v", pk, err)
	}
	if err := s.DeletePasskey(ctx, u.ID, "pk"); err != nil {
		t.Errorf("delete = %v", err)
	}
}

func TestRenamePasskey(t *testing.T) {
	s, mem, now := newPasskeyService(t)
	ctx := context.Background()
	u := user(t, s, "lu", false)
	other := user(t, s, "bo", false)
	_, pk := addPasskey(t, s, u.ID, "phone")
	before, _ := storedCredential(t, mem, pk.ID)

	*now = now.Add(time.Hour)
	got, err := s.RenamePasskey(ctx, u.ID, pk.ID, " laptop ")
	if err != nil || got.Label != "laptop" || got.ID != pk.ID || !got.CreatedAt.Equal(pk.CreatedAt) {
		t.Fatalf("rename = %+v, %v", got, err)
	}
	after, _ := storedCredential(t, mem, pk.ID)
	if after.Config["label"] != "laptop" || string(after.Secret) != string(before.Secret) || !after.UpdatedAt.Equal(*now) {
		t.Errorf("renamed row = %+v", after)
	}
	if _, err := s.RenamePasskey(ctx, other.ID, pk.ID, "mine"); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user's passkey = %v", err)
	}
	pw, _ := mem.GetMethod(ctx, u.ID, KindPassword)
	if _, err := s.RenamePasskey(ctx, u.ID, pw.ID, "pw"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the password = %v", err)
	}
	if _, err := s.RenamePasskey(ctx, u.ID, pk.ID, " "); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty label = %v", err)
	}
}

func TestDeletePasskey(t *testing.T) {
	s, mem, now := newPasskeyService(t)
	ctx := context.Background()
	u := user(t, s, "lu", false)
	other := user(t, s, "bo", false)
	_, pk := addPasskey(t, s, u.ID, "phone")
	if err := s.DeletePasskey(ctx, other.ID, pk.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user's passkey = %v", err)
	}
	pw, _ := mem.GetMethod(ctx, u.ID, KindPassword)
	if err := s.DeletePasskey(ctx, u.ID, pw.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the password through the passkey route = %v", err)
	}
	if err := s.DeletePasskey(ctx, u.ID, pk.ID); err != nil {
		t.Fatalf("delete beside the password = %v", err)
	}
	if list, _ := s.ListPasskeys(ctx, u.ID); len(list) != 0 {
		t.Errorf("after delete = %+v", list)
	}

	// An account whose one way in is a passkey keeps it.
	if err := mem.CreateUser(ctx, User{ID: "solo", Handle: "solo", Email: "solo@example.test", CreatedAt: *now, UpdatedAt: *now}); err != nil {
		t.Fatal(err)
	}
	_, only := addPasskey(t, s, "solo", "phone")
	if err := s.DeletePasskey(ctx, "solo", only.ID); !errors.Is(err, ErrLastMethod) || !errors.Is(err, ErrInvalid) {
		t.Errorf("the last method = %v", err)
	}
	if list, _ := s.ListPasskeys(ctx, "solo"); len(list) != 1 {
		t.Errorf("the last passkey went: %+v", list)
	}
}
