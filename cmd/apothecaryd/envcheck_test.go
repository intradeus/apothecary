package main

import (
	"context"
	"strings"
	"testing"

	"apothecary/internal/platform/secrets"
	"apothecary/internal/project/confstore"
)

// The CLI's check probes a configuration's flow as its runs resolve it: the
// configuration's values over the flow's defaults. One left with a parameter
// unbound probes no flow, and says why.
func TestCLIConfiguredFlowResolvesTheConfiguration(t *testing.T) {
	key, err := secrets.ParseKey(secrets.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	conf := confstore.New(confstore.NewMem(), key)
	conf.KindValid = registry(true, nil).Valid
	ctx := context.Background()
	if _, err := conf.EnsureProvisioner(ctx, "fake", "dev-workspaces"); err != nil {
		t.Fatal(err)
	}
	if err := seedDevProject(ctx, conf); err != nil {
		t.Fatal(err)
	}
	p, err := conf.GetProjectByName(ctx, "", "dev")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conf.CreateConfiguration(ctx, confstore.Configuration{
		ProjectID: p.ID, Name: "other", FlowName: "dev", Params: map[string]string{"model": "fake/other"},
	}); err != nil {
		t.Fatal(err)
	}
	// The dev flow loses its model's default: "other" still binds one, the
	// seeded "dev" (the ticket default) no longer does.
	edited := strings.Replace(devFlowYAML, "parameters: { harness: fake, model: fake/model }", "parameters: { harness: fake }", 1)
	if edited == devFlowYAML {
		t.Fatal("the dev flow's parameters moved; update this test")
	}
	if _, err := conf.SaveFlow(ctx, "", "dev", edited, nil); err != nil {
		t.Fatal(err)
	}

	agents, stages, noFlow, err := cliConfiguredFlow(ctx, conf, p.ID, "other")
	if err != nil || noFlow != "" || len(agents) == 0 {
		t.Fatalf("other: %d agents, noFlow %q, %v", len(agents), noFlow, err)
	}
	agentStages := 0
	for _, s := range stages {
		if s.Agent == "" {
			continue
		}
		agentStages++
		if s.Model != "fake/other" || s.Harness != "fake" {
			t.Errorf("stage %s runs %s on %s, want fake/other on fake", s.ID, s.Model, s.Harness)
		}
	}
	if agentStages == 0 {
		t.Error("no agent stage probed")
	}

	agents, stages, noFlow, err = cliConfiguredFlow(ctx, conf, p.ID, "")
	if err != nil || agents != nil || stages != nil || !strings.Contains(noFlow, "configuration dev") || !strings.Contains(noFlow, `"model" has no value`) {
		t.Errorf("unbound default: %d agents, %d stages, noFlow %q, %v", len(agents), len(stages), noFlow, err)
	}
}
