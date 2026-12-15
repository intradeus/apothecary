package engine

import (
	"context"
	"errors"
	"fmt"

	"apothecary/internal/flow"
	"apothecary/internal/platform/logs"
	"apothecary/internal/ports/envport"
	"apothecary/internal/project/resolution"
	"apothecary/internal/run"
	"apothecary/internal/run/event"
	"apothecary/internal/run/runcore"
	"apothecary/internal/workspace/bootstrap"
	"apothecary/internal/workspace/wsname"
)

// ErrRunActive refuses a workspace op while the run's loop is live (mid-stage
// or waiting-on-human). Rebuild in v1 requires an idle run: Pause → Rebuild →
// Play (rebuilding under the loop would race ensureEnv's un-gated reattach).
var ErrRunActive = errors.New("run is still active; pause or abort it first")

// RebuildEnv recreates a run's workspace container IN PLACE, keeping the run
// and its engine-side checkout (agent commits survive), then re-runs the
// idempotent bootstrap (a fresh container has no /apothecary state). Distinct
// from restart (a new run) and resume (re-enter a stalled stage). The op-gate
// serializes it against the reaper/reconciler/destroy; a live run refuses.
func (e *Engine) RebuildEnv(ctx context.Context, runID string, noCache bool) (err error) {
	// Fail-fast pre-checks BEFORE claiming the gate, so a refused call never
	// touches op-state. A live loop → refuse (see ErrRunActive).
	e.mu.Lock()
	_, active := e.handles[runID]
	e.mu.Unlock()
	if active {
		return fmt.Errorf("run %s: %w", runID, ErrRunActive)
	}
	v, err := e.runs.View(ctx, runID)
	if err != nil {
		return err
	}
	if v.EnvID == "" {
		return fmt.Errorf("run %s has no workspace to rebuild", runID)
	}
	if v.ProjectID == "" {
		return fmt.Errorf("run %s has no project (pre-v2); cannot rebuild", runID)
	}

	rel, err := e.envState.Begin(runID, "rebuilding")
	if err != nil {
		return err
	}
	defer func() { rel(err) }()

	res, err := e.resolveForRun(ctx, v)
	if err != nil {
		return err
	}
	defer res.Close()
	rebuilder, ok := res.Envp.(envport.WorkspaceRebuilder)
	if !ok {
		return fmt.Errorf("run %s: provisioner does not support rebuild", runID)
	}
	fl, err := e.RunFlow(ctx, v)
	if err != nil {
		return fmt.Errorf("run %s: load flow: %w", runID, err)
	}

	// The spec before the start: a refused one (a runtime no longer
	// approved) refuses the rebuild, never leaves it started and unfinished.
	spec, err := runEnvSpec(v, res, fl)
	if err != nil {
		return fmt.Errorf("run %s: %w", runID, err)
	}
	if err = e.AppendEvents(ctx, runID, &event.EnvRebuildStarted{EnvID: v.EnvID}); err != nil {
		return err
	}
	spec.NoCache = noCache
	// Egress policy is delivered to the per-project gateway by the provisioner's
	// Rebuild (from the EnvSpec egress fields) — nothing to prime here.

	id := envport.EnvID(v.EnvID)
	if rerr := rebuilder.Rebuild(ctx, spec); rerr != nil {
		err = fmt.Errorf("rebuild %s: %w", runID, rerr)
		return e.finishRebuild(ctx, runID, v.EnvID, err)
	}

	// A fresh container lost /apothecary/* (run.env, provider.env, agent
	// configs, git creds — they live in the container FS, not the bind mount).
	// Re-run the idempotent bootstrap: the surviving checkout means the clone
	// no-ops and agent commits are preserved.
	trees, terr := e.skillTrees(ctx, v.Skillsets)
	if terr != nil {
		err = fmt.Errorf("rebuild %s: skills: %w", runID, terr)
		return e.finishRebuild(ctx, runID, v.EnvID, err)
	}
	if berr := bootstrap.RunBootstrap(ctx, res.Envp, id, bootstrap.BootstrapSpec{
		RunID:         runID,
		Token:         e.RunToken(runID),
		EngineURL:     e.engineURLFor(res.Envp, id),
		RepoURL:       res.RepoRef.URL,
		SourceBranch:  bootstrap.SourceBranchOr(v.SourceBranch, res.RepoRef.DefaultBranch),
		Branch:        v.Branch,
		Fetch:         viewPrimaryFetch(v),
		ProviderEnv:   e.authSink.ProviderEnv(res, runID, e.engineURLFor(res.Envp, id)),
		GitUser:       res.GitUser,
		GitPass:       res.GitPass,
		GitName:       res.GitName,
		GitEmail:      res.GitEmail,
		SeedAuth:      res.SeedAuth,
		Prepare:       res.Prepare,
		Agents:        fl.WorkspaceAgents(),
		Timeout:       fl.Defaults.Timeout,
		Extras:        viewExtras(v),
		Skills:        trees,
		SkillPins:     v.Skillsets,
		InstallSkills: res.InstallSkills,
	}); berr != nil {
		err = fmt.Errorf("rebuild %s: bootstrap: %w", runID, berr)
		return e.finishRebuild(ctx, runID, v.EnvID, err)
	}
	if perr := probeEgress(ctx, res.Envp, id, res); perr != nil {
		err = fmt.Errorf("rebuild %s: %w", runID, perr)
		return e.finishRebuild(ctx, runID, v.EnvID, err)
	}

	// Re-deliver artifacts + re-expose ports into the fresh container, reusing
	// the run-loop helpers via a minimal exec (these append no events).
	x := &exec{e: e, rs: &runcore.State{RunID: runID, View: v, Flow: fl, EnvID: id}, res: res, ctx: ctx, bg: ctx}
	x.deliverRunAttachments()
	e.runPorts.ReopenAfterRebuild(ctx, runID, res.Envp, id, res.EditorSettings)

	// One targeted probe so the badge returns to live immediately instead of
	// waiting up to 30s for the next reconcile pass — and the "config changed"
	// hint goes with it: the container was just built from the current inputs.
	if st, serr := res.Envp.Status(ctx, id); serr == nil {
		e.envState.SetStatus(runID, st)
		e.envState.ClearDirty(runID)
	}
	return e.finishRebuild(ctx, runID, v.EnvID, nil)
}

// runEnvSpec is the spec ensureEnv builds (provision.go), from the run's
// view: what a rebuild and a wake provision again. The name derives from the
// branch STEM (BranchBase), not the suffixed branch, or the CLI doubles the
// run-id tail. The run's flow (nil: none) says whether it uses the caches
// (`cache:`), on a wake as at the start.
func runEnvSpec(v run.View, res *resolution.Resolution, fl *flow.Flow) (envport.EnvSpec, error) {
	nameBranch := v.BranchBase
	if nameBranch == "" {
		nameBranch = v.Branch
	}
	runtime, err := res.SandboxRuntime()
	if err != nil {
		return envport.EnvSpec{}, err
	}
	return envport.EnvSpec{
		Runtime:                runtime,
		Definition:             res.WorkspaceDefinition,
		Custom:                 res.WorkspaceCustom,
		RunID:                  v.RunID,
		RepoURL:                res.RepoRef.URL,
		Branch:                 v.Branch,
		SourceBranch:           bootstrap.SourceBranchOr(v.SourceBranch, res.RepoRef.DefaultBranch),
		Fetch:                  viewPrimaryFetch(v),
		DefaultBranch:          res.RepoRef.DefaultBranch,
		Name:                   wsname.For(nameBranch, v.RunID),
		Project:                res.ProjectID,
		ProjectName:            res.ProjectName,
		EgressDomains:          res.EgressDomains,
		EgressMode:             res.EgressMode,
		EgressDenylist:         res.EgressDenylist,
		EgressBlocked:          res.EgressBlocked,
		EgressAllowedCIDRs:     res.EgressAllowedCIDRs,
		EgressAllowedPorts:     res.EgressAllowedPorts,
		EgressAllowedEndpoints: res.EgressAllowedEndpoints,
		Docker:                 res.WorkspaceDocker,
		Caches:                 res.WorkspaceCaches,
		CachesOff:              fl != nil && !fl.Cache,
		Size:                   res.WorkspaceSize,
		SizeCap:                res.WorkspaceSizeCap,
		CPUReservation:         res.WorkspaceCPUReservation,
		GitUser:                res.GitUser,
		GitPass:                res.GitPass,
	}, nil
}

// finishRebuild emits the terminal rebuild event and returns opErr (which the
// deferred release reads to set/clear the op badge). A completed event bumps
// UpdatedAt, resetting the reaper window (see run.Apply).
func (e *Engine) finishRebuild(ctx context.Context, runID, envID string, opErr error) error {
	if opErr != nil {
		if aerr := e.AppendEvents(ctx, runID, &event.EnvRebuildFailed{EnvID: envID, Error: opErr.Error()}); aerr != nil {
			e.log.Warn("record env_rebuild_failed", logs.RunID, runID, "err", aerr)
		}
		return opErr
	}
	return e.AppendEvents(ctx, runID, &event.EnvRebuildCompleted{EnvID: envID})
}

// viewExtras is a run's extra checkouts as the view records them.
func viewExtras(v run.View) []bootstrap.ExtraCheckout {
	var out []bootstrap.ExtraCheckout
	for _, co := range v.Checkouts {
		if co.Primary {
			continue
		}
		out = append(out, bootstrap.ExtraCheckout{Name: co.Name, Dir: co.Dir, URL: co.URL, Branch: co.Branch, Source: co.Source, Fetch: co.Fetch})
	}
	return out
}

// viewPrimaryFetch is the primary checkout's fetch ref as the view records
// it: the head of the merge request the run was created on, or "". A
// rebuild that lost its checkout (reaped) clones again and must land on the
// same head the first one did (exec.primaryFetch, the live run's twin).
func viewPrimaryFetch(v run.View) string {
	for _, co := range v.Checkouts {
		if co.Primary {
			return co.Fetch
		}
	}
	return ""
}
