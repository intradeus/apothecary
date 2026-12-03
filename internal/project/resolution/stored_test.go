package resolution

import (
	"strings"
	"testing"

	"apothecary/internal/flow"
)

// What a configuration's save and run creation both hold a flow to: the
// workshop's stored commands, harness kinds and secrets.
func TestStoredRefs(t *testing.T) {
	const doc = `name: stored
version: 5
parameters: { harness: fake, model: fake/model }
mcp_servers:
  - name: db
    command: [dbmcp]
    env: { DSN: "pg://u:${secrets.db_pass}@db/app" }
agents:
  - { name: querier, prompt: Query., mcp: [db] }
main:
  - { id: query, type: agent, harness: $harness, model: $model, agent: querier }
  - { id: test, type: command, run_ref: verify, on_success: done }
`
	fl, err := flow.Parse("stored.yaml", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	fl, err = fl.Resolve(map[string]string{"harness": "fake", "model": "fake/model"})
	if err != nil {
		t.Fatal(err)
	}
	ok := Stored{Commands: map[string]string{"verify": "make test"}, HarnessKinds: []string{"fake"}, Secrets: []string{"db_pass"}}
	if err := StoredRefs(ok, fl); err != nil {
		t.Fatalf("all there: %v", err)
	}
	for _, c := range []struct {
		name string
		st   Stored
		want string
	}{
		{"no command", Stored{HarnessKinds: ok.HarnessKinds, Secrets: ok.Secrets}, `run_ref "verify"`},
		{"another harness", Stored{Commands: ok.Commands, HarnessKinds: []string{"other"}, Secrets: ok.Secrets}, `pins harness "fake"`},
		{"no secret", Stored{Commands: ok.Commands, HarnessKinds: ok.HarnessKinds}, `secret "db_pass"`},
	} {
		if err := StoredRefs(c.st, fl); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}
