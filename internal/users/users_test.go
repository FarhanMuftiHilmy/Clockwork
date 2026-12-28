package users

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/farhan-hilmy/clockwork/internal/ids"
	"github.com/farhan-hilmy/clockwork/internal/store"
)

type env struct {
	*Service
	db  *pgxpool.Pool
	now time.Time
}

func setup(t *testing.T) *env {
	t.Helper()
	url := os.Getenv("CLOCKWORK_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CLOCKWORK_TEST_DATABASE_URL not set; skipping Postgres integration test")
	}
	pool, err := store.Open(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := store.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	e := &env{db: pool, now: time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)}
	e.Service = NewService(pool, Options{Now: func() time.Time { return e.now }})
	e.exec(t, `TRUNCATE users, invitations, executions, tasks, webhook_endpoints CASCADE`)
	e.exec(t, `DELETE FROM applications WHERE id <> 'app_clockwork'`)
	return e
}

func (e *env) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (e *env) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) user(t *testing.T, name string, st Status) string {
	t.Helper()
	id := ids.New("usr")
	e.exec(t, `INSERT INTO users (id, provider, subject, email, name, status, created_at) VALUES ($1, 'google', $1, 'sam@example.com', $2, $3, $4)`,
		id, name, string(st), e.now)
	return id
}

func (e *env) app(t *testing.T, name string, members map[string]Role) string {
	t.Helper()
	id := ids.New("app")
	e.exec(t, `INSERT INTO applications (id, name) VALUES ($1, $2)`, id, name)
	for u, r := range members {
		e.exec(t, `INSERT INTO memberships (application_id, user_id, role) VALUES ($1, $2, $3)`, id, u, string(r))
	}
	return id
}

// both runs two functions at once and returns their errors.
func both(a, b func() error) (errA, errB error) {
	var wg sync.WaitGroup
	wg.Go(func() { errA = a() })
	wg.Go(func() { errB = b() })
	wg.Wait()
	return errA, errB
}

func TestApprove(t *testing.T) {
	e := setup(t)
	u := e.user(t, "Sam Lee", Pending)
	approve := func() error { _, err := e.Approve(t.Context(), u); return err }
	if a, b := both(approve, approve); a != nil || b != nil {
		t.Fatalf("approve twice at once: %v, %v", a, b)
	}
	if n := e.count(t, `SELECT count(*) FROM memberships WHERE user_id = $1 AND role = 'owner'`, u); n != 1 {
		t.Fatalf("approving twice made %d personal applications, want 1", n)
	}
	if n := e.count(t, `SELECT count(*) FROM applications WHERE name = 'sam-lee'`); n != 1 {
		t.Fatal("the personal application is not named after the user")
	}

	// The same name again gets a suffix, and a name with no usable letters falls back.
	for _, name := range []string{"Sam Lee", "李"} {
		if _, err := e.Approve(t.Context(), e.user(t, name, Rejected)); err != nil {
			t.Fatalf("approve %q: %v", name, err)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM applications WHERE name LIKE 'sam-lee-%' OR name = 'sam'`); n != 2 {
		t.Fatalf("%d applications with a suffix or fallback name, want 2", n)
	}
	if _, err := e.Approve(t.Context(), "usr_nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("approve an unknown user: %v", err)
	}
}

func TestStatusChanges(t *testing.T) {
	e := setup(t)
	approve := func(ctx context.Context, id string) (User, error) { return e.Approve(ctx, id) }
	reject := func(ctx context.Context, id string) (User, error) { return e.Reject(ctx, id) }
	enable := func(ctx context.Context, id string) (User, error) { return e.SetEnabled(ctx, id, true) }
	disable := func(ctx context.Context, id string) (User, error) { return e.SetEnabled(ctx, id, false) }
	for _, tc := range []struct {
		name string
		from Status
		do   func(context.Context, string) (User, error)
		want Status // empty: refused
	}{
		{"approve pending", Pending, approve, Active},
		{"approve rejected", Rejected, approve, Active},
		{"approve disabled", Disabled, approve, ""},
		{"reject pending", Pending, reject, Rejected},
		{"reject active", Active, reject, ""},
		{"disable active", Active, disable, Disabled},
		{"enable disabled", Disabled, enable, Active},
		{"enable pending is not a way in", Pending, enable, ""},
		{"enable rejected is not a way in", Rejected, enable, ""},
	} {
		id := e.user(t, "x", tc.from)
		secret, err := e.StartSession(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		u, err := tc.do(t.Context(), id)
		if tc.want == "" {
			if !errors.Is(err, ErrState) {
				t.Errorf("%s: %v, want ErrState", tc.name, err)
			}
			continue
		}
		if err != nil || u.Status != tc.want {
			t.Errorf("%s: %q, %v; want %q", tc.name, u.Status, err, tc.want)
		}
		if tc.want == Rejected || tc.want == Disabled {
			if n := e.count(t, `SELECT count(*) FROM sessions WHERE user_id = $1`, id); n != 0 {
				t.Errorf("%s: %d sessions left", tc.name, n)
			}
			if _, _, err := e.Authenticate(t.Context(), secret); !errors.Is(err, ErrNoSession) {
				t.Errorf("%s: the session still works: %v", tc.name, err)
			}
		}
	}
}

func TestSessions(t *testing.T) {
	e := setup(t)
	u := e.user(t, "Sam", Active)
	app := e.app(t, "shared", map[string]Role{u: Viewer})
	secret, err := e.StartSession(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM sessions WHERE token_hash = $1`, []byte(secret)); n != 0 {
		t.Fatal("the session secret is stored in the clear")
	}
	works := func() bool {
		t.Helper()
		_, _, err := e.Authenticate(t.Context(), secret)
		if err != nil && !errors.Is(err, ErrNoSession) {
			t.Fatal(err)
		}
		return err == nil
	}
	got, ms, err := e.Authenticate(t.Context(), secret)
	if err != nil || got.ID != u || len(ms) != 1 || ms[0].ApplicationID != app || ms[0].Role != Viewer {
		t.Fatalf("authenticate: %+v %+v %v", got, ms, err)
	}
	for _, bad := range []string{"", "cws_", secret + "x", "cwk_" + secret[4:]} {
		if _, _, err := e.Authenticate(t.Context(), bad); !errors.Is(err, ErrNoSession) {
			t.Errorf("bad secret accepted: %v", err)
		}
	}

	// Use keeps it alive past the idle limit, but not past the absolute one.
	start := e.now
	for e.now.Before(start.Add(SessionMax - 6*24*time.Hour)) {
		e.now = e.now.Add(6 * 24 * time.Hour)
		if !works() {
			t.Fatalf("a session in use ended after %s", e.now.Sub(start))
		}
	}
	e.now = start.Add(SessionMax)
	if works() {
		t.Fatal("a session outlived its absolute limit")
	}

	// Idle.
	secret, _ = e.StartSession(t.Context(), u)
	e.now = e.now.Add(SessionIdle)
	if works() {
		t.Fatal("an idle session still works")
	}

	// Signing out.
	secret, _ = e.StartSession(t.Context(), u)
	if err := e.EndSession(t.Context(), secret); err != nil || works() {
		t.Fatalf("signed out, but the session works (%v)", err)
	}
}

func TestLastOwner(t *testing.T) {
	e := setup(t)
	a, b, v := e.user(t, "A", Active), e.user(t, "B", Active), e.user(t, "V", Active)
	app := e.app(t, "shared", map[string]Role{a: Owner, b: Owner, v: Viewer})
	ctx := t.Context()

	// Two owners demoting each other at once leave one owner.
	errA, errB := both(
		func() error { return e.SetRole(ctx, app, b, Viewer) },
		func() error { return e.RemoveMember(ctx, app, a) })
	if (errA == nil) == (errB == nil) || !errors.Is(errors.Join(errA, errB), ErrLastOwner) {
		t.Fatalf("demoting each other: %v, %v; want one ErrLastOwner", errA, errB)
	}
	if n := e.count(t, `SELECT count(*) FROM memberships WHERE application_id = $1 AND role = 'owner'`, app); n != 1 {
		t.Fatalf("%d owners left, want 1", n)
	}

	if err := e.SetRole(ctx, app, v, Owner); err != nil {
		t.Fatal(err)
	}
	if err := e.SetRole(ctx, app, v, "boss"); !errors.Is(err, ErrRole) {
		t.Fatalf("unknown role: %v", err)
	}
	if err := e.RemoveMember(ctx, app, "usr_nobody"); !errors.Is(err, ErrMemberNotFound) {
		t.Fatalf("remove a non-member: %v", err)
	}
}

func TestDefaultApplicationHasNoMembers(t *testing.T) {
	e := setup(t)
	u := e.user(t, "Sam", Active)
	if _, err := e.db.Exec(t.Context(), `INSERT INTO memberships (application_id, user_id, role) VALUES ('app_clockwork', $1, 'viewer')`, u); err == nil {
		t.Fatal("a user became a member of the default application")
	}
}

func TestDeleteUserKeepsTheirApplication(t *testing.T) {
	e := setup(t)
	u := e.user(t, "Sam", Active)
	app := e.app(t, "shared", map[string]Role{u: Owner})
	if _, err := e.StartSession(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	if err := e.Delete(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT (SELECT count(*) FROM sessions) + (SELECT count(*) FROM memberships)`); n != 0 {
		t.Fatalf("%d sessions and memberships survived their user", n)
	}
	if n := e.count(t, `SELECT count(*) FROM applications WHERE id = $1`, app); n != 1 {
		t.Fatal("the application went with its owner")
	}
	if err := e.Delete(t.Context(), u); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
}

func TestSweep(t *testing.T) {
	e := setup(t)
	old, oldActive := e.user(t, "old", Pending), e.user(t, "old active", Active)
	if _, err := e.StartSession(t.Context(), oldActive); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO invitations (id, token_hash, created_at, expires_at) VALUES ('inv_old', '\x01', $1, $1)`, e.now)
	e.now = e.now.Add(PendingMax)
	fresh := e.user(t, "fresh", Pending)
	if _, err := e.StartSession(t.Context(), oldActive); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO invitations (id, token_hash, created_at, expires_at) VALUES ('inv_new', '\x02', $1, $2)`, e.now, e.now.Add(time.Hour))
	if err := e.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM users WHERE id = $1`, old); n != 0 {
		t.Error("an old account request was kept")
	}
	if n := e.count(t, `SELECT count(*) FROM users WHERE id IN ($1, $2)`, oldActive, fresh); n != 2 {
		t.Error("the sweep deleted an active user or a fresh request")
	}
	if n := e.count(t, `SELECT count(*) FROM sessions`); n != 1 {
		t.Errorf("%d sessions left, want 1", n)
	}
	if n := e.count(t, `SELECT count(*) FROM invitations WHERE id = 'inv_new'`); n != 1 || e.count(t, `SELECT count(*) FROM invitations`) != 1 {
		t.Error("the sweep kept an expired invitation or deleted a valid one")
	}
}
