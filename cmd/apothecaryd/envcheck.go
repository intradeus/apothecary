package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/oklog/ulid/v2"

	"apothecary/internal/adapters/pgstore"
	"apothecary/internal/flow"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/platform/config"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/integrations"
	"apothecary/internal/workspace/envcheck"
)

// cmdEnvcheck drives the §9 compliance gate from the CLI — the same
// envcheck.Run the API uses, printing steps as they complete. The
// check list is derived from the project's resolved configuration.
func cmdEnvcheck(args []string) error {
	fs := flag.NewFlagSet("envcheck", flag.ExitOnError)
	projectRef := fs.String("project", "", "project name or id")
	configRef := fs.String("configuration", "", "configuration name or id whose models and harnesses to check (default: the ticket default)")
	keep := fs.Bool("keep", false, "keep the workspace for inspection")
	_ = fs.Parse(args)
	if *projectRef == "" {
		return fmt.Errorf("usage: apothecaryd envcheck -project <name|id> [-configuration <name|id>] [-keep]")
	}

	boot, err := config.FromEnv()
	if err != nil {
		return err
	}
	key, err := boot.Key()
	if err != nil {
		return err
	}
	ctx := context.Background()
	store, err := pgstore.Open(ctx, boot.PostgresDSN)
	if err != nil {
		return err
	}
	defer store.Close()

	reg := registry(false, boot)
	conf := confstore.New(store, key)
	conf.KindValid = reg.Valid
	// The admin's custom model providers, before anything resolves a
	// credential or a harness against the provider registry.
	if err := conf.LoadCustomProviders(ctx); err != nil {
		return fmt.Errorf("custom model providers: %w", err)
	}

	project, err := conf.GetProjectByName(ctx, "", *projectRef)
	if err != nil {
		if project, err = conf.GetProject(ctx, *projectRef); err != nil {
			return fmt.Errorf("project %q not found (by name or id)", *projectRef)
		}
	}

	enginePort := 8080
	if _, p, err := splitHostPort(boot.Listen); err == nil {
		fmt.Sscanf(p, "%d", &enginePort)
	}
	resolver := integrations.New(conf, reg, boot.RunsDir, enginePort, boot.WorkspaceDocker)
	defer resolver.Close()
	res, err := resolver.Resolve(ctx, project.ID)
	if err != nil {
		return fmt.Errorf("resolve project %s: %w", project.Name, err)
	}

	// Tunnel probe target: the running engine if the port is taken, else a
	// local 204 listener (standalone runs).
	if stop, err := startProbeListener(enginePort); err == nil {
		defer stop()
	} else {
		fmt.Printf("note  port %d busy (engine running?) — testing the tunnel against it\n", enginePort)
	}

	agents, stages, noFlow, err := cliConfiguredFlow(ctx, conf, project.ID, *configRef)
	if err != nil {
		return err
	}
	runID := "envck" + strings.ToLower(ulid.Make().String()[16:])
	fmt.Printf("envcheck project %s, run id %s\n", project.Name, runID)
	if noFlow != "" {
		fmt.Printf("skip  %-28s %s — the model and harness steps are skipped\n", "configuration", noFlow)
	}
	failed := envcheck.Run(ctx, res, runID,
		envcheck.Options{EngineURL: engineURL(boot.Listen), Keep: *keep, Agents: agents, Stages: stages, NoFlow: noFlow},
		func(s envcheck.CheckStep) {
			mark := map[string]string{"pass": "ok  ", "fail": "FAIL", "skip": "skip"}[s.Status]
			fmt.Printf("%s  %-28s %s\n", mark, s.ID, s.Detail)
		})
	if failed > 0 {
		return fmt.Errorf("envcheck: %d check(s) failed", failed)
	}
	fmt.Println("envcheck: all checks passed")
	return nil
}

// cliConfiguredFlow is the flow whose agents and stages the check probes,
// as the API's check picks it: the configuration ref names (by name or id),
// else the ticket default for any type, else the first default — resolved
// with the configuration's values, as its runs are. With none, or one that
// does not resolve (its flow gone, broken or left with a parameter unbound),
// the check still probes the environment, and noFlow says why the model and
// harness steps skip; a ref naming no configuration is an error.
func cliConfiguredFlow(ctx context.Context, conf *confstore.Service, projectID, ref string) (agents []*agentspec.Spec, stages []flow.Stage, noFlow string, err error) {
	var c confstore.Configuration
	switch {
	case ref != "":
		all, err := conf.ListConfigurations(ctx, projectID)
		if err != nil {
			return nil, nil, "", err
		}
		i := slices.IndexFunc(all, func(v confstore.ConfigurationView) bool { return v.ID == ref || v.Name == ref })
		if i < 0 {
			return nil, nil, "", fmt.Errorf("configuration %q not found in the project (by name or id)", ref)
		}
		c = all[i].Configuration
	default:
		def, ok, err := conf.DefaultConfiguration(ctx, projectID, "ticket", "")
		if err != nil {
			return nil, nil, "", err
		}
		if !ok {
			defs, err := conf.ListConfigurationDefaults(ctx, projectID)
			if err != nil {
				return nil, nil, "", err
			}
			if len(defs) == 0 {
				return nil, nil, "no default configuration, and -configuration names none", nil
			}
			if def, err = conf.RunConfiguration(ctx, projectID, defs[0].ConfigurationID); err != nil {
				return nil, nil, "", err
			}
		}
		c = def
	}
	fl, err := conf.ParsedFlow(ctx, projectID, c.FlowName)
	if err != nil {
		return nil, nil, fmt.Sprintf("configuration %s: flow %q: %v", c.Name, c.FlowName, err), nil
	}
	// The configuration's values over the flow's defaults; one for a
	// parameter the flow no longer declares is dropped, as a start drops it.
	values := map[string]string{}
	for k, v := range c.Params {
		if fl.Param(k) != nil {
			values[k] = v
		}
	}
	bound, err := fl.Resolve(values)
	if err == nil {
		err = flow.UnboundError(bound.Unbound())
	}
	if err != nil {
		return nil, nil, fmt.Sprintf("configuration %s: flow %q: %v", c.Name, c.FlowName, err), nil
	}
	fmt.Printf("configuration %s (flow %s)\n", c.Name, c.FlowName)
	return bound.WorkspaceAgents(), bound.Stages, "", nil
}

// startProbeListener serves 204s on the host loopback for the tunnel check.
func startProbeListener(port int) (func(), error) {
	srv := &http.Server{
		Addr:    fmt.Sprintf("127.0.0.1:%d", port),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }),
	}
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return nil, err
	}
	go func() { _ = srv.Serve(ln) }()
	return func() { _ = srv.Close() }, nil
}
