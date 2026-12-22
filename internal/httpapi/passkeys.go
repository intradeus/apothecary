package httpapi

// Passkeys (WebAuthn) beside the password: a signed-in person registers
// them on their account, and anyone signs in with one. Each ceremony is a
// challenge (begin) and its answer (finish); auth.Service runs both and
// keeps the challenges. The options and the browser's credentials cross
// this layer as opaque JSON.

import (
	"errors"
	"net/http"
	"time"

	"apothecary/internal/account/auth"
	"apothecary/internal/account/authz"
	"apothecary/internal/run/event"
)

// passkeyLoginKey is the rate limiter's login for passkey sign-ins: a
// passkey names no account until it verifies, so failures count per
// address. No handle or email can be it.
const passkeyLoginKey = "#passkey"

// passkeyErr answers a passkey call's failure: passkeys off, or too many
// ceremonies waiting, is 503; the rest is authErr's.
func passkeyErr(w http.ResponseWriter, err error) {
	if errors.Is(err, auth.ErrPasskeysOff) || errors.Is(err, auth.ErrCeremoniesFull) {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	authErr(w, err)
}

// postPasskeyChallenge opens a passkey sign-in.
func (s *Server) postPasskeyChallenge(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeErr(w, http.StatusServiceUnavailable, "authentication is not wired on this server")
		return
	}
	if s.logins.blocked(s.logins.key(r, passkeyLoginKey), time.Now()) {
		writeErr(w, http.StatusTooManyRequests, "too many failed attempts; try again later")
		return
	}
	id, opts, err := s.Auth.BeginPasskeyLogin(r.Context())
	if err != nil {
		passkeyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, PasskeyChallenge{Ceremony: id, Options: opts})
}

// postPasskeyLogin finishes one and starts a browser session, as postLogin
// does: the same throttle, the same refusals.
func (s *Server) postPasskeyLogin(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeErr(w, http.StatusServiceUnavailable, "authentication is not wired on this server")
		return
	}
	var body PasskeyLoginRequest
	if !readJSON(w, r, &body) {
		return
	}
	k := s.logins.key(r, passkeyLoginKey)
	now := time.Now()
	if s.logins.blocked(k, now) {
		writeErr(w, http.StatusTooManyRequests, "too many failed attempts; try again later")
		return
	}
	u, raw, err := s.Auth.FinishPasskeyLogin(r.Context(), body.Ceremony, body.Credential, event.CleanText(r.UserAgent()))
	if err != nil {
		if errors.Is(err, auth.ErrUnauthorized) {
			s.logins.failed(k, now)
		}
		passkeyErr(w, err)
		return
	}
	s.logins.reset(k)
	s.signedIn(w, r, u, raw, http.StatusOK)
}

func (s *Server) listMyPasskeys(w http.ResponseWriter, r *http.Request) {
	pks, err := s.Auth.ListPasskeys(r.Context(), auth.UserID(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, pks)
}

func (s *Server) postMyPasskeyChallenge(w http.ResponseWriter, r *http.Request) {
	id, opts, err := s.Auth.BeginPasskeyRegistration(r.Context(), auth.UserID(r.Context()))
	if err != nil {
		passkeyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, PasskeyChallenge{Ceremony: id, Options: opts})
}

func (s *Server) addMyPasskey(w http.ResponseWriter, r *http.Request) {
	var body PasskeyRegisterRequest
	if !readJSON(w, r, &body) {
		return
	}
	pk, err := s.Auth.FinishPasskeyRegistration(r.Context(), auth.UserID(r.Context()), body.Ceremony, body.Label, body.Credential)
	if err != nil {
		passkeyErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, pk)
}

func (s *Server) renameMyPasskey(w http.ResponseWriter, r *http.Request) {
	var body PasskeyRenameRequest
	if !readJSON(w, r, &body) {
		return
	}
	pk, err := s.Auth.RenamePasskey(r.Context(), auth.UserID(r.Context()), r.PathValue("id"), body.Label)
	if err != nil {
		authErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pk)
}

func (s *Server) deleteMyPasskey(w http.ResponseWriter, r *http.Request) {
	if err := s.Auth.DeletePasskey(r.Context(), auth.UserID(r.Context()), r.PathValue("id")); err != nil {
		authErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// passkeyRoutes is signing in with a passkey, and one's own passkeys.
func (s *Server) passkeyRoutes() []Route {
	return []Route{
		{Method: "POST", Path: "/api/auth/passkey/challenge", ID: "passkeyChallenge", Tag: tagAuth,
			Summary: "Start a passkey sign-in",
			Doc: "Discoverable: no login is asked, the browser offers the passkeys it holds for this instance. " +
				"Hand options to navigator.credentials.get, then POST the credential to /api/auth/passkey/login within two minutes. " +
				"503 when passkeys are off (no usable public URL) or too many sign-ins are waiting; 429 while this address is throttled.",
			Handler: s.postPasskeyChallenge, Returns: PasskeyChallenge{}, Auth: AccessPublic},
		{Method: "POST", Path: "/api/auth/passkey/login", ID: "passkeyLogin", Tag: tagAuth,
			Summary: "Finish a passkey sign-in and start a browser session",
			Doc: "A ceremony takes one try. A credential that does not check out is 401, a disabled account 403, as for a password; " +
				"repeated failures from one address are throttled (429).",
			Handler: s.postPasskeyLogin, Body: PasskeyLoginRequest{}, Returns: Me{}, Auth: AccessPublic},
		{Method: "GET", Path: "/api/me/passkeys", ID: "listMyPasskeys", Tag: tagAuth,
			Summary: "One's passkeys",
			Handler: s.listMyPasskeys, Returns: []auth.Passkey{}, Action: authz.AccountRead},
		{Method: "POST", Path: "/api/me/passkeys/challenge", ID: "passkeyRegistration", Tag: tagAuth,
			Summary: "Start registering a passkey",
			Doc: "Hand options to navigator.credentials.create, then POST the credential to /api/me/passkeys within two minutes. " +
				"503 when passkeys are off (no usable public URL).",
			Handler: s.postMyPasskeyChallenge, Returns: PasskeyChallenge{}, Action: authz.AccountManage},
		{Method: "POST", Path: "/api/me/passkeys", ID: "addMyPasskey", Tag: tagAuth,
			Summary: "Finish registering a passkey",
			Doc:     "400 when the ceremony expired or the credential does not verify; 409 when the passkey is registered already.",
			Handler: s.addMyPasskey, Body: PasskeyRegisterRequest{}, Returns: auth.Passkey{}, Status: http.StatusCreated, Action: authz.AccountManage},
		{Method: "PUT", Path: "/api/me/passkeys/{id}", ID: "renameMyPasskey", Tag: tagAuth,
			Summary: "Relabel a passkey",
			Handler: s.renameMyPasskey, Body: PasskeyRenameRequest{}, Returns: auth.Passkey{}, Action: authz.AccountManage},
		{Method: "DELETE", Path: "/api/me/passkeys/{id}", ID: "deleteMyPasskey", Tag: tagAuth,
			Summary: "Remove a passkey",
			Doc:     "400 when it is the account's last way to sign in.",
			Handler: s.deleteMyPasskey, Status: http.StatusNoContent, Action: authz.AccountManage},
	}
}
