# Sign in with a passkey

Refines `2026-10-27-accounts-multi-user-no-organisation-level.md`: its
"passkeys are more rows of the same shape with a `Verifier` per kind" holds
for the rows, not for the `Verifier`. A person registers passkeys
(WebAuthn discoverable credentials) on their account page and signs in with
one beside the password, which stays.

## Why this shape

- **Library.** `github.com/go-webauthn/webauthn`: maintained, it parses
  CBOR, COSE and every attestation format, and checks the client data, the
  RP ID hash, the flags and the signature. Our code touches CBOR only in the
  test authenticator, through the library's own encoders.
- **Not a `Verifier`.** `Verifier.Verify(method, proof)` is one proof
  string against one stored row. WebAuthn is two steps around a challenge
  the server issued, and a discoverable sign-in names no account until the
  assertion does. So the password keeps `SignIn`, and passkeys get their own
  pair on `auth.Service` (`internal/account/auth/passkey.go`): begin hands
  out options with a fresh challenge, finish verifies what came back.
  `SignIn("passkey", …)` is a 400 that names the passkey routes.
- **Challenges in memory.** Pending ceremonies live in `auth.Service`, as
  the CLI's sign-ins (`cliLogins`) do: the engine is one replica
  (`replicas: 1`, `Recreate`), and a restart costs a retry. Each has an
  opaque random id, kept as its sha256, with the library's `SessionData`,
  its purpose (register or sign in), the user (register) and an expiry two
  minutes on (the service clock; the library's own session expiry stays on
  as a second check). Finish removes the ceremony before it verifies, so it
  takes one try, replayed or not. Expired ones are swept on every begin, and
  at most 1000 wait (the sign-in begin is public): past that, begin is a
  503. More than one replica would need them in the database.
- **RP ID and origin from `PublicURL`.** The RP ID is its host, the one
  origin its `scheme://host[:port]`. Without `PublicURL` passkeys are off:
  `/api/auth/status` does not list `passkey` and the ceremony routes answer
  503. A `PublicURL` browsers refuse as a relying party — an IP address, or
  plain http on anything but `localhost` — leaves them off too, with a
  warning in the boot log. A person's passkeys still list, rename and go
  while passkeys are off, and changing `PublicURL`'s host orphans them
  (still listed, deletable).
- **No migration.** A passkey is an `auth_methods` row: `kind = passkey`,
  `subject` the base64url credential id (the `(kind, subject)` unique index
  keeps one owner per credential), `secret` the library's whole
  `Credential` as JSON (public key, transports, the backup flags it checks on
  every later sign-in, AAGUID, sign count), `config.label` the display name.
  The user handle is the user's id.
- **Failures read as a password's.** An unknown credential, a user handle
  that is not the credential's owner, a bad signature, a wrong origin or RP
  ID, a ceremony unknown, spent or expired: 401 "invalid credentials". A
  disabled account is 403, and only once the assertion verifies. The sign-in
  starts the same browser session `postLogin` does.
- **Sign count.** Refused unless it moved on, or both it and the stored one
  are 0 (the WebAuthn rule; the library only flags it). Synced passkeys
  that always say 0 keep working; an authenticator that repeats a non-zero
  count is refused. The new state is written with a compare-and-swap on the
  stored secret (`auth.DB.UseMethod`), with `last_used_at`, so of two
  sign-ins with one passkey at once the later write fails (401).
- **The last method stays.** `auth.DB.DeleteMethod` is owner-scoped and
  refuses a user's last method (`ErrLastMethod`, 400), decided in the store:
  Postgres locks the user's row first, so of two deletes of one person's last
  two methods one is refused.
- **Throttle.** Passkey begin and finish use the password's `loginLimiter`,
  keyed on the client address and `#passkey`, which no handle or email can
  be: eight failures in fifteen minutes and begin and finish answer 429; a
  success clears it.

## Tests that hold it

`internal/account/auth/passkey_test.go` (through `passkeytest`, a virtual
P-256 authenticator), the `authtest` contract cases for `DeleteMethod`,
`UseMethod` and `SetMethodConfig` (Mem and Postgres, the concurrent deletes
included), `internal/httpapi/passkeys_test.go`, the public-route allowlist
in `auth_test.go`, and `TestPasskeysFollowThePublicURL` in
`cmd/apothecaryd/wire_test.go`. In CPUI, `src/lib/core/webauthn.test.ts`,
`SignIn.test.ts` and `PasskeySection.test.ts`, with `navigator.credentials`
stubbed.
