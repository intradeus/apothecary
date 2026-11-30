// Package httpapi is the engine's HTTP surface (DESIGN.md §8): stdlib
// net/http, hand-rolled SSE. Every route is reached as a signed-in user
// unless its table entry says otherwise (auth.go): the instance admin, the
// in-workspace shim's per-run bearer token, or anyone for sign-in itself.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"apothecary/internal/account/auth"
	"apothecary/internal/account/authz"
	"apothecary/internal/account/logins"
	"apothecary/internal/analytics"
	"apothecary/internal/assistant"
	"apothecary/internal/engine"
	"apothecary/internal/engine/ask"
	"apothecary/internal/engine/authsink"
	"apothecary/internal/engine/browsermcp"
	"apothecary/internal/engine/egress"
	"apothecary/internal/engine/mrs"
	"apothecary/internal/notices"
	"apothecary/internal/platform/filestore"
	"apothecary/internal/project/channels"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/kinds"
	"apothecary/internal/project/tickets"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
	"apothecary/internal/skills/skillstore"
	"apothecary/internal/workspace/envcheck"
	"apothecary/internal/workspace/envstate"
	"apothecary/internal/workspace/resources"
	"apothecary/internal/workspace/runports"
	"apothecary/internal/workspace/services"
	"apothecary/internal/workspace/wsinfo"
)

type Server struct {
	// Runs is the engine: the run lifecycle, pings, holds and messages.
	Runs     *engine.Engine
	Store    event.Store
	Registry *channels.Registry
	RunsDir  string
	// Conf is the config-plane store (DESIGN2 §10); nil disables those
	// routes (bare test servers).
	Conf *confstore.Service
	// Kinds serves GET /api/kinds descriptors.
	Kinds *kinds.Registry
	// Ops runs integration tests / repo listing (the resolver); nil = 503.
	Ops IntegrationOps
	// Runtimes is what the instance's provisioner offers workshops for their
	// sandbox runtime, and the check a saved workshop passes (the
	// resolver); nil = no choice offered, nothing checked.
	Runtimes RuntimeOffers
	// Sources resolves ticketsource integrations for the ticket factory (the
	// resolver again); nil = no remote tracker is read and the routes say so.
	Sources tickets.Sources
	// Live reads the workshops' ticket sources (one cache, shared with the
	// engine and the automations); nil = the workshop ticket routes answer
	// 503.
	Live *tickets.Live
	// Trackers resolves a remote ticket source's writer (the resolver) for
	// the ticket page's status, label and comment writes; nil = those writes
	// on a remote tracker answer 503.
	Trackers TicketWriters
	// Pings serves the durable request/response projection (PLAN4 M15);
	// nil falls back to the engine's in-memory pending registry.
	Pings PingStore
	// Attachments/Snapshots are the file stores (DESIGN-FILES): human uploads
	// and the engine-captured record. nil disables the respective routes
	// (uploads → 503, lists → empty).
	Attachments *filestore.Attachments
	Snapshots   *filestore.Snapshots
	// Skills is the skill library (TODO 38); nil disables its routes.
	// SkillImports brings public folders in and refreshes them; nil = the
	// import and refresh routes answer 503.
	Skills       *skillstore.Store
	SkillImports *skillstore.Importer
	// CPUIDir, when set, is served at / with an SPA fallback to index.html
	// (the built SvelteKit bundle; the CPUI talks only to this API).
	CPUIDir string
	// Auth is who a request is (TODO 25): sessions, tokens, accounts. nil
	// answers every user route 503 — a server without it is misconfigured,
	// never open.
	Auth *auth.Service
	// Authz decides what a signed-in request may do (internal/account/authz):
	// every user route's action, on the resource its path names. nil
	// answers every user route 503, like Auth.
	Authz *authz.Authorizer
	// SSH is the engine's SSH door (TODO 46), for the run page's connection
	// facts and for ending a disabled account's sessions; nil = no door.
	SSH SSHAccess
	// Limits are the instance's capacity caps: read by every user, set by
	// an admin. nil = the engine defaults, read-only (bare test servers).
	Limits LimitsSetting
	// HoldTimeout is the ping long-poll hold (§8: 55 s).
	HoldTimeout time.Duration
	Log         *slog.Logger
	// Apps serves host-routed exposed ports (apps.go); nil = exposures are
	// loopback listeners the engine binds itself.
	Apps *Apps
	// Keeper refreshes provider logins (a credential's Test refreshes a due
	// one); SignIns runs sign-in flows. nil: tests open credentials as
	// stored, and signing in answers 503.
	Keeper  *logins.Keeper
	SignIns *logins.SignIns
	// MRs reads merge requests from the projects' repository hosts.
	MRs *mrs.Service
	// Resources serves the run-page resource graphs.
	Resources *resources.Sampler
	// EnvState is the workspace badges: reconciled container status and the
	// engine's in-flight workspace ops (the same store the engine claims).
	EnvState *envstate.Store
	// Workspaces reaches run workspaces: checkouts and the sidecar, the live
	// log, SSH facts, the build cache.
	Workspaces *wsinfo.Service
	// EnvCheck runs workspace compliance checks for projects.
	EnvCheck *envcheck.Registry
	// Egress is the live egress controls and the audit trail.
	Egress *egress.Service
	// Ask runs the runs' Ask panes.
	Ask *ask.Service
	// Analytics answers the run-analytics queries and keeps the person's
	// dashboards and scorecards (TODO 23); nil disables its routes.
	Analytics *analytics.Service
	// Assistant is the conversation beside the flow, ticket and skill
	// pages (docs/plans/assistant-plan.md); nil disables its routes.
	Assistant *assistant.Service
	// Notices is the feed of setup problems a person must act on (TODO 51);
	// nil disables its routes.
	Notices *notices.Service
	// AuthSink serves the per-run auth brokers (the same sink the engine
	// registers live workspaces with).
	AuthSink *authsink.Sink
	// Ports exposes run ports and lists the discovered ones.
	Ports *runports.Service
	// Browser opens the agents' browser sessions and reports the project
	// browser's state.
	Browser *browsermcp.Service
	// Services is the run page's service start/stop/log.
	Services *services.Control
	// DB answers the readiness probe (GET /readyz); nil = ready whenever
	// the server is not draining (bare test servers have no database).
	DB interface{ Ping(context.Context) error }
	// GrafanaURL is where the admin's System hub links for the platform
	// dashboards (APOTHECARY_GRAFANA_URL); "" = not configured.
	GrafanaURL string

	// Version is the engine's build version (cmd/apothecaryd's main.version),
	// told to anyone who asks GET /api/auth/status: the CLI compares it
	// with its own.
	Version string
	// PublicURL is the UI's origin as browsers reach it
	// (APOTHECARY_PUBLIC_URL); "" = each request's own scheme and host.
	PublicURL string
	// CLITokenIdle is the inactivity window of the tokens a terminal
	// sign-in mints (APOTHECARY_CLI_TOKEN_IDLE); 0 = DefaultCLITokenIdle.
	CLITokenIdle time.Duration

	logins    loginLimiter
	cliLogins cliLogins

	// drain is closed by Drain: the long-lived responses (event streams,
	// ask_human holds) end on it.
	drainInit, drainOnce sync.Once
	drain                chan struct{}
}

// Drain ends the server's long-lived responses — run and Ask event streams
// end (a browser reconnects and resumes from its last event id), ask_human
// holds answer 204 (the shim re-polls) — so a graceful shutdown need not
// wait them out. Register it with http.Server.RegisterOnShutdown.
func (s *Server) Drain() {
	s.draining()
	s.drainOnce.Do(func() { close(s.drain) })
}

// draining is closed once the server starts shutting down.
func (s *Server) draining() <-chan struct{} {
	s.drainInit.Do(func() { s.drain = make(chan struct{}) })
	return s.drain
}

func New(e *engine.Engine, store event.Store, reg *channels.Registry, runsDir string) *Server {
	return &Server{
		Runs: e, Store: store, Registry: reg, RunsDir: runsDir,
		HoldTimeout: 55 * time.Second,
		Log:         slog.Default(),
	}
}

// serveCPUI serves the built CPUI bundle with an SPA fallback: files that
// exist are served as-is, everything else gets index.html so client-side
// routes deep-link correctly.
func (s *Server) serveCPUI(w http.ResponseWriter, r *http.Request) {
	p := filepath.Join(s.CPUIDir, filepath.Clean("/"+r.URL.Path))
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		http.ServeFile(w, r, p)
		return
	}
	http.ServeFile(w, r, filepath.Join(s.CPUIDir, "index.html"))
}

// --- helpers ----------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

// readOptionalJSON is readJSON for a body a client may leave out: an absent
// body leaves v as it is. A length of -1 is a body of unknown length
// (chunked, or HTTP/2 without Content-Length), not an absent one, so every
// body but a declared-empty one is decoded; a stream that turns out empty
// counts as none. A body is one JSON value: anything after it, like a
// malformed, mistyped or oversized one, is a 400.
func readOptionalJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.ContentLength == 0 {
		return true
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	err := dec.Decode(v)
	if err == nil {
		if err = dec.Decode(&json.RawMessage{}); err == nil {
			err = errors.New("more than one JSON value")
		} else if errors.Is(err, io.EOF) {
			err = nil
		}
	}
	if err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

// runEvents loads a run's full event history, or 404s.
// runView is the run's view, or a 404 written: the store's row when it
// keeps one, so a long run's log is not read and reduced on every request,
// else its log reduced.
func (s *Server) runView(w http.ResponseWriter, r *http.Request, id string) (run.View, bool) {
	if vl, ok := s.Store.(run.ViewLookup); ok {
		v, found, err := vl.RunView(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return run.View{}, false
		}
		if found {
			return v, true
		}
	}
	evs, ok := s.runEvents(w, r, id)
	if !ok {
		return run.View{}, false
	}
	return run.Reduce(evs), true
}

func (s *Server) runEvents(w http.ResponseWriter, r *http.Request, id string) ([]event.Event, bool) {
	evs, err := s.Store.Events(r.Context(), id, 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	if len(evs) == 0 {
		writeErr(w, http.StatusNotFound, "run "+id+" not found")
		return nil, false
	}
	return evs, true
}

// SSHAccess is what the API needs from the SSH door (internal/workspace/sshdoor).
type SSHAccess interface {
	Address() (host string, port int)
	Fingerprint() string
	HostPublicKey() string
	DropUser(userID string)
	// ServeConn runs one connection from the HTTPS tunnel, opened by who
	// for workspace, until it ends.
	ServeConn(nc net.Conn, workspace, who string)
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
