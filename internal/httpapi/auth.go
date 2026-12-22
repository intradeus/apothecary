package httpapi

// Who a request is, and what it may touch (TODO 25).
//
// Every route in the table says how it is reached: as a signed-in user (the
// default), with a run's own token (the in-workspace shim), or by anyone
// (sign-in itself). A user route also says what it does — an action of
// authz's vocabulary — and which resource its path names: a run, a
// project, a ticket. The guard asks the authorizer (internal/account/authz)
// and refuses, as a 404, a resource the caller may not even read, and as a
// 403 an action it may not take. Handlers never decide access themselves:
// it is one policy set, in one place, and a test asserts every route
// declares its access.
//
// A browser proves itself with a session cookie (EventSource and WebSocket
// cannot carry a header), a script with a personal bearer token. Cookie
// requests that change something must come from the UI's own origin; a
// bearer header cannot be sent cross-site, so those are trusted as is.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"apothecary/internal/account/auth"
	"apothecary/internal/account/authz"
	"apothecary/internal/engine"
	"apothecary/internal/platform/logs"
	"apothecary/internal/project/confstore"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
)

// Access is how a route is reached.
type Access int

const (
	// AccessUser needs a signed-in user: a session cookie or a personal
	// token. The zero value, so an undeclared route is a protected one.
	AccessUser Access = iota
	// AccessRunToken is the in-workspace shim's: the run's own bearer
	// token, scoped to that run.
	AccessRunToken
	// AccessPublic is reachable by anyone: the setup and sign-in flow.
	AccessPublic
	// AccessBrokerToken is omp's, in a run's workspace: the run's auth
	// broker token (Engine.BrokerToken), scoped to that run.
	AccessBrokerToken
)

// Scope is which resource a route's path names: what the authorizer decides on.
type Scope int

const (
	ScopeNone Scope = iota
	ScopeRun
	ScopeProject
	ScopeTicket
	ScopePing
	ScopeIntegration
	ScopeChannel
	ScopeAttachment
	ScopeSnapshot
	ScopeEnvCheck
	ScopeCredential
	ScopeSkill
	ScopeSkillset
	ScopeDashboard
	ScopeScorecard
	ScopeNotice
	ScopeAssistant
)

// sessionCookie is the browser session's cookie.
const sessionCookie = "apothecary_session"

// guard wraps a route's handler with its declared access: the principal
// (or 401), the same-origin check on cookie writes (or 403), and the
// route's action on the path's resource — 404 for a resource the principal
// may not read, 403 for an action it may not take.
func (s *Server) guard(rt Route) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if refuseBadText(w, r) {
			return
		}
		switch rt.Auth {
		case AccessPublic:
			if !s.sameOrigin(w, r) {
				return
			}
			rt.Handler(w, r)
			return
		case AccessRunToken:
			if !s.authPing(w, r, r.PathValue("id")) {
				return
			}
			rt.Handler(w, r)
			return
		case AccessBrokerToken:
			if !s.authBrokerToken(w, r, r.PathValue("id")) {
				return
			}
			rt.Handler(w, r)
			return
		}
		p, ok := s.principal(w, r)
		if !ok {
			return
		}
		// What a token did is on its record: its writes, and whatever it
		// was refused (recordCall decides once it is answered).
		if p.Token != nil {
			cw := &callWriter{ResponseWriter: w}
			w = cw
			defer s.recordCall(r, rt, p.Token.ID, cw)
		}
		if s.Authz == nil {
			writeErr(w, http.StatusServiceUnavailable, "authorization is not wired on this server")
			return
		}
		if p.ViaCookie() && !s.sameOrigin(w, r) {
			return
		}
		ctx := auth.WithPrincipal(r.Context(), p)
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("apothecary.user_id", p.User.ID))
		ctx = logs.With(ctx, logs.UserID, p.User.ID)
		var res *authz.Resource
		id := ""
		if rt.Scope != ScopeNone {
			id = r.PathValue("id")
			if rt.Scope == ScopePing {
				id = r.PathValue("pid")
			}
			var err error
			if res, err = s.resourceOf(ctx, rt.Scope, id); err != nil {
				writeErr(w, http.StatusNotFound, scopeName(rt.Scope)+" "+id+" not found")
				return
			}
		}
		d, err := s.Authz.Decide(ctx, p, rt.Action, res)
		switch {
		case err != nil:
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		case d.Outcome == authz.Hide:
			// Not theirs to see reads exactly like not there: the id itself
			// is not something to confirm.
			writeErr(w, http.StatusNotFound, scopeName(rt.Scope)+" "+id+" not found")
			return
		case d.Outcome == authz.Refuse:
			writeErr(w, http.StatusForbidden, refusal(d.Action))
			return
		}
		rt.Handler(w, r.WithContext(ctx))
	}
}

// writes reports a request that changes something: not a GET, and not a
// route whose action only reads (validating a flow). Judged by the request,
// not the route: an upgrade's route literal names no method.
func writes(r *http.Request, rt Route) bool {
	if r.Method == http.MethodGet {
		return false
	}
	_, verb, _ := strings.Cut(string(rt.Action), ":")
	return verb != "read"
}

// callWriter keeps the status a guarded handler answered, for the token's
// record.
type callWriter struct {
	http.ResponseWriter
	status int
}

func (c *callWriter) WriteHeader(code int) {
	if c.status == 0 {
		c.status = code
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *callWriter) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	return c.ResponseWriter.Write(b)
}

func (c *callWriter) Flush() {
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (c *callWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// Hijack hands the connection over (a tunnel): its status is 101.
func (c *callWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := c.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	if c.status == 0 {
		c.status = http.StatusSwitchingProtocols
	}
	return h.Hijack()
}

// recordCall keeps a token's call, after it was answered: a write, or a
// refusal. A read that was answered is not kept: an agent waiting on a run
// reads for hours, and its record would lose the writes it is there for.
func (s *Server) recordCall(r *http.Request, rt Route, tokenID string, cw *callWriter) {
	if s.Auth == nil {
		return
	}
	status := cw.status
	if status == 0 {
		status = http.StatusOK
	}
	if !writes(r, rt) && status < http.StatusBadRequest {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	err := s.Auth.RecordTokenCall(ctx, auth.TokenCall{TokenID: tokenID, At: time.Now(), Method: rt.Method,
		Route: rt.ID, Path: r.URL.Path, Tool: mcpToolOf(r.Context()), Status: status})
	if err != nil && s.Log != nil {
		s.Log.Warn("token call: not recorded", "token", tokenID, "route", rt.ID, "err", err)
	}
}

func (s *Server) listMyTokenCalls(w http.ResponseWriter, r *http.Request) {
	calls, err := s.Auth.TokenCalls(r.Context(), auth.UserID(r.Context()), r.PathValue("id"))
	if err != nil {
		authErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, calls)
}

// refusal is a 403's message: the action that was missing.
func refusal(a authz.Action) string {
	if a == authz.InstanceAdmin {
		return "this needs an instance admin (" + string(a) + ")"
	}
	return "this needs " + string(a)
}

// allowed is the in-handler check for a resource a request names in its
// BODY or that a handler acts on beyond its path (a flow copy's target, a
// member's role): the guard covers paths only. It answers like the guard
// — 404 for what the caller may not see, 403 for what it may not do — and
// reports whether to go on.
func (s *Server) allowed(w http.ResponseWriter, r *http.Request, act authz.Action, res *authz.Resource, what string) bool {
	p, _ := auth.PrincipalFrom(r.Context())
	d, err := s.Authz.Decide(r.Context(), p, act, res)
	switch {
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
		return false
	case d.Outcome == authz.Hide:
		writeErr(w, http.StatusNotFound, what+" not found")
		return false
	case d.Outcome == authz.Refuse:
		writeErr(w, http.StatusForbidden, refusal(d.Action))
		return false
	}
	return true
}

// mayShell reports whether p holds run:shell on a run: the app hand-off,
// which answers with its own page rather than the guard's errors.
func (s *Server) mayShell(ctx context.Context, p auth.Principal, runID string) bool {
	if s.Authz == nil {
		return false
	}
	res, err := s.resourceOf(ctx, ScopeRun, runID)
	if err != nil {
		return false
	}
	d, err := s.Authz.Decide(ctx, p, authz.RunShell, res)
	return err == nil && d.Allowed()
}

// visible is what the caller's lists of a kind may hold (authz.Visibility).
func (s *Server) visible(ctx context.Context, kind authz.Kind) (authz.Visibility, error) {
	p, _ := auth.PrincipalFrom(ctx)
	return s.Authz.Visibility(ctx, p, kind)
}

func scopeName(sc Scope) string {
	switch sc {
	case ScopeRun:
		return "run"
	case ScopeProject:
		return "project"
	case ScopeTicket:
		return "ticket"
	case ScopePing:
		return "ping"
	case ScopeIntegration:
		return "integration"
	case ScopeCredential:
		return "credential"
	case ScopeSkill:
		return "skill"
	case ScopeSkillset:
		return "skillset"
	case ScopeChannel:
		return "channel"
	case ScopeAttachment:
		return "attachment"
	case ScopeSnapshot:
		return "snapshot"
	case ScopeEnvCheck:
		return "envcheck"
	case ScopeDashboard:
		return "dashboard"
	case ScopeScorecard:
		return "scorecard"
	case ScopeNotice:
		return "notice"
	case ScopeAssistant:
		return "assistant session"
	}
	return "resource"
}

// principal authenticates the request: a personal bearer token, else the
// session cookie. 401 with a message when neither checks out; 403 for a
// disabled account.
func (s *Server) principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	if s.Auth == nil {
		writeErr(w, http.StatusServiceUnavailable, "authentication is not wired on this server")
		return auth.Principal{}, false
	}
	var p auth.Principal
	var err error
	if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		p, err = s.Auth.AuthenticateToken(r.Context(), strings.TrimSpace(bearer))
	} else if c, cerr := r.Cookie(sessionCookie); cerr == nil {
		p, err = s.Auth.AuthenticateSession(r.Context(), c.Value)
	} else {
		err = auth.ErrUnauthorized
	}
	switch {
	case errors.Is(err, auth.ErrDisabled):
		writeErr(w, http.StatusForbidden, "this account is disabled")
		return auth.Principal{}, false
	case errors.Is(err, auth.ErrUnauthorized):
		writeErr(w, http.StatusUnauthorized, "sign in to continue")
		return auth.Principal{}, false
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
		return auth.Principal{}, false
	}
	return p, true
}

// sameOrigin refuses a state-changing request a browser sent from another
// site. Sec-Fetch-Site is what current browsers say; an Origin header is the
// fallback; a request with neither is not a browser's cross-site one.
func (s *Server) sameOrigin(w http.ResponseWriter, r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		if site == "same-origin" || site == "none" {
			return true
		}
		writeErr(w, http.StatusForbidden, "cross-site request refused")
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		if u, err := url.Parse(origin); err != nil || !strings.EqualFold(u.Host, r.Host) {
			writeErr(w, http.StatusForbidden, "cross-site request refused")
			return false
		}
	}
	return true
}

// sameOriginUpgrade is the WebSocket flavour: a browser always sends Origin
// on an upgrade, and it must be this host.
func (s *Server) sameOriginUpgrade(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if u, err := url.Parse(origin); err != nil || !strings.EqualFold(u.Host, r.Host) {
		writeErr(w, http.StatusForbidden, "cross-site request refused")
		return false
	}
	return true
}

// scopeKind is the kind of resource a scope names.
func scopeKind(sc Scope) authz.Kind {
	switch sc {
	case ScopeRun, ScopePing, ScopeAttachment, ScopeSnapshot:
		return authz.KindRun
	case ScopeProject, ScopeEnvCheck:
		return authz.KindProject
	case ScopeTicket:
		return authz.KindTicket
	case ScopeIntegration:
		return authz.KindIntegration
	case ScopeCredential:
		return authz.KindCredential
	case ScopeChannel:
		return authz.KindChannel
	case ScopeSkill, ScopeSkillset:
		return authz.KindSkill
	case ScopeDashboard, ScopeScorecard:
		return authz.KindAnalytics
	case ScopeNotice:
		return authz.KindNotice
	case ScopeAssistant:
		return authz.KindAssistant
	}
	return ""
}

// resourceOf resolves the resource a path names: whose it is and the
// workshop it lives in. Everything hangs off a run, a project or a row with
// its own owner column. Anything it cannot resolve is an error, which the
// guard answers as not found: a missing kind fails closed.
func (s *Server) resourceOf(ctx context.Context, sc Scope, id string) (*authz.Resource, error) {
	owner, project, err := s.ownerOf(ctx, sc, id)
	if err != nil {
		return nil, err
	}
	return &authz.Resource{Kind: scopeKind(sc), ID: id, Owner: owner, ProjectID: project}, nil
}

// ownerOf is a resource's owner and its workshop ("" for personal rows).
func (s *Server) ownerOf(ctx context.Context, sc Scope, id string) (owner, project string, err error) {
	switch sc {
	case ScopeRun:
		return s.runOwner(ctx, id)
	case ScopeProject:
		owner, err := s.projectOwner(ctx, id)
		return owner, id, err
	case ScopeTicket:
		if s.Conf == nil {
			return "", "", errors.New("no config plane")
		}
		t, err := s.Conf.GetTicket(ctx, id)
		if err != nil {
			return "", "", err
		}
		project, err := s.ticketWorkshop(ctx, t)
		return t.UserID, project, err
	case ScopeIntegration:
		if s.Conf == nil {
			return "", "", errors.New("no config plane")
		}
		in, err := s.Conf.GetIntegration(ctx, id)
		return in.UserID, "", err
	case ScopeCredential:
		if s.Conf == nil {
			return "", "", errors.New("no config plane")
		}
		pc, err := s.Conf.GetCredential(ctx, id)
		return pc.UserID, "", err
	case ScopePing:
		if s.Pings != nil {
			if v, err := s.Pings.GetPing(ctx, id); err == nil {
				return s.runOwner(ctx, v.RunID)
			}
		}
		if p := s.Runs.GetPing(id); p != nil {
			return s.runOwner(ctx, p.RunID)
		}
		return "", "", errors.New("ping not found")
	case ScopeChannel:
		if e, ok := s.Registry.Get(id); ok {
			return e.UserID, "", nil
		}
		return "", "", errors.New("channel not found")
	case ScopeAttachment:
		if s.Attachments == nil {
			return "", "", errors.New("no file store")
		}
		a, err := s.Attachments.Get(ctx, id)
		if err != nil {
			return "", "", err
		}
		// An upload claimed by a run lives in the run's workshop; one claimed
		// by a ticket is the ticket's, whoever uploaded it (a collaborator
		// writing the owner's ticket); one that is neither (yet) is its
		// uploader's alone.
		if a.RunID != "" {
			if _, project, err := s.runOwner(ctx, a.RunID); err == nil {
				return a.UserID, project, nil
			}
		}
		if a.TicketID != "" {
			return s.ownerOf(ctx, ScopeTicket, a.TicketID)
		}
		return a.UserID, "", nil
	case ScopeSnapshot:
		if s.Snapshots == nil {
			return "", "", errors.New("no file store")
		}
		sn, err := s.Snapshots.Get(ctx, id)
		if err != nil {
			return "", "", err
		}
		return s.runOwner(ctx, sn.RunID)
	case ScopeEnvCheck:
		cr, ok := s.EnvCheck.Get(id)
		if !ok {
			return "", "", errors.New("envcheck not found")
		}
		owner, err := s.projectOwner(ctx, cr.ProjectID)
		return owner, cr.ProjectID, err
	case ScopeSkill:
		if s.Skills == nil {
			return "", "", errors.New("no skill library")
		}
		sk, err := s.Skills.GetSkill(ctx, id)
		return sk.UserID, "", err
	case ScopeSkillset:
		if s.Skills == nil {
			return "", "", errors.New("no skill library")
		}
		set, err := s.Skills.GetSkillset(ctx, id)
		return set.UserID, "", err
	case ScopeDashboard, ScopeScorecard:
		owner, err := s.analyticsOwner(ctx, sc, id)
		return owner, "", err
	case ScopeNotice:
		if s.Notices == nil {
			return "", "", errors.New("no notices")
		}
		n, err := s.Notices.Get(ctx, id)
		return n.UserID, "", err
	case ScopeAssistant:
		if s.Assistant == nil {
			return "", "", errors.New("no assistant")
		}
		v, ok, err := s.Assistant.Store.AssistantSession(ctx, id)
		if err == nil && !ok {
			err = errors.New("no such session")
		}
		return v.UserID, "", err
	}
	return "", "", fmt.Errorf("unknown scope %d", sc)
}

func (s *Server) projectOwner(ctx context.Context, id string) (string, error) {
	if s.Conf == nil {
		return "", errors.New("no config plane")
	}
	p, err := s.Conf.GetProject(ctx, id)
	if err != nil {
		return "", err
	}
	return p.UserID, nil
}

// ticketWorkshop is the workshop a ticket is reached through: an internal
// ticket's own, a record's first of its owner's workshops on its source —
// either while that workshop reads the ticket's source, and as the caller
// reaches it within a limited token's workshops: its owner through any,
// anyone else as a member. "" when none: the ticket is then its owner's
// alone (and, a workshop's kind in no workshop, no limited token's).
func (s *Server) ticketWorkshop(ctx context.Context, t confstore.Ticket) (string, error) {
	p, _ := auth.PrincipalFrom(ctx)
	projects, err := s.Conf.ListProjects(ctx, t.UserID)
	if err != nil {
		return "", err
	}
	for _, pr := range projects {
		if pr.TicketSourceID != t.SourceID || (t.Internal() && pr.ID != t.ProjectID) {
			continue
		}
		if p.Token != nil && p.Token.ProjectIDs != nil && !slices.Contains(p.Token.ProjectIDs, pr.ID) {
			continue
		}
		if t.UserID == p.User.ID {
			return pr.ID, nil
		}
		if _, role, err := s.Conf.ProjectAccess(ctx, pr.ID, p.User.ID); err == nil && role != "" {
			return pr.ID, nil
		}
	}
	return "", nil
}

// runOwner is a run's owner and workshop from the store's row when it keeps
// one, else from its reduced log.
func (s *Server) runOwner(ctx context.Context, id string) (string, string, error) {
	if vl, ok := s.Store.(run.ViewLookup); ok {
		v, found, err := vl.RunView(ctx, id)
		if err != nil {
			return "", "", err
		}
		if found {
			return v.UserID, v.ProjectID, nil
		}
	}
	evs, err := s.Store.Events(ctx, id, 0)
	if err != nil {
		return "", "", err
	}
	if len(evs) == 0 {
		return "", "", errors.New("run not found")
	}
	v := run.Reduce(evs)
	return v.UserID, v.ProjectID, nil
}

// projectIn is the in-handler check for a project named in a request
// BODY (a flow copy's target): act on that workshop, answered like the
// guard.
func (s *Server) projectIn(w http.ResponseWriter, r *http.Request, act authz.Action, projectID string) bool {
	if projectID == "" {
		writeErr(w, http.StatusBadRequest, "project_id is required")
		return false
	}
	owner, err := s.projectOwner(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "project "+projectID+" not found")
		return false
	}
	return s.allowed(w, r, act, &authz.Resource{Kind: authz.KindProject, ID: projectID, Owner: owner, ProjectID: projectID}, "project "+projectID)
}

// mayIn reports whether the caller holds act on a workshop, writing
// nothing: what a handler asks to shape a request rather than refuse it
// (a start's MaySecrets, a custom start's flow rule).
func (s *Server) mayIn(ctx context.Context, act authz.Action, projectID string) bool {
	if s.Authz == nil {
		return false
	}
	owner, err := s.projectOwner(ctx, projectID)
	if err != nil {
		return false
	}
	p, _ := auth.PrincipalFrom(ctx)
	d, err := s.Authz.Decide(ctx, p, act, &authz.Resource{Kind: authz.KindProject, ID: projectID, Owner: owner, ProjectID: projectID})
	return err == nil && d.Allowed()
}

// --- cookies --------------------------------------------------------------------

func (s *Server) setSession(w http.ResponseWriter, r *http.Request, value string) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: value, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r),
		MaxAge: int(s.Auth.SessionTTL / time.Second),
	})
}

func clearSession(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r), MaxAge: -1,
	})
}

// isHTTPS: the connection itself, or a reverse proxy in front saying so.
func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// --- login throttling -------------------------------------------------------------

// loginLimiter slows a password guesser: after a few failures for one
// account from one address, further attempts wait. In memory — a restart
// resets it, which is fine for what it defends against.
type loginLimiter struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

const (
	loginFailWindow = 15 * time.Minute
	loginFailMax    = 8
)

func (l *loginLimiter) key(r *http.Request, login string) string {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return host + "|" + strings.ToLower(strings.TrimSpace(login))
}

// blocked reports whether the account+address has failed too often lately.
func (l *loginLimiter) blocked(k string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fails == nil {
		l.fails = map[string][]time.Time{}
	}
	keep := l.fails[k][:0]
	for _, t := range l.fails[k] {
		if now.Sub(t) < loginFailWindow {
			keep = append(keep, t)
		}
	}
	l.fails[k] = keep
	return len(keep) >= loginFailMax
}

func (l *loginLimiter) failed(k string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fails == nil {
		l.fails = map[string][]time.Time{}
	}
	l.fails[k] = append(l.fails[k], now)
}

func (l *loginLimiter) reset(k string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, k)
}

// --- handlers: auth ---------------------------------------------------------------

func authErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, auth.ErrConflict), errors.Is(err, auth.ErrSetupDone):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, auth.ErrInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, auth.ErrUnauthorized):
		writeErr(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, auth.ErrDisabled):
		writeErr(w, http.StatusForbidden, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

// getAuthStatus is what the UI asks first: whether the instance still
// needs its first account, and how a person may sign in.
func (s *Server) getAuthStatus(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeErr(w, http.StatusServiceUnavailable, "authentication is not wired on this server")
		return
	}
	needsSetup, err := s.Auth.SetupRequired(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, AuthStatus{SetupRequired: needsSetup, Methods: s.Auth.Methods(), Version: s.Version})
}

// postSetup claims a fresh instance: the first account, signed in at once.
func (s *Server) postSetup(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeErr(w, http.StatusServiceUnavailable, "authentication is not wired on this server")
		return
	}
	var body SetupRequest
	if !readJSON(w, r, &body) {
		return
	}
	u, err := s.Auth.Setup(r.Context(), auth.NewUser{
		Handle: body.Handle, Email: body.Email, Name: body.Name, Password: body.Password,
	})
	if err != nil {
		authErr(w, err)
		return
	}
	s.signIn(w, r, u, http.StatusCreated)
}

// postLogin verifies a proof for an account and starts a browser session.
func (s *Server) postLogin(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeErr(w, http.StatusServiceUnavailable, "authentication is not wired on this server")
		return
	}
	var body LoginRequest
	if !readJSON(w, r, &body) {
		return
	}
	if body.Method == "" {
		body.Method = auth.KindPassword
	}
	k := s.logins.key(r, body.Login)
	now := time.Now()
	if s.logins.blocked(k, now) {
		writeErr(w, http.StatusTooManyRequests, "too many failed attempts; try again later")
		return
	}
	u, raw, err := s.Auth.SignIn(r.Context(), body.Method, body.Login, body.Proof, event.CleanText(r.UserAgent()))
	if err != nil {
		if errors.Is(err, auth.ErrUnauthorized) {
			s.logins.failed(k, now)
		}
		authErr(w, err)
		return
	}
	s.logins.reset(k)
	s.signedIn(w, r, u, raw, http.StatusOK)
}

// signIn starts a session for an account that needs no proof: it was just made.
func (s *Server) signIn(w http.ResponseWriter, r *http.Request, u auth.User, status int) {
	raw, _, err := s.Auth.NewSession(r.Context(), u.ID, event.CleanText(r.UserAgent()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.signedIn(w, r, u, raw, status)
}

func (s *Server) signedIn(w http.ResponseWriter, r *http.Request, u auth.User, raw string, status int) {
	s.setSession(w, r, raw)
	me, err := s.me(r.Context(), u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, status, me)
}

func (s *Server) postLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := s.Auth.Logout(r.Context(), c.Value); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	clearSession(w, r)
	w.WriteHeader(http.StatusNoContent)
}

// --- handlers: me -------------------------------------------------------------------

func (s *Server) me(ctx context.Context, u auth.User) (Me, error) {
	methods, err := s.Auth.ListMethods(ctx, u.ID)
	if err != nil {
		return Me{}, err
	}
	// One kind once, in the order first held: two passkeys are "passkey".
	kinds := make([]string, 0, len(methods))
	for _, m := range methods {
		if !slices.Contains(kinds, m.Kind) {
			kinds = append(kinds, m.Kind)
		}
	}
	return Me{User: u, Methods: kinds}, nil
}

func (s *Server) getMe(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFrom(r.Context())
	me, err := s.me(r.Context(), p.User)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, me)
}

func (s *Server) putMe(w http.ResponseWriter, r *http.Request) {
	var body ProfileRequest
	if !readJSON(w, r, &body) {
		return
	}
	u, err := s.Auth.UpdateProfile(r.Context(), auth.UserID(r.Context()),
		auth.Profile{Handle: body.Handle, Email: body.Email, Name: body.Name})
	if err != nil {
		authErr(w, err)
		return
	}
	me, err := s.me(r.Context(), u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, me)
}

func (s *Server) putMyPassword(w http.ResponseWriter, r *http.Request) {
	var body PasswordChangeRequest
	if !readJSON(w, r, &body) {
		return
	}
	if err := s.Auth.ChangePassword(r.Context(), auth.UserID(r.Context()), body.Current, body.Password); err != nil {
		authErr(w, err)
		return
	}
	// Every session went with the old password, this one included: start
	// a fresh one so the person is not signed out by their own change.
	p, _ := auth.PrincipalFrom(r.Context())
	if p.ViaCookie() {
		if raw, _, err := s.Auth.NewSession(r.Context(), p.User.ID, event.CleanText(r.UserAgent())); err == nil {
			s.setSession(w, r, raw)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listMyTokens(w http.ResponseWriter, r *http.Request) {
	ts, err := s.Auth.ListTokens(r.Context(), auth.UserID(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if ts == nil {
		ts = []auth.Token{}
	}
	writeJSON(w, http.StatusOK, ts)
}

func (s *Server) createMyToken(w http.ResponseWriter, r *http.Request) {
	var body TokenRequest
	if !readJSON(w, r, &body) {
		return
	}
	var expires *time.Time
	if body.ExpiresAt != nil {
		t := body.ExpiresAt.UTC()
		expires = &t
	}
	if body.FullAccess == (len(body.Actions) > 0) {
		writeErr(w, http.StatusBadRequest, "a token is either full_access or limited to a non-empty list of actions")
		return
	}
	var g auth.Grant
	if !body.FullAccess {
		g = auth.Grant{Actions: body.Actions, ProjectIDs: body.ProjectIDs}
	} else if len(body.ProjectIDs) > 0 {
		writeErr(w, http.StatusBadRequest, "only a limited token can be limited to workshops")
		return
	}
	secret, tok, err := s.Auth.NewToken(r.Context(), auth.UserID(r.Context()), body.Name, expires, g)
	if err != nil {
		authErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, TokenCreated{Token: tok, Secret: secret})
}

// listPermissions is the action vocabulary: what a limited token may be
// given, so the UI does not hard-code it.
func (s *Server) listPermissions(w http.ResponseWriter, r *http.Request) {
	all := authz.Actions()
	reads := mcpActions(true)
	out := make([]Permission, 0, len(all))
	for _, a := range all {
		out = append(out, Permission{Action: string(a.Action), Kind: string(a.Kind), Doc: a.Doc, Grantable: a.Grantable,
			Purposes: purposesOf(a.Action, reads)})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deleteMyToken(w http.ResponseWriter, r *http.Request) {
	if err := s.Auth.DeleteToken(r.Context(), auth.UserID(r.Context()), r.PathValue("id")); err != nil {
		authErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listMySSHKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.Auth.ListSSHKeys(r.Context(), auth.UserID(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if keys == nil {
		keys = []auth.SSHKey{}
	}
	writeJSON(w, http.StatusOK, keys)
}

func (s *Server) addMySSHKey(w http.ResponseWriter, r *http.Request) {
	var body SSHKeyRequest
	if !readJSON(w, r, &body) {
		return
	}
	k, err := s.Auth.AddSSHKey(r.Context(), auth.UserID(r.Context()), body.Name, body.PublicKey)
	if err != nil {
		authErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, k)
}

func (s *Server) deleteMySSHKey(w http.ResponseWriter, r *http.Request) {
	if err := s.Auth.DeleteSSHKey(r.Context(), auth.UserID(r.Context()), r.PathValue("id")); err != nil {
		authErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- handlers: users (admin) --------------------------------------------------------

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	us, err := s.Auth.ListUsers(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if us == nil {
		us = []auth.User{}
	}
	writeJSON(w, http.StatusOK, us)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var body UserCreateRequest
	if !readJSON(w, r, &body) {
		return
	}
	u, err := s.Auth.CreateUser(r.Context(), auth.NewUser{
		Handle: body.Handle, Email: body.Email, Name: body.Name, Password: body.Password, Role: auth.Role(body.Role),
	})
	if err != nil {
		authErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	var body UserUpdateRequest
	if !readJSON(w, r, &body) {
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	u, err := s.Auth.GetUser(ctx, id)
	if err != nil {
		authErr(w, err)
		return
	}
	if body.Handle != "" || body.Email != "" || body.Name != "" {
		if u, err = s.Auth.UpdateProfile(ctx, id, auth.Profile{Handle: body.Handle, Email: body.Email, Name: body.Name}); err != nil {
			authErr(w, err)
			return
		}
	}
	if body.Role != "" && auth.Role(body.Role) != u.Role {
		if u, err = s.Auth.SetRole(ctx, id, auth.Role(body.Role)); err != nil {
			authErr(w, err)
			return
		}
	}
	if body.Disabled != nil && *body.Disabled != u.Disabled() {
		if u, err = s.Auth.SetDisabled(ctx, id, *body.Disabled); err != nil {
			authErr(w, err)
			return
		}
		if *body.Disabled {
			s.standDown(ctx, id)
			if s.SSH != nil {
				s.SSH.DropUser(id)
			}
		}
	}
	writeJSON(w, http.StatusOK, u)
}

// standDown is what a disabled account stops doing: its active runs are
// aborted and its automations switched off. Its workspaces stay for the
// reaper, its history stays.
func (s *Server) standDown(ctx context.Context, userID string) {
	if views, err := s.runViews(ctx); err == nil {
		for _, v := range views {
			if v.UserID == userID && !v.State.Terminal() {
				if err := s.Runs.Abort(v.RunID, false); err != nil {
					s.Log.Warn("disable user: abort run", logs.UserID, userID, logs.RunID, v.RunID, "err", err)
				}
			}
		}
	}
	if s.Conf == nil {
		return
	}
	projects, err := s.Conf.ListProjects(ctx, userID)
	if err != nil {
		return
	}
	for _, p := range projects {
		autos, err := s.Conf.ListAutomations(ctx, p.ID)
		if err != nil {
			continue
		}
		for _, a := range autos {
			if !a.Enabled {
				continue
			}
			a.Enabled = false
			if _, err := s.Conf.UpdateAutomation(ctx, a.ID, a); err != nil {
				s.Log.Warn("disable user: automation", logs.UserID, userID, "automation", a.ID, "err", err)
			}
		}
	}
}

func (s *Server) resetUserPassword(w http.ResponseWriter, r *http.Request) {
	var body PasswordResetRequest
	if !readJSON(w, r, &body) {
		return
	}
	if err := s.Auth.SetPassword(r.Context(), r.PathValue("id"), body.Password); err != nil {
		authErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- handlers: limits ---------------------------------------------------------------

// LimitsSetting is where the instance's caps live (engine.StoredLimits).
type LimitsSetting interface {
	Limits(ctx context.Context) (engine.Limits, error)
	Set(ctx context.Context, l engine.Limits) error
}

// getLimits reports the instance's capacity caps (the capacity strip).
func (s *Server) getLimits(w http.ResponseWriter, r *http.Request) {
	l, err := s.currentLimits(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, LimitsInfo{MaxConcurrentRuns: l.MaxConcurrentRuns, MaxEnvironments: l.MaxEnvironments, Sandbox: l.Sandbox})
}

func (s *Server) currentLimits(ctx context.Context) (engine.Limits, error) {
	if s.Limits == nil {
		return engine.StaticSettings{}.Limits(ctx)
	}
	return s.Limits.Limits(ctx)
}

// setLimits changes them (admin). They apply to the next admission.
func (s *Server) setLimits(w http.ResponseWriter, r *http.Request) {
	if s.Limits == nil {
		writeErr(w, http.StatusServiceUnavailable, "limits are not configurable on this server")
		return
	}
	var in LimitsInfo
	if !readJSON(w, r, &in) {
		return
	}
	l := engine.Limits{MaxConcurrentRuns: in.MaxConcurrentRuns, MaxEnvironments: in.MaxEnvironments, Sandbox: in.Sandbox}
	if err := engine.ValidateLimits(l); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Limits.Set(r.Context(), l); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.getLimits(w, r)
}

// Compile-time anchor: ownership lookups read config-plane rows.
var _ = confstore.ErrNotFound

// authRoutes is the account surface — instance setup, signing in, one's own profile, tokens and SSH keys — and the capacity caps.
func (s *Server) authRoutes() []Route {
	return []Route{
		// Accounts (TODO 25): the one public surface is finding out whether the
		// instance is set up, setting it up, and signing in.
		{Method: "GET", Path: "/api/auth/status", ID: "getAuthStatus", Tag: tagAuth,
			Summary: "Whether the instance needs its first account, and how one may sign in",
			Handler: s.getAuthStatus, Returns: AuthStatus{}, Auth: AccessPublic},
		{Method: "POST", Path: "/api/auth/setup", ID: "setupInstance", Tag: tagAuth,
			Summary: "Claim a fresh instance: create its first account, an admin, and sign in",
			Doc:     "Only while no account exists (409 after).",
			Handler: s.postSetup, Body: SetupRequest{}, Returns: Me{}, Status: http.StatusCreated, Auth: AccessPublic},
		{Method: "POST", Path: "/api/auth/login", ID: "login", Tag: tagAuth,
			Summary: "Sign in and start a browser session",
			Doc:     "method is password unless the instance offers another; login is a handle or an email; proof the password. Repeated failures for one account from one address are throttled (429).",
			Handler: s.postLogin, Body: LoginRequest{}, Returns: Me{}, Auth: AccessPublic},
		{Method: "POST", Path: "/api/auth/logout", ID: "logout", Tag: tagAuth,
			Summary: "End the browser session",
			Handler: s.postLogout, Status: http.StatusNoContent, Action: authz.AccountRead},
		{Method: "GET", Path: "/api/me", ID: "getMe", Tag: tagAuth,
			Summary: "The signed-in user",
			Handler: s.getMe, Returns: Me{}, Action: authz.AccountRead},
		{Method: "PUT", Path: "/api/me", ID: "updateMe", Tag: tagAuth,
			Summary: "Change one's own handle, email or name",
			Handler: s.putMe, Body: ProfileRequest{}, Returns: Me{}, Action: authz.AccountManage},
		{Method: "PUT", Path: "/api/me/password", ID: "changeMyPassword", Tag: tagAuth,
			Summary: "Change one's own password",
			Doc:     "Every other session is signed out; this one continues.",
			Handler: s.putMyPassword, Body: PasswordChangeRequest{}, Status: http.StatusNoContent, Action: authz.AccountManage},
		{Method: "GET", Path: "/api/me/tokens", ID: "listMyTokens", Tag: tagAuth,
			Summary: "One's personal API tokens (never their secrets)",
			Handler: s.listMyTokens, Returns: []auth.Token{}, Action: authz.AccountRead},
		{Method: "POST", Path: "/api/me/tokens", ID: "createMyToken", Tag: tagAuth,
			Summary: "Mint a personal API token",
			Doc:     "The secret is in this response and nowhere else: it is stored hashed. Send it as a bearer token. A token is full_access (the account itself) or limited to actions (GET /api/permissions) and, optionally, to some workshops (project_ids); a limited token never does more than its account may at the time, and cannot hold account:manage.",
			Handler: s.createMyToken, Body: TokenRequest{}, Returns: TokenCreated{}, Status: http.StatusCreated, Action: authz.AccountManage},
		{Method: "GET", Path: "/api/permissions", ID: "listPermissions", Tag: tagAuth,
			Summary: "The actions a route or a limited token can name, and which a token may hold",
			Handler: s.listPermissions, Returns: []Permission{}, Action: authz.AccountRead},
		{Method: "GET", Path: "/api/me/tokens/{id}/calls", ID: "listMyTokenCalls", Tag: tagAuth,
			Summary: "What one of one's tokens did, newest first: its writes and its MCP tool calls, refused or done (its last 200)",
			Doc:     "The act itself names the token's person, as one made in a browser does; this names the token.",
			Handler: s.listMyTokenCalls, Returns: []auth.TokenCall{}, Action: authz.AccountRead},
		{Method: "DELETE", Path: "/api/me/tokens/{id}", ID: "deleteMyToken", Tag: tagAuth,
			Summary: "Revoke a personal API token",
			Handler: s.deleteMyToken, Status: http.StatusNoContent, Action: authz.AccountManage},
		{Method: "GET", Path: "/api/me/ssh-keys", ID: "listMySshKeys", Tag: tagAuth,
			Summary: "One's SSH public keys: what the SSH door lets into one's workspaces",
			Handler: s.listMySSHKeys, Returns: []auth.SSHKey{}, Action: authz.AccountRead},
		{Method: "POST", Path: "/api/me/ssh-keys", ID: "addMySshKey", Tag: tagAuth,
			Summary: "Register an SSH public key",
			Doc:     "The contents of a .pub file. A key registered on one account cannot be registered on another. Disabling the account keeps its keys and ends their sessions; re-enabling it restores access.",
			Handler: s.addMySSHKey, Body: SSHKeyRequest{}, Returns: auth.SSHKey{}, Status: http.StatusCreated, Action: authz.AccountManage},
		{Method: "DELETE", Path: "/api/me/ssh-keys/{id}", ID: "deleteMySshKey", Tag: tagAuth,
			Summary: "Remove an SSH public key",
			Handler: s.deleteMySSHKey, Status: http.StatusNoContent, Action: authz.AccountManage},
		{Method: "GET", Path: "/api/limits", ID: "getLimits", Tag: tagSystem,
			Summary: "The instance's capacity caps (-1: no cap)",
			Handler: s.getLimits, Returns: LimitsInfo{}, Action: authz.AccountRead},
		{Method: "PUT", Path: "/api/limits", ID: "setLimits", Tag: tagSystem,
			Summary: "Set the instance's capacity caps (admin; -1: no cap)",
			Handler: s.setLimits, Body: LimitsInfo{}, Returns: LimitsInfo{}, Action: authz.InstanceAdmin},
	}
}

// userRoutes is the admin's view of accounts.
func (s *Server) userRoutes() []Route {
	return []Route{
		{Method: "GET", Path: "/api/users", ID: "listUsers", Tag: tagUsers,
			Summary: "Every account",
			Handler: s.listUsers, Returns: []auth.User{}, Action: authz.InstanceAdmin},
		{Method: "POST", Path: "/api/users", ID: "createUser", Tag: tagUsers,
			Summary: "Create an account with a password",
			Handler: s.createUser, Body: UserCreateRequest{}, Returns: auth.User{}, Status: http.StatusCreated, Action: authz.InstanceAdmin},
		{Method: "PUT", Path: "/api/users/{id}", ID: "updateUser", Tag: tagUsers,
			Summary: "Change an account: its profile, its role (admin, member, guest), whether it is disabled",
			Doc:     "Disabling an account signs it out everywhere, revokes its tokens, aborts its active runs and switches its automations off; its history and workspaces stay.",
			Handler: s.updateUser, Body: UserUpdateRequest{}, Returns: auth.User{}, Action: authz.InstanceAdmin},
		{Method: "POST", Path: "/api/users/{id}/password", ID: "resetUserPassword", Tag: tagUsers,
			Summary: "Set an account's password",
			Doc:     "Signs the account out everywhere.",
			Handler: s.resetUserPassword, Body: PasswordResetRequest{}, Status: http.StatusNoContent, Action: authz.InstanceAdmin},
	}
}
