package pgstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"apothecary/internal/account/auth"
	"apothecary/internal/adapters/pgstore/pgtest"
	"apothecary/internal/engine/ask"
	"apothecary/internal/platform/filestore"
	"apothecary/internal/project/confstore"
	"apothecary/internal/run/event"
)

func openDSN(t *testing.T, dsn string) *Store {
	t.Helper()
	s, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// openSrc is openDSN applying src's migrations.
func openSrc(t *testing.T, dsn string, src fs.FS) *Store {
	t.Helper()
	s, err := openWith(context.Background(), dsn, src)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// withMigrations is the shipped migrations plus extra (file name → SQL): what
// a later release ships.
func withMigrations(t *testing.T, extra map[string]string) fs.FS {
	t.Helper()
	src := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := fs.ReadFile(migrationsFS, "migrations/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		src["migrations/"+e.Name()] = &fstest.MapFile{Data: data}
	}
	for name, sql := range extra {
		src["migrations/"+name] = &fstest.MapFile{Data: []byte(sql)}
	}
	return src
}

func ledger(t *testing.T, s *Store) []int {
	t.Helper()
	applied, err := s.appliedMigrations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for v := range applied {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// shipped is the versions this binary ships, in order.
func shipped(t *testing.T) []int {
	t.Helper()
	migs, err := migrations(migrationsFS)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, m := range migs {
		out = append(out, m.version)
	}
	return out
}

func TestMigrateFreshAndIdempotent(t *testing.T) {
	dsn := pgtest.Empty(t)
	s := openDSN(t, dsn)
	want := shipped(t)
	if want[0] != 1 {
		t.Fatalf("shipped = %v, want the init first", want)
	}
	if got := ledger(t, s); !slices.Equal(got, want) {
		t.Fatalf("ledger = %v, want every shipped migration %v", got, want)
	}
	s.Close()
	if got := ledger(t, openDSN(t, dsn)); !slices.Equal(got, want) {
		t.Fatalf("ledger after reopen = %v, want %v", got, want)
	}
}

// A database the development chain built holds versions past the init that
// this binary does not ship: it is refused, never run against.
func TestMigrateRefusesUnknownVersion(t *testing.T) {
	dsn := pgtest.Empty(t)
	s := openDSN(t, dsn)
	if _, err := s.pool.Exec(context.Background(),
		`INSERT INTO schema_migrations (version) VALUES (999)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(context.Background(), dsn); err == nil || !strings.Contains(err.Error(), "migration 999") {
		t.Fatalf("Open = %v, want refusal naming migration 999", err)
	}
}

// A later release's migration applies once, on top of what shipped.
func TestMigrateAppliesALaterMigrationOnce(t *testing.T) {
	dsn := pgtest.Empty(t)
	openDSN(t, dsn).Close()
	have := shipped(t)
	next := have[len(have)-1] + 1
	src := withMigrations(t, map[string]string{fmt.Sprintf("%04d_widgets.sql", next): `CREATE TABLE widgets (id int);`})
	want := append(slices.Clone(have), next)
	s := openSrc(t, dsn, src)
	if got := ledger(t, s); !slices.Equal(got, want) {
		t.Fatalf("ledger = %v, want %v", got, want)
	}
	s.Close()
	if got := ledger(t, openSrc(t, dsn, src)); !slices.Equal(got, want) {
		t.Fatalf("ledger after reopen = %v", got)
	}
}

// The committed migrations.sum is what makes two branches that each add a
// migration conflict in git; one that fell behind the directory protects
// nothing. Regenerate with `task migrations:sum`.
func TestCommittedMigrationsSumIsCurrent(t *testing.T) {
	have, err := os.ReadFile(filepath.Join("migrations", "migrations.sum"))
	if err != nil {
		t.Fatalf("%v — run `task migrations:sum`", err)
	}
	want, err := MigrationsSum()
	if err != nil {
		t.Fatal(err)
	}
	if string(have) != string(want) {
		t.Error("migrations/migrations.sum is out of date with the migrations — run `task migrations:sum`")
	}
}

// The total line is the one every change to the migrations rewrites: adding
// one, renaming or renumbering it, editing it. Two branches doing any of
// these both change that line, which is the conflict.
func TestMigrationsSumTotalChangesWithEveryMigration(t *testing.T) {
	total := func(src fs.FS) string {
		t.Helper()
		sum, err := migrationsSum(src)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(sum)) {
			if strings.HasPrefix(line, "total ") {
				return line
			}
		}
		t.Fatalf("no total line in %s", sum)
		return ""
	}
	base := total(withMigrations(t, nil))
	seen := map[string]string{base: "the shipped migrations"}
	for what, extra := range map[string]map[string]string{
		"one added":            {"0099_widgets.sql": "CREATE TABLE widgets (id int);"},
		"another added":        {"0099_gadgets.sql": "CREATE TABLE gadgets (id int);"},
		"one renumbered":       {"0100_widgets.sql": "CREATE TABLE widgets (id int);"},
		"one edited":           {"0099_widgets.sql": "CREATE TABLE widgets (id bigint);"},
		"a shipped one edited": {"0001_init.sql": "-- squashed again"},
	} {
		got := total(withMigrations(t, extra))
		if prev, dup := seen[got]; dup {
			t.Errorf("%s has the same total as %s", what, prev)
		}
		seen[got] = what
	}
	if _, err := migrationsSum(fstest.MapFS{"migrations/widgets.sql": {}}); err == nil {
		t.Error("an unnumbered migration summed")
	}
}

// A database that applied a migration under one number refuses a binary that
// ships another file under it: the branch-renumbering case, where the
// database would otherwise skip the new file and run its own migration again.
func TestMigrateRefusesARenumberedMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	openSrc(t, dsn, withMigrations(t, map[string]string{"0099_widgets.sql": `CREATE TABLE widgets (id int);`})).Close()
	renumbered := withMigrations(t, map[string]string{
		"0099_gadgets.sql": `CREATE TABLE gadgets (id int);`,
		"0100_widgets.sql": `CREATE TABLE widgets (id int);`,
	})
	_, err := openWith(ctx, dsn, renumbered)
	if err == nil || !strings.Contains(err.Error(), "applied 0099_widgets.sql as migration 99, where this apothecaryd ships 0099_gadgets.sql") {
		t.Fatalf("Open = %v, want a refusal naming both files", err)
	}
	var gadgets *string
	if err := openRaw(t, dsn).QueryRow(ctx, `SELECT to_regclass('gadgets')::text`).Scan(&gadgets); err != nil || gadgets != nil {
		t.Errorf("a refused database ran a pending migration: %v, %v", gadgets, err)
	}
}

// An applied migration whose file changed afterwards is refused: the edit
// never reached this database, so its schema is not the one the code expects.
func TestMigrateRefusesAnEditedMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	openSrc(t, dsn, withMigrations(t, map[string]string{"0099_widgets.sql": `CREATE TABLE widgets (id int);`})).Close()
	_, err := openWith(context.Background(), dsn, withMigrations(t, map[string]string{"0099_widgets.sql": `CREATE TABLE widgets (id bigint);`}))
	if err == nil || !strings.Contains(err.Error(), "migration 0099_widgets.sql changed after this database applied it") {
		t.Fatalf("Open = %v, want a refusal naming the edited file", err)
	}
}

// A ledger from before names and checksums were kept takes the shipped
// files' at the next boot, and is held to them from then on.
func TestMigrateAdoptsALedgerWithoutChecksums(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	openDSN(t, dsn).Close()
	if _, err := openRaw(t, dsn).Exec(ctx, `ALTER TABLE schema_migrations DROP COLUMN name, DROP COLUMN checksum`); err != nil {
		t.Fatal(err)
	}
	s := openDSN(t, dsn)
	var name, sum string
	if err := s.pool.QueryRow(ctx, `SELECT name, checksum FROM schema_migrations WHERE version = 1`).Scan(&name, &sum); err != nil {
		t.Fatal(err)
	}
	initSQL, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	if name != "0001_init.sql" || sum != checksum(initSQL) {
		t.Errorf("adopted = %s %s", name, sum)
	}
	var unnamed int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE name IS NULL OR checksum IS NULL`).Scan(&unnamed); err != nil || unnamed != 0 {
		t.Errorf("rows left without a name or checksum = %d, %v", unnamed, err)
	}
	s.Close()
	if _, err := openWith(ctx, dsn, withMigrations(t, map[string]string{"0001_init.sql": `-- squashed again`})); err == nil || !strings.Contains(err.Error(), "0001_init.sql changed") {
		t.Fatalf("Open = %v, want the adopted checksum held", err)
	}
}

// 0002_token_idle: a token without an inactivity window is stored as NULL,
// what every token made before the column has (the round trip itself is the
// auth contract's).
func TestTokenIdleSecondsColumn(t *testing.T) {
	s := openDSN(t, pgtest.Empty(t))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := s.CreateUser(ctx, auth.User{ID: "u1", Handle: "u1", Email: "u1@x", Name: "u1", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateToken(ctx, auth.Token{ID: "t1", UserID: "u1", Name: "ui", Hash: "h1", Prefix: "apo_1", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	var null bool
	if err := s.pool.QueryRow(ctx, `SELECT idle_seconds IS NULL FROM api_tokens WHERE id='t1'`).Scan(&null); err != nil || !null {
		t.Errorf("no window stored as NULL = %v, %v", null, err)
	}
}

// upTo is the shipped migrations up to version last: what an older release
// shipped.
func upTo(t *testing.T, last int) fs.FS {
	t.Helper()
	src := fstest.MapFS{}
	migs, err := migrations(migrationsFS)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migs {
		if m.version > last {
			continue
		}
		data, err := fs.ReadFile(migrationsFS, "migrations/"+m.name)
		if err != nil {
			t.Fatal(err)
		}
		src["migrations/"+m.name] = &fstest.MapFile{Data: data}
	}
	return src
}

// 0003_ask_threads: what a run's Ask pane held before becomes its first
// thread — a run with a thread row and messages, one with messages only (a
// first answer that failed before its thread was saved), one with a thread
// and no messages — and every message names it, its seq untouched.
func TestAskThreadsMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 2))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO ask_threads (run_id, session_id, model, updated_at) VALUES
		  ('ra', 's1', 'fake/one', '2026-01-03T00:00:00Z'),
		  ('rc', '', 'fake/three', '2026-03-03T00:00:00Z');
		INSERT INTO ask_messages (run_id, seq, id, role, text, at) VALUES
		  ('ra', 1, 'a1', 'question', 'why?', '2026-01-01T10:05:00Z'),
		  ('ra', 2, 'a2', 'answer', 'because', '2026-01-01T10:00:00Z'),
		  ('rb', 1, 'b1', 'question', 'how?', '2026-02-01T00:00:00Z'),
		  ('rb', 2, 'b2', 'answer', '', '2026-02-02T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	day := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		run, session, model string
		created, updated    time.Time
		msgs                []string
	}{
		{"ra", "s1", "fake/one", day("2026-01-01T10:00:00Z"), day("2026-01-03T00:00:00Z"), []string{"a1", "a2"}},
		{"rb", "", "", day("2026-02-01T00:00:00Z"), day("2026-02-02T00:00:00Z"), []string{"b1", "b2"}},
		{"rc", "", "fake/three", day("2026-03-03T00:00:00Z"), day("2026-03-03T00:00:00Z"), nil},
	} {
		ths, err := s.AskThreads(ctx, c.run)
		if err != nil || len(ths) != 1 {
			t.Fatalf("%s threads = %+v, %v", c.run, ths, err)
		}
		th := ths[0]
		if th.ID == "" || th.SessionID != c.session || th.Model != c.model || !th.CreatedAt.Equal(c.created) || !th.UpdatedAt.Equal(c.updated) {
			t.Errorf("%s thread = %+v", c.run, th)
		}
		msgs, err := s.AskMessages(ctx, c.run, 0)
		if err != nil || len(msgs) != len(c.msgs) {
			t.Fatalf("%s messages = %+v, %v", c.run, msgs, err)
		}
		for i, m := range msgs {
			if m.ID != c.msgs[i] || m.Seq != int64(i+1) || m.ThreadID != th.ID {
				t.Errorf("%s message %d = %+v", c.run, i, m)
			}
		}
	}
	// The run's next thread and message sit beside the migrated ones.
	if err := s.SaveAskThread(ctx, ask.Thread{RunID: "ra", ID: "next"}); err != nil {
		t.Fatal(err)
	}
	if m, err := s.AppendAskMessage(ctx, ask.Message{RunID: "ra", ThreadID: "next", Role: ask.RoleQuestion}); err != nil || m.Seq != 3 {
		t.Errorf("next message = %+v, %v", m, err)
	}
	if ths, err := s.AskThreads(ctx, "ra"); err != nil || len(ths) != 2 || ths[1].ID != "next" {
		t.Errorf("threads = %+v, %v", ths, err)
	}
}

// 0006_live_tickets: each workshop gets one ticket source — the single
// remote tracker its tickets and tracker_query automations name, else the
// owner's internal tracker (made, with its stock lists, when missing) — and
// the mirror goes: a tracker_query automation polling another tracker is
// disabled saying why, so is a cron automation pinned to a ticket of another
// source than its workshop's, sourceless tickets become the internal
// tracker's, remote records get a remote id unique per source (placeholders
// for an empty one and for later duplicates), and remote statuses, flow
// steps and remote comments are dropped.
func TestLiveTicketsMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 5))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO integrations (id, port, kind, name, created_at, updated_at, user_id) VALUES
		  ('repo1', 'repository', 'github', 'gh', now(), now(), 'u1'),
		  ('jira1', 'ticketsource', 'jira', 'Apothecary tickets', now(), now(), 'u1'),
		  ('gh1', 'ticketsource', 'github_issues', 'GH issues', now(), now(), 'u1'),
		  ('repo2', 'repository', 'github', 'gh', now(), now(), 'u2'),
		  ('internal-u2', 'ticketsource', 'internal', 'Apothecary tickets', now(), now(), 'u2');
		INSERT INTO tracker_statuses (id, integration_id, remote_id, name, remote_category, position, is_done, flow_step) VALUES
		  ('js1', 'jira1', '10', 'Open', 'new', 0, false, 'todo'),
		  ('internal-u2-todo', 'internal-u2', 'internal-u2-todo', 'To do', 'new', 0, false, 'todo');
		INSERT INTO projects (id, name, repo_account_id, provisioner_id, repo, default_flow, created_at, updated_at, user_id) VALUES
		  ('p-single', 'single', 'repo1', 'repo1', '{}', 'builder', now(), now(), 'u1'),
		  ('p-two', 'two', 'repo1', 'repo1', '{}', 'builder', now(), now(), 'u1'),
		  ('p-none', 'none', 'repo1', 'repo1', '{}', 'builder', now(), now(), 'u1'),
		  ('p-u2', 'theirs', 'repo2', 'repo2', '{}', 'builder', now(), now(), 'u2');
		INSERT INTO tickets (id, project_id, title, source_id, source_kind, source_key, created_at, updated_at, user_id, remote_id, status_id, sync_state) VALUES
		  ('t1', 'p-single', 'synced', 'jira1', 'jira', 'J-1', '2026-01-01T00:00:00Z', now(), 'u1', '100', 'js1', 'ok'),
		  ('t2', 'p-two', 'same issue, moved', 'jira1', 'jira', 'K-1', '2026-01-02T00:00:00Z', now(), 'u1', '100', NULL, 'ok'),
		  ('t3', 'p-two', 'never synced', 'gh1', 'github_issues', '#3', '2026-01-03T00:00:00Z', now(), 'u1', '', NULL, ''),
		  ('t4', 'p-none', 'hand-written', '', '', '', '2026-01-04T00:00:00Z', now(), 'u1', '', NULL, ''),
		  ('t5', 'p-none', 'merge request', '', '', 'https://x.local/mr/1', '2026-01-05T00:00:00Z', now(), 'u1', '', NULL, ''),
		  ('t6', 'p-u2', 'theirs', '', '', '', '2026-01-06T00:00:00Z', now(), 'u2', '', 'internal-u2-todo', ''),
		  ('t8', 'p-none', 'hand-written too', '', '', '', '2026-01-08T00:00:00Z', now(), 'u1', '', NULL, '');
		INSERT INTO ticket_comments (id, ticket_id, remote_id, body_md, created_at, updated_at, origin) VALUES
		  ('c1', 't1', 'r1', 'mirrored', now(), now(), 'remote'),
		  ('c2', 't1', '', 'posted by a run', now(), now(), 'apothecary'),
		  ('c3', 't4', '', 'typed', now(), now(), 'user'),
		  ('c4', 't4', 'r9', 'stray', now(), now(), 'remote');
		INSERT INTO automations (id, project_id, name, kind, source_id, query, schedule, ticket_id, flow, created_at, updated_at) VALUES
		  ('a1', 'p-single', 'poll', 'tracker_query', 'jira1', 'q', '', '', 'builder', now(), now()),
		  ('a2', 'p-two', 'poll', 'tracker_query', 'gh1', 'q', '', '', 'builder', now(), now()),
		  ('a3', 'p-two', 'nightly', 'cron', '', '', '0 3 * * *', '', 'builder', now(), now()),
		  ('a4', 'p-single', 'pinned elsewhere', 'cron', '', '', '0 3 * * *', 't4', 'builder', now(), now()),
		  ('a5', 'p-single', 'pinned here', 'cron', '', '', '0 3 * * *', 't1', 'builder', now(), now()),
		  ('a6', 'p-two', 'pinned, ambiguous', 'cron', '', '', '0 3 * * *', 't3', 'builder', now(), now())`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	// u1 had no internal tracker, and called the Jira one by its name.
	in, err := s.GetIntegration(ctx, "internal-u1")
	if err != nil || in.Kind != "internal" || in.Port != confstore.PortTicketSource || in.UserID != "u1" || in.Name != "Apothecary tickets (built in)" {
		t.Fatalf("u1's internal tracker = %+v, %v", in, err)
	}
	sts, _ := s.ListTrackerStatuses(ctx, "internal-u1")
	var names []string
	for _, st := range sts {
		names = append(names, st.Name)
		if st.RemoteID != st.ID || st.IsDone != (st.Name == "Done") {
			t.Errorf("seeded status = %+v", st)
		}
	}
	if !slices.Equal(names, []string{"To do", "In progress", "In review", "Done", "Blocked"}) || sts[0].ID != "internal-u1-todo" {
		t.Errorf("seeded statuses = %+v", sts)
	}
	if tys, _ := s.ListTrackerTypes(ctx, "internal-u1"); len(tys) != 6 || tys[0].ID != "internal-u1-feat" || tys[0].Name != "Feature" {
		t.Errorf("seeded types = %+v", tys)
	}
	// u2's tracker was there: kept as it was.
	if sts, _ := s.ListTrackerStatuses(ctx, "internal-u2"); len(sts) != 1 {
		t.Errorf("u2's statuses = %+v", sts)
	}
	if all, _ := s.ListIntegrations(ctx, "u2"); len(all) != 2 {
		t.Errorf("u2 got a second internal tracker: %+v", all)
	}

	for project, want := range map[string]string{
		"p-single": "jira1",       // one remote tracker, named by its tickets and its automation
		"p-two":    "internal-u1", // two: ambiguous
		"p-none":   "internal-u1", // none
		"p-u2":     "internal-u2",
	} {
		if p, err := s.GetProject(ctx, project); err != nil || p.TicketSourceID != want {
			t.Errorf("%s source = %q, %v; want %s", project, p.TicketSourceID, err, want)
		}
	}

	// 0022 later switches every automation off until it names a
	// configuration: what 0006 kept reads back with no error.
	if a, err := s.GetAutomation(ctx, "a1"); err != nil || a.LastError != "" {
		t.Errorf("automation on its workshop's source = %+v, %v", a, err)
	}
	if a, err := s.GetAutomation(ctx, "a2"); err != nil || a.Enabled ||
		!strings.Contains(a.LastError, "GH issues") || !strings.Contains(a.LastError, "Apothecary tickets (built in)") {
		t.Errorf("automation polling another tracker = %+v, %v", a, err)
	}
	if a, err := s.GetAutomation(ctx, "a3"); err != nil || a.LastError != "" {
		t.Errorf("cron automation = %+v, %v", a, err)
	}
	// A pinned ticket must be of the workshop's source: a hand-written one
	// is now the internal tracker's, and an ambiguous workshop went there.
	if a, err := s.GetAutomation(ctx, "a4"); err != nil || a.Enabled ||
		!strings.Contains(a.LastError, "ticket t4") || !strings.Contains(a.LastError, "Apothecary tickets (built in)") {
		t.Errorf("cron pinned to an internal ticket on a remote workshop = %+v, %v", a, err)
	}
	if a, err := s.GetAutomation(ctx, "a5"); err != nil || a.LastError != "" {
		t.Errorf("cron pinned to its workshop's source = %+v, %v", a, err)
	}
	if a, err := s.GetAutomation(ctx, "a6"); err != nil || a.Enabled ||
		!strings.Contains(a.LastError, "ticket t3") || !strings.Contains(a.LastError, "GH issues") {
		t.Errorf("cron pinned to a remote ticket on an ambiguous workshop = %+v, %v", a, err)
	}

	for _, c := range []struct{ id, source, kind, remote, status string }{
		{"t1", "jira1", "jira", "100", ""},
		{"t2", "jira1", "jira", "dup:t2", ""},           // the newer record of one issue
		{"t3", "gh1", "github_issues", "legacy:t3", ""}, // no remote id kept
		{"t4", "internal-u1", "internal", "t4", ""},
		{"t5", "internal-u1", "internal", "t5", ""},
		{"t6", "internal-u2", "internal", "t6", "internal-u2-todo"},
		{"t8", "internal-u1", "internal", "t8", ""}, // shares t4's empty key
	} {
		tk, err := s.GetTicket(ctx, c.id)
		if err != nil || tk.SourceID != c.source || tk.SourceKind != c.kind || tk.RemoteID != c.remote || tk.StatusID != c.status {
			t.Errorf("%s = %+v, %v; want %+v", c.id, tk, err, c)
		}
	}
	if tk, err := s.GetTicketByRemote(ctx, "jira1", "100"); err != nil || tk.ID != "t1" {
		t.Errorf("the issue's record = %+v, %v", tk, err)
	}
	if err := s.UpsertTicket(ctx, confstore.Ticket{ID: "t7", Title: "again", SourceID: "jira1", SourceKind: "jira", RemoteID: "100",
		CreatedAt: time.Now(), UpdatedAt: time.Now()}, confstore.Change{Kind: confstore.AuthorUser}); !errors.Is(err, confstore.ErrConflict) {
		t.Errorf("another record of the issue = %v, want ErrConflict", err)
	}

	if sts, _ := s.ListTrackerStatuses(ctx, "jira1"); len(sts) != 0 {
		t.Errorf("remote statuses kept: %+v", sts)
	}
	if cs, _ := s.ListTicketComments(ctx, "t1"); len(cs) != 0 {
		t.Errorf("a remote ticket's comments kept: %+v", cs)
	}
	if cs, _ := s.ListTicketComments(ctx, "t4"); len(cs) != 1 || cs[0].ID != "c3" {
		t.Errorf("internal ticket's comments = %+v", cs)
	}
	// tickets.project_id comes back in 0026, as an internal ticket's workshop.
	var left int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		 WHERE (table_name = 'tickets' AND column_name IN ('remote_updated_at', 'synced_at', 'sync_state', 'sync_error'))
		    OR (table_name = 'tracker_statuses' AND column_name IN ('flow_step', 'remote_category'))
		    OR (table_name = 'ticket_comments' AND column_name = 'remote_id')
		    OR (table_name = 'automations' AND column_name = 'source_id')`).Scan(&left); err != nil || left != 0 {
		t.Errorf("mirror columns left = %d, %v", left, err)
	}
}

// 0007_run_archived_flag: a run archived before the flag read state
// 'archived', its outcome lost. The migration's rebuild replays the log, so
// each archived run gets back how it ended, and the flag besides.
func TestRunArchivedFlagMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 6))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO events (run_id, seq, ts, type, payload) VALUES
		  ('ra', 1, '2026-07-01T10:00:00Z', 'run_created', '{"project_id":"p1","ticket_title":"A"}'),
		  ('ra', 2, '2026-07-01T11:00:00Z', 'run_completed', '{}'),
		  ('ra', 3, '2026-07-02T09:00:00Z', 'run_archived', '{}'),
		  ('rb', 1, '2026-07-01T10:00:00Z', 'run_created', '{"project_id":"p1","ticket_title":"B"}'),
		  ('rb', 2, '2026-07-01T10:30:00Z', 'run_failed', '{"reason":"boom"}'),
		  ('rb', 3, '2026-07-03T09:00:00Z', 'run_archived', '{}'),
		  ('rc', 1, '2026-07-01T10:00:00Z', 'run_created', '{"project_id":"p1","ticket_title":"C"}'),
		  ('rc', 2, '2026-07-01T10:30:00Z', 'run_completed', '{}');
		INSERT INTO runs (run_id, project_id, state, created_at, updated_at) VALUES
		  ('ra', 'p1', 'archived', '2026-07-01T10:00:00Z', '2026-07-02T09:00:00Z'),
		  ('rb', 'p1', 'archived', '2026-07-01T10:00:00Z', '2026-07-03T09:00:00Z'),
		  ('rc', 'p1', 'completed', '2026-07-01T10:00:00Z', '2026-07-01T10:30:00Z')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	for _, c := range []struct {
		run, state string
		archived   *time.Time
		success    bool
	}{
		{"ra", "completed", new(time.Date(2026, 7, 2, 9, 0, 0, 0, time.UTC)), true},
		{"rb", "failed", new(time.Date(2026, 7, 3, 9, 0, 0, 0, time.UTC)), false},
		{"rc", "completed", nil, true},
	} {
		var state, factState string
		var archivedAt *time.Time
		var success, archived bool
		if err := s.pool.QueryRow(ctx, `SELECT r.state, r.archived_at, f.state, f.success, f.archived
			FROM runs r JOIN run_facts f USING (run_id) WHERE run_id=$1`, c.run).Scan(
			&state, &archivedAt, &factState, &success, &archived); err != nil {
			t.Fatalf("%s: %v", c.run, err)
		}
		sameTime := archivedAt == nil && c.archived == nil || archivedAt != nil && c.archived != nil && archivedAt.Equal(*c.archived)
		if state != c.state || factState != c.state || !sameTime || success != c.success || archived != (c.archived != nil) {
			t.Errorf("%s: state %s/%s archived_at %v success %v archived %v", c.run, state, factState, archivedAt, success, archived)
		}
	}
}

// 0008_instance_provisioner: the provisioner becomes the instance's. With a
// person's copies only, the oldest is kept, made the instance's, and every
// workshop moves onto it; the other copies go.
func TestInstanceProvisionerMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 7))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO integrations (id, port, kind, name, created_at, updated_at, user_id) VALUES
		  ('repo1', 'repository', 'github', 'gh', now(), now(), 'u1'),
		  ('src1', 'ticketsource', 'internal', 'Apothecary tickets', now(), now(), 'u1'),
		  ('repo2', 'repository', 'github', 'gh', now(), now(), 'u2'),
		  ('src2', 'ticketsource', 'internal', 'Apothecary tickets', now(), now(), 'u2'),
		  ('prov-u2', 'provisioner', 'kubernetes', 'Kubernetes', '2026-01-02T00:00:00Z', now(), 'u2'),
		  ('prov-u1', 'provisioner', 'kubernetes', 'Kubernetes', '2026-01-01T00:00:00Z', now(), 'u1');
		INSERT INTO projects (id, name, repo_account_id, provisioner_id, ticket_source_id, repo, default_flow, created_at, updated_at, user_id) VALUES
		  ('p1', 'mine', 'repo1', 'prov-u1', 'src1', '{}', 'builder', now(), now(), 'u1'),
		  ('p2', 'theirs', 'repo2', 'prov-u2', 'src2', '{}', 'builder', now(), now(), 'u2')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	var ids []string
	rows, err := s.pool.Query(ctx, `SELECT id || '@' || user_id FROM integrations WHERE port = 'provisioner'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if len(ids) != 1 || ids[0] != "prov-u1@" {
		t.Errorf("provisioners = %v, want the oldest, the instance's", ids)
	}
	for _, p := range []string{"p1", "p2"} {
		var prov string
		if err := s.pool.QueryRow(ctx, `SELECT provisioner_id FROM projects WHERE id = $1`, p).Scan(&prov); err != nil || prov != "prov-u1" {
			t.Errorf("%s builds on %q, %v", p, prov, err)
		}
	}
}

// 0010: the admin flag becomes a role, in one step — an admin is an admin,
// everyone else a member — and the column refuses any fourth role.
func TestUserRolesMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 9))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO users (id, handle, email, name, admin, created_at, updated_at) VALUES
		  ('u1', 'root', 'r@x', 'Root', true, now(), now()),
		  ('u2', 'lu', 'l@x', 'Lu', false, now(), now())`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	for id, want := range map[string]auth.Role{"u1": auth.RoleAdmin, "u2": auth.RoleMember} {
		if u, err := s.GetUser(ctx, id); err != nil || u.Role != want {
			t.Errorf("%s = %q, %v; want %s", id, u.Role, err, want)
		}
	}
	if _, err := s.pool.Exec(ctx, `UPDATE users SET role = 'owner' WHERE id = 'u2'`); err == nil {
		t.Error("the column took a fourth role")
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'users' AND column_name = 'admin'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the admin column is still there (%d, %v)", n, err)
	}
}

// 0011: a workshop's members go with the workshop.
func TestProjectMembersMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 10))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO users (id, handle, email, name, created_at, updated_at) VALUES
		  ('u1', 'one', 'o@x', 'One', now(), now()), ('u2', 'two', 't@x', 'Two', now(), now());
		INSERT INTO integrations (id, port, kind, name, created_at, updated_at, user_id) VALUES
		  ('repo1', 'repository', 'github', 'gh', now(), now(), 'u1');
		INSERT INTO projects (id, name, repo_account_id, provisioner_id, ticket_source_id, repo, default_flow, created_at, updated_at, user_id) VALUES
		  ('p1', 'mine', 'repo1', 'repo1', 'repo1', '{}', 'builder', now(), now(), 'u1')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	if _, err := s.pool.Exec(ctx, `INSERT INTO project_members (project_id, user_id, role, created_at) VALUES ('p1', 'u2', 'viewer', now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO project_members (project_id, user_id, role, created_at) VALUES ('p1', 'u1', 'owner', now())`); err == nil {
		t.Error("a member row took the owner role")
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM projects WHERE id = 'p1'`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM project_members`).Scan(&n); err != nil || n != 0 {
		t.Errorf("members after the project went = %d, %v", n, err)
	}
}

// 0012: every token minted before grants existed reads back as full.
func TestTokenGrantsMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 11))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO users (id, handle, email, name, created_at, updated_at) VALUES ('u1', 'one', 'o@x', 'One', now(), now());
		INSERT INTO api_tokens (id, user_id, name, hash, prefix, created_at) VALUES ('t1', 'u1', 'ci', 'h1', 'apo_x', now())`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	tok, err := s.GetTokenByHash(ctx, "h1")
	if err != nil || tok.Scoped() || tok.Actions != nil || tok.ProjectIDs != nil {
		t.Errorf("an old token = %+v, %v; want full", tok, err)
	}
}

// TestInitMigrationIsFrozen: 0001_init.sql is the v1.0.0 schema, and every
// database out there has applied version 1. An edit to the file reaches NONE
// of them (the runner never re-runs an applied version), so the daemon boots
// against a schema the code no longer matches. A schema change is a new
// migrations/NNNN_name.sql.
func TestInitMigrationIsFrozen(t *testing.T) {
	data, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	const frozen = "1a182367b2b95a66d724c88e909476a0a7375fc282b4f81be99ea2bb852fb471"
	if got := hex.EncodeToString(sha256sum(data)); got != frozen {
		t.Fatalf("0001_init.sql changed (sha256 %s, frozen %s): databases that already applied version 1 will never see the edit — put the change in a new migrations/NNNN_name.sql instead", got, frozen)
	}
}

func sha256sum(b []byte) []byte {
	h := sha256.Sum256(b)
	return h[:]
}

// 0014_split_token_actions: a token granted run:operate or project:write
// keeps what it could do, through the actions split from them; a full
// token and a token with neither are left as they were.
func TestSplitTokenActionsMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 13))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO users (id, handle, email, name, created_at, updated_at) VALUES ('u1', 'lu', 'lu@example.test', 'Lu', now(), now());
		INSERT INTO api_tokens (id, user_id, name, hash, prefix, created_at, actions) VALUES
		  ('full', 'u1', 'full', 'h1', 'p', now(), NULL),
		  ('runs', 'u1', 'runs', 'h2', 'p', now(), ARRAY['run:read', 'run:operate']),
		  ('setup', 'u1', 'setup', 'h3', 'p', now(), ARRAY['project:read', 'project:write']),
		  ('read', 'u1', 'read', 'h4', 'p', now(), ARRAY['ticket:read'])`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	toks, err := s.ListTokens(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, tk := range toks {
		got[tk.ID] = tk.Actions
	}
	for id, want := range map[string][]string{
		"full": nil,
		"runs": {"run:read", "run:operate", "run:answer", "run:egress"},
		// 0023 later gives an unlimited project:author the flow actions.
		"setup": {"project:read", "project:write", "project:author", "project:secrets", "flow:read", "flow:write"},
		"read":  {"ticket:read"},
	} {
		if !slices.Equal(got[id], want) {
			t.Errorf("%s = %v, want %v", id, got[id], want)
		}
	}
}

// 0017: history begins with what is there now — each ticket, dashboard and
// scorecard gets one backfill version, seq 1, equal to its content.
func TestVersionsMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 16))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO integrations (id, port, kind, name, created_at, updated_at, user_id) VALUES
		  ('src1', 'ticketsource', 'internal', 'Apothecary tickets', now(), now(), 'u1');
		INSERT INTO tracker_types (id, integration_id, remote_id, name, change_type, position) VALUES
		  ('ty1', 'src1', 'bug', 'Bug', 'fix', 0);
		INSERT INTO tickets (id, title, goal, base_branch, source_id, source_kind, created_at, updated_at, user_id, change_type, type_id, labels, remote_id) VALUES
		  ('t1', 'one', 'the goal', 'main', 'src1', 'internal', now(), '2026-01-01T00:00:00Z', 'u1', 'fix', 'ty1', '{a,b}', 't1'),
		  ('t2', 'two', '', '', 'src1', 'internal', now(), now(), 'u1', 'feat', NULL, '{}', 't2');
		INSERT INTO analytics_dashboards (id, user_id, name, filters, panels) VALUES
		  ('d1', 'u1', 'Costs', '["flow_name"]', '[{"id": "p1", "title": "x"}]');
		INSERT INTO analytics_scorecards (id, user_id, name, terms) VALUES
		  ('s1', 'u1', 'Speed', '[{"weight": 1}]')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	for _, c := range []struct{ what, query string }{
		{"tickets", `SELECT count(*) FROM tickets t JOIN ticket_versions v ON v.ticket_id = t.id
			WHERE v.seq = 1 AND v.author_kind = 'backfill' AND v.author_id = '' AND v.restored_from IS NULL
			  AND (v.title, v.goal, v.base_branch, v.change_type, v.labels, v.created_at) = (t.title, t.goal, t.base_branch, t.change_type, t.labels, t.updated_at)
			  AND v.type_id = COALESCE(t.type_id, '')`},
		{"dashboards", `SELECT count(*) FROM analytics_dashboards d JOIN analytics_dashboard_versions v ON v.dashboard_id = d.id
			WHERE v.seq = 1 AND v.author_kind = 'backfill' AND (v.name, v.filters, v.panels) = (d.name, d.filters, d.panels)`},
		{"scorecards", `SELECT count(*) FROM analytics_scorecards c JOIN analytics_scorecard_versions v ON v.scorecard_id = c.id
			WHERE v.seq = 1 AND v.author_kind = 'backfill' AND (v.name, v.terms) = (c.name, c.terms)`},
	} {
		var n int
		if err := s.pool.QueryRow(ctx, c.query).Scan(&n); err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		want := map[string]int{"tickets": 2, "dashboards": 1, "scorecards": 1}[c.what]
		if n != want {
			t.Errorf("%s with a backfill version equal to them = %d, want %d", c.what, n, want)
		}
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM ticket_versions) + (SELECT count(*) FROM analytics_dashboard_versions)
		+ (SELECT count(*) FROM analytics_scorecard_versions)`).Scan(&total); err != nil || total != 4 {
		t.Errorf("versions = %d, %v; want exactly one each", total, err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM tickets; DELETE FROM analytics_dashboards; DELETE FROM analytics_scorecards`); err != nil {
		t.Fatal(err)
	}
	if err := s.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM ticket_versions) + (SELECT count(*) FROM analytics_dashboard_versions)
		+ (SELECT count(*) FROM analytics_scorecard_versions)`).Scan(&total); err != nil || total != 0 {
		t.Errorf("versions left after their parents went = %d, %v", total, err)
	}
}

// 0022: nothing is carried over into configurations — the bindings and the
// default flow go, and an automation keeps what it watches but is off and
// names no configuration until someone chooses one.
func TestFlowConfigurationsMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 21))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO integrations (id, port, kind, name, created_at, updated_at, user_id) VALUES
		  ('repo1', 'repository', 'github', 'gh', now(), now(), 'u1');
		INSERT INTO projects (id, name, repo_account_id, provisioner_id, ticket_source_id, repo, default_flow, created_at, updated_at, user_id) VALUES
		  ('p1', 'mine', 'repo1', 'repo1', 'repo1', '{}', 'builder', now(), now(), 'u1');
		INSERT INTO flow_bindings (project_id, flow_name, params, updated_at) VALUES
		  ('p1', 'builder', '{"plan_gate": "false"}', now());
		INSERT INTO automations (id, project_id, name, kind, query, schedule, ticket_id, repo, flow, params, enabled, created_at, updated_at) VALUES
		  ('a1', 'p1', 'nightly', 'cron', 'q', '0 3 * * *', 't1', 'api', 'builder', '{"plan_gate": "false"}', true, now(), now())`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	a, err := s.GetAutomation(ctx, "a1")
	if err != nil || a.Enabled || a.ConfigurationID != "" || a.Schedule != "0 3 * * *" || a.Query != "q" || a.TicketID != "t1" || a.Repo != "api" {
		t.Errorf("automation = %+v, %v; want it off, naming nothing, watching what it watched", a, err)
	}
	if p, err := s.GetProject(ctx, "p1"); err != nil || p.Name != "mine" {
		t.Errorf("project = %+v, %v", p, err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_name = 'flow_bindings'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("flow_bindings is still there (%d, %v)", n, err)
	}
}

// 0023: saved flows are dropped; their versions stay, one per owner and
// hash (the oldest of two workshops' copies), for the runs pinned to them;
// and only a token that could author every workshop of its owner's gains
// the flow actions.
func TestFlowLibraryMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 22))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO users (id, handle, email, name, created_at, updated_at) VALUES
		  ('u1', 'one', 'o@x', 'One', now(), now()), ('u2', 'two', 't@x', 'Two', now(), now());
		INSERT INTO integrations (id, port, kind, name, created_at, updated_at, user_id) VALUES
		  ('repo1', 'repository', 'github', 'gh', now(), now(), 'u1'),
		  ('repo2', 'repository', 'github', 'gh', now(), now(), 'u2');
		INSERT INTO projects (id, name, repo_account_id, provisioner_id, ticket_source_id, repo, created_at, updated_at, user_id) VALUES
		  ('p1', 'one', 'repo1', 'repo1', 'repo1', '{}', now(), now(), 'u1'),
		  ('p2', 'two', 'repo1', 'repo1', 'repo1', '{}', now(), now(), 'u1'),
		  ('p3', 'theirs', 'repo2', 'repo2', 'repo2', '{}', now(), now(), 'u2');
		INSERT INTO flows (project_id, name, yaml, hash, updated_at) VALUES
		  ('p1', 'main', 'a', 'h1', now()), ('p2', 'main', 'a', 'h1', now()), ('p3', 'main', 'b', 'h2', now());
		INSERT INTO flow_versions (project_id, hash, name, yaml, created_at) VALUES
		  ('p2', 'h1', 'main', 'a', '2026-01-02T00:00:00Z'),
		  ('p1', 'h1', 'main', 'a', '2026-01-01T00:00:00Z'),
		  ('p1', 'h0', 'main', 'z', '2026-01-03T00:00:00Z'),
		  ('p3', 'h2', 'main', 'b', '2026-01-01T00:00:00Z');
		INSERT INTO api_tokens (id, user_id, name, hash, prefix, created_at, actions, project_ids) VALUES
		  ('author', 'u1', 'author', 'th1', 'p', now(), ARRAY['project:read', 'project:author'], NULL),
		  ('limited', 'u1', 'limited', 'th2', 'p', now(), ARRAY['project:author'], ARRAY['p1']),
		  ('reader', 'u1', 'reader', 'th3', 'p', now(), ARRAY['project:read'], NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Append(ctx, "r1", &event.RunCreated{UserID: "u1", ProjectID: "p2", FlowName: "main", FlowHash: "h1"}); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	if all, err := s.ListFlows(ctx, ""); err != nil || len(all) != 0 {
		t.Errorf("flows = %+v, %v; want none", all, err)
	}
	rows, err := s.pool.Query(ctx, `SELECT user_id || '/' || hash || '@' || created_at::date FROM flow_versions ORDER BY 1`)
	got, err := collect(rows, err, func(r pgx.Row) (string, error) {
		var v string
		err := r.Scan(&v)
		return v, err
	})
	if want := []string{"u1/h0@2026-01-03", "u1/h1@2026-01-01", "u2/h2@2026-01-01"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("versions = %v, %v; want %v", got, err, want)
	}
	// The run pinned in p2 finds its document in its owner's library.
	v, _, err := s.RunView(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if fv, err := s.GetFlowVersion(ctx, v.UserID, v.FlowHash); err != nil || fv.YAML != "a" {
		t.Errorf("the run's version = %+v, %v", fv, err)
	}
	toks, err := s.ListTokens(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string][]string{}
	for _, tk := range toks {
		actions[tk.ID] = tk.Actions
	}
	for id, want := range map[string][]string{
		"author":  {"project:read", "project:author", "flow:read", "flow:write"},
		"limited": {"project:author"},
		"reader":  {"project:read"},
	} {
		if !slices.Equal(actions[id], want) {
			t.Errorf("%s = %v, want %v", id, actions[id], want)
		}
	}
}

// 0026: each internal ticket gets a workshop — the first of its owner's
// workshops, still there, that ran it, else the owner's oldest, else none —
// while a remote record keeps none; a cron automation pinned to an internal
// ticket of another workshop is disabled saying why. A workshop's deletion
// then takes its internal tickets, their comments, versions and files.
func TestTicketWorkshopMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 25))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO integrations (id, port, kind, name, created_at, updated_at, user_id) VALUES
		  ('repo1', 'repository', 'github', 'gh', now(), now(), 'u1'),
		  ('internal-u1', 'ticketsource', 'internal', 'Apothecary tickets', now(), now(), 'u1'),
		  ('jira1', 'ticketsource', 'jira', 'Jira', now(), now(), 'u1'),
		  ('repo2', 'repository', 'github', 'gh', now(), now(), 'u2'),
		  ('internal-u2', 'ticketsource', 'internal', 'Apothecary tickets', now(), now(), 'u2'),
		  ('internal-u3', 'ticketsource', 'internal', 'Apothecary tickets', now(), now(), 'u3');
		INSERT INTO projects (id, name, repo_account_id, provisioner_id, ticket_source_id, repo, created_at, updated_at, user_id) VALUES
		  ('pa', 'A', 'repo1', 'repo1', 'internal-u1', '{}', '2026-01-02T00:00:00Z', now(), 'u1'),
		  ('pc', 'C', 'repo1', 'repo1', 'internal-u1', '{}', '2026-01-01T00:00:00Z', now(), 'u1'),
		  ('pb', 'B', 'repo1', 'repo1', 'internal-u1', '{}', '2026-01-01T00:00:00Z', now(), 'u1'),
		  ('pu2', 'theirs', 'repo2', 'repo2', 'internal-u2', '{}', '2025-01-01T00:00:00Z', now(), 'u2'),
		  ('pj', 'on Jira', 'repo1', 'repo1', 'jira1', '{}', '2026-03-01T00:00:00Z', now(), 'u1');
		INSERT INTO tickets (id, title, source_id, source_kind, remote_id, created_at, updated_at, user_id) VALUES
		  ('t1', 'run in B, then A', 'internal-u1', 'internal', 't1', now(), now(), 'u1'),
		  ('t2', 'run in a deleted workshop, then A', 'internal-u1', 'internal', 't2', now(), now(), 'u1'),
		  ('t3', 'never run', 'internal-u1', 'internal', 't3', now(), now(), 'u1'),
		  ('t4', 'its owner has no workshop', 'internal-u3', 'internal', 't4', now(), now(), 'u3'),
		  ('t5', 'a record', 'jira1', 'jira', '100', now(), now(), 'u1'),
		  ('t6', 'run in another owner''s workshop, then C', 'internal-u1', 'internal', 't6', now(), now(), 'u1');
		INSERT INTO runs (run_id, project_id, state, created_at, updated_at, user_id, ticket_id, archived_at) VALUES
		  ('r1', 'pa', 'completed', '2026-02-02T00:00:00Z', now(), 'u1', 't1', NULL),
		  ('r2', 'pb', 'completed', '2026-02-01T00:00:00Z', now(), 'u1', 't1', NULL),
		  ('r3', 'p-gone', 'completed', '2026-02-01T00:00:00Z', now(), 'u1', 't2', NULL),
		  ('r4', 'pa', 'completed', '2026-02-03T00:00:00Z', now(), 'u1', 't2', NULL),
		  ('r5', 'pa', 'completed', '2026-02-01T00:00:00Z', now(), 'u1', 't5', NULL),
		  ('r6', 'pu2', 'completed', '2026-02-01T00:00:00Z', now(), 'u2', 't6', NULL),
		  ('r7', 'pc', 'completed', '2026-02-02T00:00:00Z', now(), 'u1', 't6', now());
		INSERT INTO ticket_comments (id, ticket_id, body_md, created_at, updated_at, origin) VALUES
		  ('c6', 't6', 'typed', now(), now(), 'user');
		INSERT INTO ticket_versions (ticket_id, seq, title, goal, base_branch, change_type, author_kind, created_at) VALUES
		  ('t6', 1, 'run in another owner''s workshop, then C', '', '', 'feat', 'user', now());
		INSERT INTO attachments (id, ticket_id, filename, mime, size, sha256) VALUES
		  ('f6', 't6', 'a.txt', 'text/plain', 1, 'x');
		INSERT INTO flow_configurations (id, project_id, name, flow_name, created_at, updated_at) VALUES
		  ('cfa', 'pa', 'build', 'builder', now(), now()),
		  ('cfb', 'pb', 'build', 'builder', now(), now());
		INSERT INTO automations (id, project_id, name, kind, schedule, ticket_id, configuration_id, enabled, last_error, created_at, updated_at) VALUES
		  ('a1', 'pa', 'pinned elsewhere', 'cron', '0 3 * * *', 't1', 'cfa', true, '', now(), now()),
		  ('a2', 'pb', 'pinned here', 'cron', '0 3 * * *', 't1', 'cfb', true, '', now(), now()),
		  ('a3', 'pj', 'pinned on another source', 'cron', '0 3 * * *', 't3', NULL, false, 'an earlier reason', now(), now())`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openDSN(t, dsn)
	for id, want := range map[string]string{
		"t1": "pb", // its first run's, not its latest's
		"t2": "pa", // its first run's workshop is gone
		"t3": "pb", // never run: the owner's oldest, B before C on a tie
		"t4": "",   // its owner has no workshop
		"t5": "",   // a record belongs to no workshop
		"t6": "pc", // its first run was in another owner's workshop
	} {
		if tk, err := s.GetTicket(ctx, id); err != nil || tk.ProjectID != want {
			t.Errorf("%s workshop = %q, %v; want %q", id, tk.ProjectID, err, want)
		}
	}
	var homeless int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM tickets t
		WHERE t.source_kind = 'internal' AND t.project_id IS NULL
		  AND EXISTS (SELECT 1 FROM projects p WHERE p.user_id = t.user_id)`).Scan(&homeless); err != nil || homeless != 0 {
		t.Errorf("internal tickets of an owner with workshops left without one = %d, %v", homeless, err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO tickets (id, title, source_id, source_kind, remote_id, created_at, updated_at, user_id, project_id)
		VALUES ('t7', 'a record in a workshop', 'jira1', 'jira', '101', now(), now(), 'u1', 'pa')`); err == nil ||
		!strings.Contains(err.Error(), "tickets_project_internal") {
		t.Errorf("a record with a workshop = %v, want the check refusing it", err)
	}

	if a, err := s.GetAutomation(ctx, "a1"); err != nil || a.Enabled ||
		!strings.Contains(a.LastError, "ticket t1") || !strings.Contains(a.LastError, "workshop B") {
		t.Errorf("cron pinned to another workshop's ticket = %+v, %v", a, err)
	}
	if a, err := s.GetAutomation(ctx, "a2"); err != nil || !a.Enabled || a.LastError != "" {
		t.Errorf("cron pinned to its workshop's ticket = %+v, %v", a, err)
	}
	if a, err := s.GetAutomation(ctx, "a3"); err != nil || a.Enabled || a.LastError != "an earlier reason" {
		t.Errorf("cron its workshop refused already = %+v, %v; want its reason kept", a, err)
	}

	if err := s.DeleteProject(ctx, "pc"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetTicket(ctx, "t6"); !errors.Is(err, confstore.ErrNotFound) {
		t.Errorf("the deleted workshop's ticket = %v, want ErrNotFound", err)
	}
	var left int
	if err := s.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM ticket_comments WHERE ticket_id = 't6')
		+ (SELECT count(*) FROM ticket_versions WHERE ticket_id = 't6')
		+ (SELECT count(*) FROM attachments WHERE ticket_id = 't6')`).Scan(&left); err != nil || left != 0 {
		t.Errorf("the deleted ticket's comments, versions and files left = %d, %v", left, err)
	}
	if tk, err := s.GetTicket(ctx, "t5"); err != nil || tk.ID != "t5" {
		t.Errorf("the record = %+v, %v", tk, err)
	}
}

// 0027: a session snapshot is allowed, carrying no path, beside the rows
// that were there; the output, log and ping file rules still hold.
func TestSnapshotSessionMigration(t *testing.T) {
	dsn := pgtest.Empty(t)
	ctx := context.Background()
	old := openSrc(t, dsn, upTo(t, 26))
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO snapshots (id, run_id, kind, stage_id, attempt, ping_id, name, type, path, filename, mime, size, sha256) VALUES
		  ('o', 'r1', 'output', 'plan', 1, NULL, 'plan', 'file', 'artifacts/plan.md', 'plan.md', 'text/markdown', 1, 'aa'),
		  ('l', 'r1', 'log', 'plan', 1, NULL, NULL, NULL, NULL, 'plan.log', 'text/plain', 1, 'bb'),
		  ('p', 'r1', 'ping_file', 'plan', 0, 'q1', NULL, NULL, 'artifacts/plan.md', 'plan.md', 'text/markdown', 1, 'aa')`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.pool.Exec(ctx, `
		INSERT INTO snapshots (id, run_id, kind, stage_id, filename, mime, size, sha256)
		VALUES ('s', 'r1', 'session', 'plan', 'plan.session.jsonl', 'application/x-ndjson', 1, 'cc')`); err == nil {
		t.Fatal("a session row stored before 0027")
	}
	old.Close()

	s := openDSN(t, dsn)
	if rows, err := s.SnapshotsForRun(ctx, "r1"); err != nil || len(rows) != 3 {
		t.Fatalf("rows after the migration = %+v, %v", rows, err)
	}
	session := filestore.Snapshot{ID: "s", RunID: "r1", Kind: filestore.KindSession, StageID: "plan", Attempt: 1,
		Filename: "plan.session.jsonl", Mime: "application/x-ndjson", Size: 1, SHA256: "cc", CreatedAt: testNow}
	if err := s.InsertSnapshot(ctx, session); err != nil {
		t.Fatalf("a session after 0027: %v", err)
	}
	for name, sql := range map[string]string{
		"session with a path": `INSERT INTO snapshots (id, run_id, kind, stage_id, path, filename, mime, size, sha256) VALUES ('x', 'r1', 'session', 'b', 'p', 'f', 'm', 1, 'dd')`,
		"log with a path":     `INSERT INTO snapshots (id, run_id, kind, stage_id, path, filename, mime, size, sha256) VALUES ('x', 'r1', 'log', 'b', 'p', 'f', 'm', 1, 'dd')`,
		"output without path": `INSERT INTO snapshots (id, run_id, kind, stage_id, name, filename, mime, size, sha256) VALUES ('x', 'r1', 'output', 'b', 'n', 'f', 'm', 1, 'dd')`,
		"ping file, no path":  `INSERT INTO snapshots (id, run_id, kind, stage_id, ping_id, filename, mime, size, sha256) VALUES ('x', 'r1', 'ping_file', 'b', 'q', 'f', 'm', 1, 'dd')`,
		"an unknown kind":     `INSERT INTO snapshots (id, run_id, kind, stage_id, filename, mime, size, sha256) VALUES ('x', 'r1', 'transcript', 'b', 'f', 'm', 1, 'dd')`,
		"session with a name": `INSERT INTO snapshots (id, run_id, kind, stage_id, name, filename, mime, size, sha256) VALUES ('x', 'r1', 'session', 'b', 'n', 'f', 'm', 1, 'dd')`,
		"session with a type": `INSERT INTO snapshots (id, run_id, kind, stage_id, type, filename, mime, size, sha256) VALUES ('x', 'r1', 'session', 'b', 'file', 'f', 'm', 1, 'dd')`,
		"session with a ping": `INSERT INTO snapshots (id, run_id, kind, stage_id, ping_id, filename, mime, size, sha256) VALUES ('x', 'r1', 'session', 'b', 'q', 'f', 'm', 1, 'dd')`,
	} {
		if _, err := s.pool.Exec(ctx, sql); err == nil {
			t.Errorf("%s: stored", name)
		}
	}
}
