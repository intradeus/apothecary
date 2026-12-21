package httpapi

// The guard covers ids in a PATH. These are ids in a BODY: the same rule, one
// person's rows are nobody else's to reach, checked where the body is read.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"apothecary/internal/engine"
	"apothecary/internal/project/confstore"
	"apothecary/internal/project/confstore/conftest"
	"apothecary/internal/skills/skillstore"
)

// makeProject builds a project with its own integrations for whoever hdr
// signs in, over the API, its tickets running a configuration of the
// built-in builder by default.
func (x *confEnv) makeProject(t *testing.T, name string, hdr map[string]string) string {
	t.Helper()
	mk := func(port string) string {
		res, data := x.do(t, "POST", "/api/integrations", map[string]any{"port": port, "kind": "fake", "name": name + "-" + port}, hdr)
		if res.StatusCode != http.StatusCreated {
			t.Fatalf("integration %s = %d %s", port, res.StatusCode, data)
		}
		return decode[integrationJSON](t, data).ID
	}
	res, data := x.do(t, "POST", "/api/projects", projectBody{
		Name: name, RepoAccountID: mk("repository"), HarnessIDs: []string{mk("harness")},
		Repo:     confstore.RepoConfig{URL: "https://git.local/" + name + ".git", Locator: "1", DefaultBranch: "main"},
		Commands: map[string]string{"verify": "true"},
	}, hdr)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("project = %d %s", res.StatusCode, data)
	}
	id := decode[confstore.Project](t, data).ID
	c := decode[confstore.ConfigurationView](t, x.expect(t, "configuration", hdr, "POST", "/api/projects/"+id+"/configurations",
		ConfigurationRequest{Name: "builder", FlowName: "builder", Params: builderParams()}, http.StatusCreated))
	x.expect(t, "default", hdr, "PUT", "/api/projects/"+id+"/configuration-defaults",
		ConfigurationDefaultRequest{Kind: "ticket", ConfigurationID: c.ID}, http.StatusOK)
	return id
}

// A project cannot be built on someone else's integrations: those are their
// credentials.
func TestProjectCannotBorrowAnIntegration(t *testing.T) {
	x := newConfEnv(t)
	bob := x.addUser(t, "bob", false)
	project := x.makeProject(t, "mine", nil)
	p, err := x.conf.GetProject(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(port string) string {
		_, data := x.do(t, "POST", "/api/integrations", map[string]any{"port": port, "kind": "fake", "name": "b-" + port}, bob)
		return decode[integrationJSON](t, data).ID
	}
	repo, harness := mk("repository"), mk("harness")
	// A provisioner of one's own is made by the engine only (the API takes
	// the instance's), so the one bob may not borrow is planted.
	mine, err := x.conf.CreateIntegration(t.Context(), confstore.Integration{UserID: p.UserID, Port: confstore.PortProvisioner, Kind: "fake", Name: "mine"})
	if err != nil {
		t.Fatal(err)
	}
	prov := p.ProvisionerID // the instance's: everyone builds on it
	for name, body := range map[string]projectBody{
		"repo_account_id": {RepoAccountID: p.RepoAccountID, ProvisionerID: prov, HarnessIDs: []string{harness}},
		"provisioner_id":  {RepoAccountID: repo, ProvisionerID: mine.ID, HarnessIDs: []string{harness}},
		"harness_ids":     {RepoAccountID: repo, ProvisionerID: prov, HarnessIDs: p.HarnessIDs},
	} {
		body.Name = "bobs"
		body.Repo = confstore.RepoConfig{URL: "https://git.local/b.git", Locator: "1"}
		res, data := x.do(t, "POST", "/api/projects", body, bob)
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), name) {
			t.Errorf("project on someone's %s = %d %s, want 400", name, res.StatusCode, data)
		}
	}
	// An edit is held to the same rule as a create.
	bobs := x.makeProject(t, "bobs", bob)
	res, data := x.do(t, "PUT", "/api/projects/"+bobs, projectBody{
		Name: "bobs", RepoAccountID: p.RepoAccountID, ProvisionerID: prov, HarnessIDs: []string{harness},
		Repo: confstore.RepoConfig{URL: "https://git.local/b.git", Locator: "1"},
	}, bob)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("edit onto someone's integration = %d %s, want 400", res.StatusCode, data)
	}
}

// Nor can a harness integration point at someone else's provider credential.
func TestIntegrationCannotBorrowACredential(t *testing.T) {
	x := newConfEnv(t)
	bob := x.addUser(t, "bob", false)
	res, data := x.do(t, "POST", "/api/credentials", map[string]any{"provider": "openrouter", "key": "sk-or-x"}, nil)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("credential = %d %s", res.StatusCode, data)
	}
	cred := decode[confstore.ProviderCredential](t, data).ID
	res, data = x.do(t, "POST", "/api/integrations", map[string]any{
		"port": "harness", "kind": "fake", "name": "h", "config": map[string]any{confstore.ConfigCredentialIDs: []string{cred}},
	}, bob)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "not found") {
		t.Errorf("harness on someone's credential = %d %s, want 400", res.StatusCode, data)
	}
	// Nor by editing one that was created clean.
	res, data = x.do(t, "POST", "/api/integrations", map[string]any{"port": "harness", "kind": "fake", "name": "h"}, bob)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("clean harness = %d %s", res.StatusCode, data)
	}
	id := decode[integrationJSON](t, data).ID
	res, data = x.do(t, "PUT", "/api/integrations/"+id, map[string]any{"name": "h", "config": map[string]any{confstore.ConfigCredentialIDs: []string{cred}}}, bob)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("edit onto someone's credential = %d %s, want 400", res.StatusCode, data)
	}
}

// A run installs its owner's skillsets, never one named by id from someone
// else's library — nor does a configuration: its sets are its workshop
// owner's.
func TestRunCannotInstallSomeoneElsesSkillset(t *testing.T) {
	skl := newTestSkills(t, nil)
	x := newConfEnvWith(t, skl.deps)
	x.srv.Skills = skl.lib
	x.conf.Skillsets = skl.lib.SkillsetOwner
	x.reserve(t)
	bob := x.addUser(t, "bob", false)
	res, data := x.do(t, "POST", "/api/skills", skillBody("pdf", "Reads PDFs."), nil)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("skill = %d %s", res.StatusCode, data)
	}
	res, data = x.do(t, "POST", "/api/skillsets", SkillsetRequest{Name: "Mine", SkillIDs: []string{decode[skillstore.Skill](t, data).ID}}, nil)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("set = %d %s", res.StatusCode, data)
	}
	set := decode[skillstore.Skillset](t, data)
	project := x.makeProject(t, "bobs", bob)
	res, data = x.do(t, "POST", "/api/projects/"+project+"/tickets", map[string]any{"title": "t"}, bob)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("ticket = %d %s", res.StatusCode, data)
	}
	ticket := decode[TicketDetail](t, data).Key
	res, data = x.do(t, "POST", ticketPath(project, ticket)+"/runs", map[string]any{"skillsets": []map[string]any{{"id": set.ID}}}, bob)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("run with someone's skillset = %d %s, want 400", res.StatusCode, data)
	}
	// A configuration of bob's workshop cannot list it either.
	res, data = x.do(t, "POST", "/api/projects/"+project+"/configurations", ConfigurationRequest{Name: "borrowed", FlowName: "builder", Params: builderParams(), Skillsets: []string{set.ID}}, bob)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "not the workshop owner's") {
		t.Errorf("configuration with someone's skillset = %d %s, want 400", res.StatusCode, data)
	}
	// Nor do bob's workshop's sheet reads show it: they are the owner's.
	if data := x.expect(t, "bob", bob, "GET", "/api/projects/"+project+"/skillsets", nil, http.StatusOK); strings.Contains(string(data), set.ID) {
		t.Errorf("bob's workshop lists someone's skillset: %s", data)
	}
}

// A tracker integration is a person's credentials: a workshop reads only
// its owner's.
func TestWorkshopCannotBorrowATracker(t *testing.T) {
	x := newConfEnv(t)
	bob := x.addUser(t, "bob", false)
	project := x.makeProject(t, "bobs", bob)
	res, data := x.do(t, "POST", "/api/integrations", map[string]any{"port": "ticketsource", "kind": "fake", "name": "mine"}, nil)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("tracker = %d %s", res.StatusCode, data)
	}
	tracker := decode[integrationJSON](t, data).ID

	_, data = x.do(t, "GET", "/api/projects/"+project, nil, bob)
	full := decode[map[string]any](t, data)
	full["ticket_source_id"] = tracker
	res, data = x.do(t, "PUT", "/api/projects/"+project, full, bob)
	if res.StatusCode != http.StatusBadRequest && res.StatusCode != http.StatusNotFound {
		t.Errorf("a workshop on someone's tracker = %d %s, want it refused", res.StatusCode, data)
	}
	// DEV-1 is an issue the fake tracker really holds.
	res, data = x.do(t, "GET", ticketPath(project, "DEV-1"), nil, bob)
	if res.StatusCode != http.StatusNotFound || strings.Contains(string(data), "Farewell") {
		t.Errorf("the tracker's issue reached another user: %d %s", res.StatusCode, data)
	}
}

// An automation pins a ticket only of its owner's, and an internal one only
// of its own workshop's.
func TestAutomationCannotPinSomeoneElsesTicket(t *testing.T) {
	x := newConfEnv(t)
	bob := x.addUser(t, "bob", false)
	project := x.makeProject(t, "bobs", bob)
	minePrj := x.makeProject(t, "mine", nil)
	mine := x.newTicketOn(t, minePrj, "mine", "")
	cfg := decode[[]confstore.ConfigurationView](t, x.expect(t, "bob", bob, "GET", "/api/projects/"+project+"/configurations", nil, http.StatusOK))[0].ID
	res, data := x.do(t, "POST", "/api/projects/"+project+"/automations", map[string]any{
		"name": "steal", "kind": "cron", "schedule": "0 * * * *", "ticket_id": mine, "configuration_id": cfg,
	}, bob)
	if res.StatusCode != http.StatusBadRequest && res.StatusCode != http.StatusNotFound {
		t.Errorf("automation on someone's ticket = %d %s, want it refused", res.StatusCode, data)
	}

	sibling := x.makeProject(t, "sibling", nil)
	sibCfg := decode[[]confstore.ConfigurationView](t, x.expect(t, "me", nil, "GET", "/api/projects/"+sibling+"/configurations", nil, http.StatusOK))[0].ID
	res, data = x.do(t, "POST", "/api/projects/"+sibling+"/automations", map[string]any{
		"name": "borrow", "kind": "cron", "schedule": "0 * * * *", "ticket_id": mine, "configuration_id": sibCfg,
	}, nil)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "belongs to another workshop") {
		t.Errorf("automation on a sibling workshop's ticket = %d %s, want 400", res.StatusCode, data)
	}
}

// A ticket is read and written only through its owner's workshops.
func TestTicketOfSomeoneElsesTracker(t *testing.T) {
	x := newConfEnv(t)
	bob := x.addUser(t, "bob", false)
	mine := x.makeProject(t, "mine", nil)
	theirs := x.makeProject(t, "theirs", bob)
	res, data := x.do(t, "POST", "/api/projects/"+theirs+"/tickets", map[string]any{"title": "t"}, bob)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("ticket = %d %s", res.StatusCode, data)
	}
	ticket := decode[TicketDetail](t, data).Key

	for _, c := range []struct{ method, path string }{
		{"GET", ticketPath(mine, ticket)},
		{"PUT", ticketPath(mine, ticket)},
		{"POST", ticketPath(mine, ticket) + "/runs"},
		{"POST", ticketPath(mine, ticket) + "/status"},
		{"GET", ticketPath(mine, ticket) + "/comments"},
		{"GET", ticketPath(theirs, ticket)},
		{"GET", "/api/tickets/" + ticket},
	} {
		res, data := x.do(t, c.method, c.path, map[string]any{"title": "mine now", "status": "Done"}, nil)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s = %d %s, want 404", c.method, c.path, res.StatusCode, data)
		}
	}
	if got, err := x.conf.GetTicket(t.Context(), ticket); err != nil || got.UserID != "bob" || got.Title != "t" {
		t.Errorf("ticket after the attempts = %+v, %v", got, err)
	}
	if _, data := x.do(t, "GET", "/api/projects/"+mine+"/tickets", nil, nil); strings.Contains(string(data), ticket) {
		t.Errorf("the ticket landed in my list: %s", data)
	}
}

// Two workshops on one internal tracker do not share its tickets: an edit
// through the other is not found, and one through the ticket's own never
// changes who owns it or where it belongs.
func TestTicketEditKeepsItsOwner(t *testing.T) {
	x := newConfEnv(t)
	first, second := x.makeProject(t, "first", nil), x.makeProject(t, "second", nil)
	ticket := x.newTicketOn(t, first, "t", "")
	if res, data := x.do(t, "PUT", ticketPath(second, ticket), map[string]any{"title": "renamed"}, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("edit through the other workshop = %d %s, want 404", res.StatusCode, data)
	}
	res, data := x.do(t, "PUT", ticketPath(first, ticket), map[string]any{"title": "renamed"}, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("edit = %d %s", res.StatusCode, data)
	}
	if got := decode[TicketDetail](t, data); got.TicketID != ticket || got.Title != "renamed" {
		t.Errorf("edited = %+v", got)
	}
	if got, err := x.conf.GetTicket(t.Context(), ticket); err != nil || got.UserID != testUser || got.ProjectID != first {
		t.Errorf("owner and workshop = %+v, %v", got, err)
	}
}

// An upload is its uploader's until they attach it. "A claim of someone
// else's attachment is a silent no-op" says the store; the owner of the claim
// is what must make it so, or a known id copies a stranger's file into one's
// own workspace.
func TestAttachmentCannotBeClaimedByAnotherUser(t *testing.T) {
	files := newTestFiles(t, 1<<20, []string{"text/*"})
	x := newEnvWith(t, engine.Config{}, files.deps)
	files.serve(x)
	bob := x.addUser(t, "bob", false)
	conftest.SeedProject(t, x.srv.Conf, confstore.Project{ID: "prj-bob", UserID: "bob", Name: "bobs"})
	mine, err := files.att.Save(context.Background(), testUser, "secret.txt", "text/plain", strings.NewReader("my secret"))
	if err != nil {
		t.Fatal(err)
	}

	res, data := x.do(t, "POST", "/api/projects/prj-bob/tickets", map[string]any{"title": "t", "attachment_ids": []string{mine.ID}}, bob)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("ticket = %d %s", res.StatusCode, data)
	}
	if got := decode[TicketDetail](t, data); len(got.AttachmentIDs) != 0 {
		t.Errorf("bob's ticket claimed my upload: %+v", got.AttachmentIDs)
	}
	if a, err := files.att.Get(context.Background(), mine.ID); err != nil || !a.Unclaimed() {
		t.Errorf("my upload after the attempt = %+v, %v", a, err)
	}
}

// A body's list of ids, whatever else it is, is JSON of the right shape.
func TestBodyIDsMustBeStrings(t *testing.T) {
	x := newEnv(t, engine.Config{})
	res, body := x.bare(t, "POST", "/api/projects/"+testProject+"/tickets", `{"title":"t","attachment_ids":[1]}`,
		map[string]string{"Authorization": "Bearer " + x.token})
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid JSON") {
		t.Errorf("non-string ids = %d %s", res.StatusCode, body)
	}
	var e map[string]string
	if err := json.Unmarshal([]byte(body), &e); err != nil || e["error"] == "" {
		t.Errorf("error body = %s", body)
	}
}
