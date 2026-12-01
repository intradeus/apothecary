package logins

import (
	"context"
	"fmt"
	"hash/maphash"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"apothecary/internal/account/providers"
	"apothecary/internal/platform/telemetry"
	"apothecary/internal/project/confstore"
)

// Store is what the keeper reads and writes credentials through
// (confstore.Service).
type Store interface {
	ListCredentials(ctx context.Context, userID string) ([]confstore.ProviderCredential, error)
	OpenCredential(ctx context.Context, id string) (providers.Credential, confstore.ProviderCredential, error)
	SaveRefreshed(ctx context.Context, c providers.Credential) (confstore.ProviderCredential, error)
	DisableCredential(ctx context.Context, id, reason string) error
}

// Defaults: refresh a login when its access token has under Margin left, and
// a ChatGPT login whose token carries no expiry once it is StaleAfter old —
// well inside codex's own eight days, so no workspace ever decides to refresh
// it itself. Every sweeps the store.
//
// The sweep does not wait for those deadlines: it renews each token at a
// point of its own, drawn once per token — while between LeftMin and LeftMax
// of its lifetime is left (never later than Margin), and for an age-based
// ChatGPT login up to StaleSpread ahead of StaleAfter — and its own clock
// wanders around Every. Refreshes then never fall at a fixed offset from a
// sign-in or in step with each other.
const (
	DefaultMargin      = 30 * time.Minute
	DefaultLeftMin     = 0.20
	DefaultLeftMax     = 0.45
	DefaultStaleAfter  = 5 * 24 * time.Hour
	DefaultStaleSpread = 24 * time.Hour
	DefaultEvery       = time.Minute
)

// Notices hears logins their owner must fix (notices.Service); nil = log only.
type Notices interface {
	LoginSignedOut(ctx context.Context, userID, credentialID, name, provider, reason string)
	LoginExpired(ctx context.Context, userID, credentialID, name string, err error)
	LoginRefreshed(ctx context.Context, credentialID string)
}

// Keeper is the one party that redeems refresh tokens.
type Keeper struct {
	store  Store
	client *http.Client
	log    *slog.Logger
	now    func() time.Time

	Margin, StaleAfter time.Duration
	// LeftMin and LeftMax bound the share of a token's lifetime (from its
	// last refresh to its expiry) still left when the sweep renews it; both 0
	// = at Margin.
	LeftMin, LeftMax float64
	// StaleSpread is how far ahead of StaleAfter the sweep may renew a
	// ChatGPT login; 0 = on the deadline.
	StaleSpread time.Duration
	// roll draws a token's point in its window, in [0, 1): the same for the
	// same token, so a sweep every minute does not re-draw it.
	roll func(key string) float64
	// OnRefresh is told every credential the keeper refreshed, after it is
	// persisted: the engine rewrites the live workspaces that hold it.
	OnRefresh func(ctx context.Context, credentialID string)
	// Notices hears logins their owner must fix; nil = log only.
	Notices Notices

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// New builds a keeper over store.
func New(store Store, log *slog.Logger) *Keeper {
	if log == nil {
		log = slog.Default()
	}
	return &Keeper{
		store: store, client: &http.Client{Transport: telemetry.HTTPTransport(http.DefaultTransport)}, log: log, now: time.Now,
		Margin: DefaultMargin, StaleAfter: DefaultStaleAfter,
		LeftMin: DefaultLeftMin, LeftMax: DefaultLeftMax, StaleSpread: DefaultStaleSpread,
		roll:  rollFor(maphash.MakeSeed()),
		locks: map[string]*sync.Mutex{},
	}
}

// rollFor hashes a key under a seed drawn at boot into [0, 1): stable for a
// token while the engine runs, unguessable from outside.
func rollFor(seed maphash.Seed) func(string) float64 {
	return func(key string) float64 {
		return float64(maphash.String(seed, key)>>11) / (1 << 53)
	}
}

func (k *Keeper) lock(id string) func() {
	k.mu.Lock()
	l, ok := k.locks[id]
	if !ok {
		l = &sync.Mutex{}
		k.locks[id] = l
	}
	k.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// due reports whether a login needs refreshing now: under the margin, or,
// for the sweep (early), past the token's own point in its window.
func (k *Keeper) due(c providers.Credential, meta confstore.ProviderCredential, early bool) bool {
	if c.Kind != providers.KindOAuth {
		return false
	}
	p, _ := providers.Get(c.Provider)
	if p.Flow == providers.FlowCopilot {
		return false // the GitHub token is the bearer, and does not expire
	}
	now := k.now()
	if !c.Expires.IsZero() {
		margin := k.Margin
		if early {
			margin = max(margin, k.left(c.Expires, meta))
		}
		return c.Expires.Sub(now) < margin
	}
	if p.Flow == providers.FlowChatGPT {
		if meta.Meta.LastRefresh.IsZero() {
			return true
		}
		stale := k.StaleAfter
		if early {
			stale -= time.Duration(k.point(meta.ID, meta.Meta.LastRefresh) * float64(k.StaleSpread))
		}
		return now.Sub(meta.Meta.LastRefresh) > stale
	}
	return false
}

// left is how much of an expiring token's lifetime is left at its renewal
// point: between LeftMin and LeftMax of it. 0 when the lifetime is unknown
// (never refreshed, or saved already expired).
func (k *Keeper) left(expires time.Time, meta confstore.ProviderCredential) time.Duration {
	issued := meta.Meta.LastRefresh
	if issued.IsZero() || !expires.After(issued) {
		return 0
	}
	share := k.LeftMin + k.point(meta.ID, expires)*(k.LeftMax-k.LeftMin)
	return time.Duration(share * float64(expires.Sub(issued)))
}

// point is where in its window a token's renewal falls, in [0, 1): drawn
// from the credential and the instant that identifies its current token, so
// a new token draws again.
func (k *Keeper) point(id string, at time.Time) float64 {
	return k.roll(id + "|" + at.UTC().Format(time.RFC3339Nano))
}

// DisabledError is a credential the keeper gave up on: its owner must sign in
// again.
type DisabledError struct {
	Name, Reason string
}

func (e *DisabledError) Error() string {
	return fmt.Sprintf("credential %q is disabled: %s", e.Name, e.Reason)
}

// Fresh returns the credential with an access token that will outlive the
// margin, refreshing it first when it would not. What a harness renders into
// a workspace is always read through here. Single-flight: a second caller
// for the same credential waits and gets the first's result rather than
// redeeming the (now spent) refresh token again.
func (k *Keeper) Fresh(ctx context.Context, id string) (providers.Credential, error) {
	return k.fresh(ctx, id, false)
}

// fresh is Fresh; early also renews a token past its point in the spread
// (the sweep).
func (k *Keeper) fresh(ctx context.Context, id string, early bool) (providers.Credential, error) {
	c, meta, err := k.store.OpenCredential(ctx, id)
	if err != nil {
		return c, err
	}
	if meta.Meta.Status == confstore.CredentialDisabled {
		return c, &DisabledError{Name: meta.Name, Reason: meta.Meta.Error}
	}
	if !k.due(c, meta, early) {
		return c, nil
	}
	unlock := k.lock(id)
	defer unlock()
	// Re-read under the lock: whoever held it may have just refreshed.
	c, meta, err = k.store.OpenCredential(ctx, id)
	if err != nil {
		return c, err
	}
	if meta.Meta.Status == confstore.CredentialDisabled {
		return c, &DisabledError{Name: meta.Name, Reason: meta.Meta.Error}
	}
	if !k.due(c, meta, early) {
		return c, nil
	}
	refreshed, err := Refresh(ctx, k.client, c, k.now())
	if err != nil {
		if IsPermanent(err) {
			k.log.Warn("login refresh refused for good; disabling the credential",
				"credential", id, "provider", c.Provider, "reason", err.Error())
			if derr := k.store.DisableCredential(ctx, id, err.Error()); derr != nil {
				k.log.Error("could not record a dead login", "credential", id, "err", derr)
			}
			if k.Notices != nil {
				k.Notices.LoginSignedOut(ctx, meta.UserID, id, meta.Name, c.Provider, err.Error())
			}
			return c, &DisabledError{Name: meta.Name, Reason: err.Error()}
		}
		// Transient: the current token still works until it expires, so a
		// caller with time left proceeds on it.
		k.log.Warn("login refresh failed; will retry", "credential", id, "provider", c.Provider, "err", err)
		if !c.Expires.IsZero() && c.Expires.After(k.now()) {
			return c, nil
		}
		if k.Notices != nil {
			k.Notices.LoginExpired(ctx, meta.UserID, id, meta.Name, err)
		}
		return c, fmt.Errorf("credential %q: refresh failed and the token has expired: %w", meta.Name, err)
	}
	refreshed.ID = id
	if _, err := k.store.SaveRefreshed(ctx, refreshed); err != nil {
		// The provider spent the old refresh token; failing to keep the new
		// one loses the login. Say so loudly.
		k.log.Error("refreshed a login but could not store it; it will need a new sign-in",
			"credential", id, "provider", c.Provider, "err", err)
		return c, fmt.Errorf("credential %q: could not store the refreshed login: %w", meta.Name, err)
	}
	k.log.Info("login refreshed", "credential", id, "provider", c.Provider, "expires", refreshed.Expires)
	if k.Notices != nil {
		k.Notices.LoginRefreshed(ctx, id)
	}
	if k.OnRefresh != nil {
		k.OnRefresh(ctx, id)
	}
	return refreshed, nil
}

// Replace stores a new sign-in's tokens in place of an existing login's: the
// same credential, so every harness integration that references it keeps
// it. It re-enables a disabled login, clears the notices about it, and tells
// the engine so live workspaces get the new token. Under the credential's
// lock, so a refresh in flight finishes first and none redeems the old
// refresh token after.
func (k *Keeper) Replace(ctx context.Context, id string, c providers.Credential) (confstore.ProviderCredential, error) {
	unlock := k.lock(id)
	defer unlock()
	c.ID = id
	pc, err := k.store.SaveRefreshed(ctx, c)
	if err != nil {
		return pc, err
	}
	k.log.Info("login signed in again", "credential", id, "provider", c.Provider, "expires", c.Expires)
	if k.Notices != nil {
		k.Notices.LoginRefreshed(ctx, id)
	}
	if k.OnRefresh != nil {
		k.OnRefresh(ctx, id)
	}
	return pc, nil
}

// Sweep refreshes every login that is due, across all users.
func (k *Keeper) Sweep(ctx context.Context) {
	all, err := k.store.ListCredentials(ctx, "")
	if err != nil {
		k.log.Warn("login sweep: cannot list credentials", "err", err)
		return
	}
	for _, pc := range all {
		if pc.Kind != providers.KindOAuth || pc.Meta.Status == confstore.CredentialDisabled {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if _, err := k.fresh(ctx, pc.ID, true); err != nil {
			k.log.Warn("login sweep", "credential", pc.ID, "err", err)
		}
	}
}

// Run sweeps about every interval — each wait drawn between half and one and
// a half of it — until ctx ends; once immediately, so a login that went
// stale while the engine was down is renewed first.
func (k *Keeper) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = DefaultEvery
	}
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		k.Sweep(ctx)
		t.Reset(wander(every))
	}
}

// wander is every, moved by up to half of it either way.
func wander(every time.Duration) time.Duration {
	return every/2 + rand.N(every)
}
