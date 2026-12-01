package main

// The build cache's front door. Every run of the project reaches the gateway's
// own address, so before this a run could push to the build cache at any
// time, the agent in it included, and the next run's build imported what it
// pushed (BuildKit trusts a cache record by its key, never by what the layer
// holds). Now the registry child listens on loopback, and :5001 is this
// proxy: anyone who reaches it may read; only a run holding a write window
// (Routes.Write, opened by the engine for a clean run while it provisions)
// may write. The run is named by its source address, which WireGuard binds
// to the peer's key (attributeIP), so nothing in the sandbox holds a secret.
//
// A push is several requests (blob uploads, then the manifest), each judged
// on arrival: a window that closes mid-push refuses the rest. The manifest,
// the one write that makes the push visible, is judged again at its commit:
// it is read whole first (a manifest is small), and only a run whose window
// is still open then has it forwarded. The blobs that landed without one are
// unreferenced and harmless.

import (
	"bytes"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

const (
	// buildCachePort is where runs reach the build cache (the engine's
	// egressgw.BuildCachePort).
	buildCachePort = "5001"
	// buildCacheUpstream is the registry child's loopback address.
	buildCacheUpstream = "127.0.0.1:5011"
	// manifestMaxBytes bounds a manifest read before it is judged: the
	// registry's own limit for one.
	manifestMaxBytes = 4 << 20
)

// buildCacheHandler fronts the registry at upstream: reads pass, writes pass
// only for a run that may write (mayWrite).
func (g *gateway) buildCacheHandler(upstream *url.URL) http.Handler {
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	// The registry builds the Location of an upload from the request's Host:
	// the outgoing request keeps the client's (the Director leaves req.Host
	// alone), so the client's next request comes back here, not to loopback.
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		// The child restarting (a wipe, a crash): a miss for buildkit, and the
		// build carries on (--cache-to ignore-error, a best-effort push).
		slog.Warn("buildcache: registry unreachable", "err", err)
		registryError(w, http.StatusBadGateway, "UNAVAILABLE", "the build cache is restarting")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			proxy.ServeHTTP(w, r)
			return
		}
		run := g.attributeIP(remoteIP(r))
		if !g.mayWrite(run) {
			buildCacheDenied(w, r, run)
			return
		}
		if r.Method == http.MethodPut && isManifest(r.URL.Path) {
			body, err := io.ReadAll(io.LimitReader(r.Body, manifestMaxBytes+1))
			if err != nil {
				registryError(w, http.StatusBadRequest, "MANIFEST_INVALID", "the manifest did not arrive whole")
				return
			}
			if len(body) > manifestMaxBytes {
				registryError(w, http.StatusRequestEntityTooLarge, "SIZE_INVALID", "a manifest is at most 4 MiB")
				return
			}
			// The commit: a window that closed while the manifest arrived
			// refuses it.
			if !g.mayWrite(run) {
				buildCacheDenied(w, r, run)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
		}
		proxy.ServeHTTP(w, r)
	})
}

// buildCacheDenied refuses a write from run, which holds no write window.
func buildCacheDenied(w http.ResponseWriter, r *http.Request, run string) {
	slog.Info("buildcache: write refused", "run_id", run, "method", r.Method, "path", r.URL.Path)
	registryError(w, http.StatusForbidden, "DENIED",
		"only a run on a fresh checkout of the default branch writes the build cache, while it provisions")
}

// isManifest reports a registry API path naming a manifest:
// /v2/<repository>/manifests/<reference>.
func isManifest(p string) bool {
	i := strings.LastIndex(p, "/manifests/")
	return strings.HasPrefix(p, "/v2/") && i > len("/v2") && !strings.Contains(p[i+len("/manifests/"):], "/")
}

// registryError answers in the registry API's error shape, so a docker or
// buildkit client prints the message.
func registryError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"errors":[{"code":"` + code + `","message":"` + msg + `"}]}` + "\n"))
}

// remoteIP is the request's source address; nil when it cannot be read.
func remoteIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return net.ParseIP(host)
}

// serveBuildCache serves the build cache's front door on :5001 until the
// listener fails. Blob uploads and downloads run long, so only the header
// read is bounded.
func (g *gateway) serveBuildCache() {
	srv := &http.Server{
		Addr:              ":" + buildCachePort,
		Handler:           g.buildCacheHandler(&url.URL{Scheme: "http", Host: buildCacheUpstream}),
		ReadHeaderTimeout: 30 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil {
		slog.Error("gateway: build cache front", "err", err)
	}
}

// The build cache's cap. A run's push adds only the layers that changed, but
// nothing ever deleted one: on the live instance a project's store had
// grown to 61.5 GB. The registry's own garbage-collect cannot help:
// distribution 2.8.3's --delete-untagged deletes the children of a tagged
// image index, which is what every push from the sandbox's daemon is (its
// manifest and attestation), so the image the next build reads from goes
// too. So past its share of the gateway's volume the store is emptied, and
// the next clean run fills it again.

// buildCacheCheckEvery is how often the store's size is checked.
var buildCacheCheckEvery = 10 * time.Minute

// capBuildCache empties the build cache when it holds more than maxPercent
// of a volume of total bytes, and reports whether it did. No cap
// (maxPercent <= 0) or no known volume (total <= 0): never.
func (g *gateway) capBuildCache(total int64, maxPercent int) bool {
	if maxPercent <= 0 || total <= 0 || g.buildCacheDir == "" {
		return false
	}
	size, limit := dirSize(g.buildCacheDir), total/100*int64(maxPercent)
	if size <= limit {
		return false
	}
	if err := g.wipeBuildCache(); err != nil {
		slog.Warn("buildcache: emptying it past its cap failed", "bytes", size, "cap", limit, "err", err)
		return false
	}
	slog.Info("buildcache: past its share of the volume, emptied; the next clean run fills it again",
		"bytes", size, "cap", limit, "percent", maxPercent)
	return true
}

// watchBuildCacheCap checks the store's size against its cap at start and
// then every buildCacheCheckEvery, forever; run it in a goroutine.
func (g *gateway) watchBuildCacheCap(maxPercent int) {
	for {
		g.capBuildCache(volumeBytes(g.buildCacheDir), maxPercent)
		time.Sleep(buildCacheCheckEvery)
	}
}
