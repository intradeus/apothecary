package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"apothecary/internal/account/auth"
	"apothecary/internal/account/auth/passkeytest"
	"apothecary/internal/engine"
)

// The relying party the tests' passkeys belong to: localhost, the one host
// plain http may be. The test server answers on 127.0.0.1; what binds a
// ceremony is the origin the client data names, not the request's host.
const passkeyOrigin = "http://localhost:18080"

func newPasskeyEnv(t *testing.T) *env {
	t.Helper()
	x := newEnv(t, engine.Config{})
	if err := x.srv.Auth.EnablePasskeys(passkeyOrigin, "Apothecary"); err != nil {
		t.Fatal(err)
	}
	return x
}

func jsonBody(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// addPasskey registers a fresh authenticator's passkey over the API, as the
// cookie's person.
func (x *env) addPasskey(t *testing.T, cookie map[string]string, label string) (*passkeytest.Authenticator, auth.Passkey) {
	t.Helper()
	res, body := x.bare(t, "POST", "/api/me/passkeys/challenge", "", cookie)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("registration challenge = %d %s", res.StatusCode, body)
	}
	ch := decode[PasskeyChallenge](t, []byte(body))
	a := passkeytest.New(t, passkeyOrigin)
	res, body = x.bare(t, "POST", "/api/me/passkeys", jsonBody(t, PasskeyRegisterRequest{
		Ceremony: ch.Ceremony, Label: label, Credential: a.Create(t, ch.Options),
	}), cookie)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("register = %d %s", res.StatusCode, body)
	}
	return a, decode[auth.Passkey](t, []byte(body))
}

// passkeyChallenge opens a sign-in, anonymously.
func (x *env) passkeyChallenge(t *testing.T) PasskeyChallenge {
	t.Helper()
	res, body := x.bare(t, "POST", "/api/auth/passkey/challenge", "", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("login challenge = %d %s", res.StatusCode, body)
	}
	return decode[PasskeyChallenge](t, []byte(body))
}

// passkeyLogin is one whole sign-in with a.
func (x *env) passkeyLogin(t *testing.T, a *passkeytest.Authenticator) (*http.Response, string) {
	t.Helper()
	ch := x.passkeyChallenge(t)
	return x.bare(t, "POST", "/api/auth/passkey/login", jsonBody(t, PasskeyLoginRequest{Ceremony: ch.Ceremony, Credential: a.Get(t, ch.Options)}), nil)
}

func sessionOf(t *testing.T, res *http.Response) map[string]string {
	t.Helper()
	for _, c := range res.Cookies() {
		if c.Name == sessionCookie {
			return map[string]string{"Cookie": c.Name + "=" + c.Value}
		}
	}
	t.Fatalf("no session cookie: %v", res.Header)
	return nil
}

func TestPasskeysOffWithoutAPublicURL(t *testing.T) {
	x := newEnv(t, engine.Config{})
	res, body := x.bare(t, "GET", "/api/auth/status", "", nil)
	if st := decode[AuthStatus](t, []byte(body)); res.StatusCode != http.StatusOK || !slices.Equal(st.Methods, []string{auth.KindPassword}) {
		t.Errorf("status = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "POST", "/api/auth/passkey/challenge", "", nil); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("login challenge = %d %s", res.StatusCode, body)
	}
	if res, body := x.do(t, "POST", "/api/me/passkeys/challenge", nil, nil); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("registration challenge = %d %s", res.StatusCode, body)
	}
	if res, body := x.do(t, "POST", "/api/auth/passkey/login", PasskeyLoginRequest{Ceremony: "c", Credential: json.RawMessage(`{}`)}, nil); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("login = %d %s", res.StatusCode, body)
	}
	if res, body := x.do(t, "GET", "/api/me/passkeys", nil, nil); res.StatusCode != http.StatusOK || string(body) != "[]\n" {
		t.Errorf("list = %d %q", res.StatusCode, body)
	}

	if err := x.srv.Auth.EnablePasskeys(passkeyOrigin, "Apothecary"); err != nil {
		t.Fatal(err)
	}
	_, body = x.bare(t, "GET", "/api/auth/status", "", nil)
	if st := decode[AuthStatus](t, []byte(body)); !slices.Equal(st.Methods, []string{auth.KindPasskey, auth.KindPassword}) {
		t.Errorf("status with passkeys = %s", body)
	}
}

// Register with a session, sign out, sign back in with the passkey: the
// session it starts is a browser session like a password's.
func TestPasskeyRoundTrip(t *testing.T) {
	x := newPasskeyEnv(t)
	x.addPasswordUser(t, "lu", false)
	_, cookie := x.login(t, "lu", goodPassword)
	a, pk := x.addPasskey(t, cookie, "phone")
	if pk.Label != "phone" || pk.ID == "" {
		t.Errorf("registered = %+v", pk)
	}
	x.addPasskey(t, cookie, "YubiKey")
	res, body := x.bare(t, "GET", "/api/me/passkeys", "", cookie)
	if list := decode[[]auth.Passkey](t, []byte(body)); res.StatusCode != http.StatusOK || len(list) != 2 || list[0].Label != "phone" || list[1].Label != "YubiKey" {
		t.Errorf("list = %d %s", res.StatusCode, body)
	}
	if strings.Contains(body, "publicKey") || strings.Contains(body, "secret") {
		t.Errorf("the list carries a credential: %s", body)
	}
	if res, body := x.bare(t, "POST", "/api/auth/logout", "", cookie); res.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d %s", res.StatusCode, body)
	}

	res, body = x.passkeyLogin(t, a)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("passkey login = %d %s", res.StatusCode, body)
	}
	me := decode[Me](t, []byte(body))
	if me.User.Handle != "lu" || !slices.Equal(me.Methods, []string{auth.KindPassword, auth.KindPasskey}) {
		t.Errorf("me = %+v", me)
	}
	session := sessionOf(t, res)
	if res, body := x.bare(t, "GET", "/api/me", "", session); res.StatusCode != http.StatusOK || !strings.Contains(body, `"handle":"lu"`) {
		t.Errorf("me with the passkey's session = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "GET", "/api/me/passkeys", "", session); !strings.Contains(body, `"last_used_at"`) {
		t.Errorf("last use not listed = %d %s", res.StatusCode, body)
	}
}

// A passkey that does not check out is answered as a wrong password is,
// and a disabled account as a disabled account.
func TestPasskeyLoginRefusals(t *testing.T) {
	x := newPasskeyEnv(t)
	lu := x.addPasswordUser(t, "lu", false)
	_, cookie := x.login(t, "lu", goodPassword)
	a, _ := x.addPasskey(t, cookie, "phone")

	_, wrongPassword := x.bare(t, "POST", "/api/auth/login", `{"login":"lu","proof":"wrong one"}`, nil)
	stranger := passkeytest.New(t, passkeyOrigin)
	stranger.UserHandle = []byte(lu.ID)
	if res, body := x.passkeyLogin(t, stranger); res.StatusCode != http.StatusUnauthorized || body != wrongPassword {
		t.Errorf("unknown credential = %d %s, a wrong password reads %s", res.StatusCode, body, wrongPassword)
	}
	a.CorruptSignature = true
	if res, body := x.passkeyLogin(t, a); res.StatusCode != http.StatusUnauthorized || body != wrongPassword {
		t.Errorf("bad signature = %d %s", res.StatusCode, body)
	}
	a.CorruptSignature = false
	ch := x.passkeyChallenge(t)
	finish := jsonBody(t, PasskeyLoginRequest{Ceremony: ch.Ceremony, Credential: a.Get(t, ch.Options)})
	if res, body := x.bare(t, "POST", "/api/auth/passkey/login", finish, nil); res.StatusCode != http.StatusOK {
		t.Fatalf("login = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "POST", "/api/auth/passkey/login", finish, nil); res.StatusCode != http.StatusUnauthorized || body != wrongPassword {
		t.Errorf("replayed = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "POST", "/api/auth/passkey/login", "{", nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("malformed = %d %s", res.StatusCode, body)
	}
	// A cross-site page cannot sign a browser in.
	ch = x.passkeyChallenge(t)
	if res, body := x.bare(t, "POST", "/api/auth/passkey/login", jsonBody(t, PasskeyLoginRequest{Ceremony: ch.Ceremony, Credential: a.Get(t, ch.Options)}),
		map[string]string{"Sec-Fetch-Site": "cross-site"}); res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site = %d %s", res.StatusCode, body)
	}

	if res, body := x.do(t, "PUT", "/api/users/"+lu.ID, UserUpdateRequest{Disabled: ptr(true)}, nil); res.StatusCode != http.StatusOK {
		t.Fatalf("disable = %d %s", res.StatusCode, body)
	}
	_, disabled := x.bare(t, "POST", "/api/auth/login", jsonBody(t, LoginRequest{Login: "lu", Proof: goodPassword}), nil)
	if res, body := x.passkeyLogin(t, a); res.StatusCode != http.StatusForbidden || body != disabled {
		t.Errorf("disabled = %d %s, a password reads %s", res.StatusCode, body, disabled)
	}
}

// Failures from one address are throttled, the challenge too; a success
// wipes the slate.
func TestPasskeyLoginThrottle(t *testing.T) {
	x := newPasskeyEnv(t)
	x.addPasswordUser(t, "lu", false)
	_, cookie := x.login(t, "lu", goodPassword)
	a, _ := x.addPasskey(t, cookie, "phone")
	fail := func() int {
		a.CorruptSignature = true
		defer func() { a.CorruptSignature = false }()
		res, _ := x.passkeyLogin(t, a)
		return res.StatusCode
	}
	for range loginFailMax - 1 {
		if got := fail(); got != http.StatusUnauthorized {
			t.Fatalf("failure = %d", got)
		}
	}
	if res, body := x.passkeyLogin(t, a); res.StatusCode != http.StatusOK {
		t.Fatalf("success = %d %s", res.StatusCode, body)
	}
	for range loginFailMax - 1 {
		if got := fail(); got != http.StatusUnauthorized {
			t.Fatalf("failure after a success = %d", got)
		}
	}
	// The last failure blocks the address: the finish of a ceremony begun
	// before it, and a new begin, are refused.
	ch := x.passkeyChallenge(t)
	if got := fail(); got != http.StatusUnauthorized {
		t.Fatalf("last failure = %d", got)
	}
	if res, body := x.bare(t, "POST", "/api/auth/passkey/login", jsonBody(t, PasskeyLoginRequest{Ceremony: ch.Ceremony, Credential: a.Get(t, ch.Options)}), nil); res.StatusCode != http.StatusTooManyRequests {
		t.Errorf("finish while blocked = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "POST", "/api/auth/passkey/challenge", "", nil); res.StatusCode != http.StatusTooManyRequests {
		t.Errorf("challenge while blocked = %d %s", res.StatusCode, body)
	}
	// The password's throttle is the account's own.
	if res, _ := x.login(t, "lu", goodPassword); res.StatusCode != http.StatusOK {
		t.Errorf("password login beside a blocked passkey = %d", res.StatusCode)
	}
}

func TestMyPasskeys(t *testing.T) {
	x := newPasskeyEnv(t)
	x.addPasswordUser(t, "lu", false)
	_, cookie := x.login(t, "lu", goodPassword)
	_, pk := x.addPasskey(t, cookie, "phone")
	other := x.session(t, testUser)

	if res, body := x.bare(t, "PUT", "/api/me/passkeys/"+pk.ID, `{"label":"laptop"}`, cookie); res.StatusCode != http.StatusOK || decode[auth.Passkey](t, []byte(body)).Label != "laptop" {
		t.Errorf("rename = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "PUT", "/api/me/passkeys/"+pk.ID, `{"label":" "}`, cookie); res.StatusCode != http.StatusBadRequest {
		t.Errorf("empty label = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "PUT", "/api/me/passkeys/"+pk.ID, `{"label":"mine"}`, other); res.StatusCode != http.StatusNotFound {
		t.Errorf("another's rename = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "PUT", "/api/me/passkeys/"+pk.ID, `{`, cookie); res.StatusCode != http.StatusBadRequest {
		t.Errorf("malformed rename = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "DELETE", "/api/me/passkeys/"+pk.ID, "", other); res.StatusCode != http.StatusNotFound {
		t.Errorf("another's delete = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "DELETE", "/api/me/passkeys/"+pk.ID, "", cookie); res.StatusCode != http.StatusNoContent {
		t.Errorf("delete = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "POST", "/api/me/passkeys", `{`, cookie); res.StatusCode != http.StatusBadRequest {
		t.Errorf("malformed register = %d %s", res.StatusCode, body)
	}
	if res, body := x.bare(t, "POST", "/api/me/passkeys", `{"ceremony":"nope","label":"x","credential":{}}`, cookie); res.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown ceremony = %d %s", res.StatusCode, body)
	}

	// An account whose only way in is a passkey cannot remove it.
	now := time.Now()
	if err := x.users.CreateUser(context.Background(), auth.User{ID: "solo", Handle: "solo", Email: "solo@example.test", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	solo := x.session(t, "solo")
	_, only := x.addPasskey(t, solo, "phone")
	res, body := x.bare(t, "DELETE", "/api/me/passkeys/"+only.ID, "", solo)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, auth.ErrLastMethod.Error()) {
		t.Errorf("the last method = %d %s", res.StatusCode, body)
	}
}
