package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	newid "github.com/farhan-hilmy/clockwork/internal/ids"
	"github.com/farhan-hilmy/clockwork/internal/signin"
	"github.com/farhan-hilmy/clockwork/internal/store"
	"github.com/farhan-hilmy/clockwork/internal/users"
)

// people is a Postgres-backed server on which tests can create signed-in users.
type people struct {
	srv *httptest.Server
	db  *pgxpool.Pool
	svc *users.Service
}

func newPeople(t *testing.T, opts ...func(*Deps)) people {
	t.Helper()
	srv := newPostgresServerWithLog(t, slog.New(slog.NewTextHandler(io.Discard, nil)), opts...) // skips without a database
	db, err := store.Open(t.Context(), os.Getenv("CLOCKWORK_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return people{srv: srv, db: db, svc: users.NewService(db, users.Options{})}
}

func (p people) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := p.db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (p people) user(t *testing.T, st users.Status) string {
	t.Helper()
	id := newid.New("usr")
	p.exec(t, `INSERT INTO users (id, provider, subject, name, status) VALUES ($1, 'github', $1, 'Someone', $2)`, id, string(st))
	return id
}

func (p people) join(t *testing.T, appID, userID string, role users.Role) {
	t.Helper()
	p.exec(t, `INSERT INTO memberships (application_id, user_id, role) VALUES ($1, $2, $3)`, appID, userID, string(role))
}

// signIn returns the headers of a browser signed in as the user.
func (p people) signIn(t *testing.T, userID string) map[string]string {
	t.Helper()
	secret, err := p.svc.StartSession(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"Cookie": sessionCookie + "=" + secret, "Sec-Fetch-Site": "same-origin"}
}

func errCode(body map[string]any) any {
	e, _ := body["error"].(map[string]any)
	return e["code"]
}

// access is who may use a route.
type access int

const (
	public   access = iota // no credentials needed
	anyone                 // any valid credentials, even an unapproved user's
	list                   // a list or summary of one application, named in the query
	create                 // creates in an application, named in the body
	read                   // sees a resource of an application
	write                  // changes a resource of an application
	appList                // the caller's applications; not for API keys
	appRead                // an application itself; not for API keys
	manage                 // an application's keys and members; owners
	operator               // the admin token only
	person                 // any signed-in user, even an unapproved one
	redirect               // answers a browser with a redirect; TestSignInOverHTTP covers it
)

type routeRule struct {
	access access
	path   string // with {placeholders} from the fixture; default: the documented path
	body   string
}

// routeRules states who may use every route. A route missing here fails the test.
var routeRules = map[string]routeRule{
	"GET /auth/providers":                                   {access: public},
	"POST /auth/{provider}/start":                           {access: public, path: "/auth/google/start", body: `{}`},
	"GET /auth/{provider}/callback":                         {access: redirect},
	"POST /invitations/accept":                              {access: person, body: `{"token":"{invitetoken}"}`},
	"GET /invitations":                                      {access: operator},
	"POST /invitations":                                     {access: operator},
	"DELETE /invitations/{invitationID}":                    {access: operator, path: "/invitations/{invitation}"},
	"GET /applications/{id}/invitations":                    {access: manage, path: "/applications/{app}/invitations"},
	"POST /applications/{id}/invitations":                   {access: manage, path: "/applications/{app}/invitations", body: `{"role":"viewer"}`},
	"DELETE /applications/{id}/invitations/{invitationID}":  {access: manage, path: "/applications/{app}/invitations/{appinvitation}"},
	"GET /openapi.json":                                     {access: public},
	"GET /check-ins/{token}":                                {access: public},
	"POST /check-ins/{token}":                               {access: public},
	"GET /check-ins/{token}/start":                          {access: public},
	"POST /check-ins/{token}/start":                         {access: public},
	"GET /check-ins/{token}/fail":                           {access: public},
	"POST /check-ins/{token}/fail":                          {access: public},
	"GET /meta":                                             {access: anyone},
	"POST /auth/logout":                                     {access: anyone},
	"GET /tasks":                                            {access: list},
	"POST /tasks":                                           {access: create, body: `{"application_id":"{app}","name":"new","runner":{"type":"http","config":{"url":"https://api.example.com"}}}`},
	"GET /tasks/{id}":                                       {access: read, path: "/tasks/{task}"},
	"PATCH /tasks/{id}":                                     {access: write, path: "/tasks/{task}", body: `{"description":"x"}`},
	"DELETE /tasks/{id}":                                    {access: write, path: "/tasks/{task}"},
	"POST /tasks/{id}/enable":                               {access: write, path: "/tasks/{task}/enable"},
	"POST /tasks/{id}/disable":                              {access: write, path: "/tasks/{task}/disable"},
	"POST /tasks/{id}/run":                                  {access: write, path: "/tasks/{task}/run"},
	"GET /executions":                                       {access: list},
	"GET /executions/{id}":                                  {access: read, path: "/executions/{execution}"},
	"GET /stats":                                            {access: list},
	"GET /webhooks":                                         {access: list},
	"POST /webhooks":                                        {access: create, body: `{"application_id":"{app}","url":"https://hooks.example.com/new"}`},
	"GET /webhooks/{id}":                                    {access: read, path: "/webhooks/{webhook}"},
	"PATCH /webhooks/{id}":                                  {access: write, path: "/webhooks/{webhook}", body: `{"description":"x"}`},
	"DELETE /webhooks/{id}":                                 {access: write, path: "/webhooks/{webhook}"},
	"POST /webhooks/{id}/rotate-secret":                     {access: write, path: "/webhooks/{webhook}/rotate-secret"},
	"POST /webhooks/{id}/test":                              {access: write, path: "/webhooks/{webhook}/test"},
	"GET /webhooks/{id}/deliveries":                         {access: read, path: "/webhooks/{webhook}/deliveries"},
	"GET /webhooks/{id}/deliveries/{deliveryID}":            {access: read, path: "/webhooks/{webhook}/deliveries/{delivery}"},
	"POST /webhooks/{id}/deliveries/{deliveryID}/redeliver": {access: write, path: "/webhooks/{webhook}/deliveries/{delivery}/redeliver"},
	"GET /monitors":                                         {access: list},
	"POST /monitors":                                        {access: create, body: `{"application_id":"{app}","name":"new","interval_seconds":3600}`},
	"GET /monitors/{id}":                                    {access: read, path: "/monitors/{monitor}"},
	"PATCH /monitors/{id}":                                  {access: write, path: "/monitors/{monitor}", body: `{"name":"x"}`},
	"DELETE /monitors/{id}":                                 {access: write, path: "/monitors/{monitor}"},
	"POST /monitors/{id}/rotate-token":                      {access: write, path: "/monitors/{monitor}/rotate-token"},
	"GET /monitors/{id}/check-ins":                          {access: read, path: "/monitors/{monitor}/check-ins"},
	"POST /monitors/{id}/check-ins":                         {access: write, path: "/monitors/{monitor}/check-ins", body: `{"kind":"success"}`},
	"GET /applications":                                     {access: appList},
	"POST /applications":                                    {access: operator, body: `{"name":"{unique}"}`},
	"GET /applications/{id}":                                {access: appRead, path: "/applications/{app}"},
	"PATCH /applications/{id}":                              {access: operator, path: "/applications/{app}", body: `{"description":"x"}`},
	"DELETE /applications/{id}":                             {access: operator, path: "/applications/{emptyapp}"},
	"GET /applications/{id}/keys":                           {access: manage, path: "/applications/{app}/keys"},
	"POST /applications/{id}/keys":                          {access: manage, path: "/applications/{app}/keys", body: `{"name":"new"}`},
	"DELETE /applications/{id}/keys/{keyID}":                {access: manage, path: "/applications/{app}/keys/{sparekey}"},
	"GET /applications/{id}/members":                        {access: appRead, path: "/applications/{app}/members"},
	"PATCH /applications/{id}/members/{userID}":             {access: manage, path: "/applications/{app}/members/{member}", body: `{"role":"viewer"}`},
	"DELETE /applications/{id}/members/{userID}":            {access: manage, path: "/applications/{app}/members/{member}"},
	"GET /users":                                            {access: operator},
	"PATCH /users/{id}":                                     {access: operator, path: "/users/{member}", body: `{"enabled":false}`},
	"DELETE /users/{id}":                                    {access: operator, path: "/users/{member}"},
	"POST /users/{id}/approve":                              {access: operator, path: "/users/{pending}/approve"},
	"POST /users/{id}/reject":                               {access: operator, path: "/users/{pending}/reject"},
}

const ok = 0 // any 2xx

// want is the status each kind of caller gets from each kind of route.
var want = map[string]map[access]int{
	"nobody":      {public: ok, anyone: 401, list: 401, create: 401, read: 401, write: 401, appList: 401, appRead: 401, manage: 401, operator: 401, person: 401},
	"pending":     {public: ok, anyone: ok, list: 403, create: 403, read: 403, write: 403, appList: 403, appRead: 403, manage: 403, operator: 403, person: ok},
	"stranger":    {public: ok, anyone: ok, list: 404, create: 404, read: 404, write: 404, appList: ok, appRead: 404, manage: 404, operator: 403, person: ok},
	"viewer":      {public: ok, anyone: ok, list: ok, create: 403, read: ok, write: 403, appList: ok, appRead: ok, manage: 403, operator: 403, person: ok},
	"editor":      {public: ok, anyone: ok, list: ok, create: ok, read: ok, write: ok, appList: ok, appRead: ok, manage: 403, operator: 403, person: ok},
	"owner":       {public: ok, anyone: ok, list: ok, create: ok, read: ok, write: ok, appList: ok, appRead: ok, manage: ok, operator: 403, person: ok},
	"api key":     {public: ok, anyone: ok, list: ok, create: ok, read: ok, write: ok, appList: 403, appRead: 403, manage: 403, operator: 403, person: 403},
	"another key": {public: ok, anyone: ok, list: ok, create: 422, read: 404, write: 404, appList: 403, appRead: 403, manage: 403, operator: 403, person: 403},
	"operator":    {public: ok, anyone: ok, list: ok, create: ok, read: ok, write: ok, appList: ok, appRead: ok, manage: ok, operator: ok, person: 403},
}

// seed creates an application with one of everything, and its members.
// It returns the values for the placeholders, and the application's API key.
func (p people) seed(t *testing.T, members map[string]string) (vars map[string]string, key string) {
	t.Helper()
	unique := strings.ToLower(newid.New("app"))
	app, key := newPgApp(t, p.srv, unique)
	post := func(path, body, field string) map[string]any {
		t.Helper()
		code, b, _ := req(t, p.srv, "POST", "/api/v1"+path, body, token, nil)
		if code >= 300 || b[field] == nil {
			t.Fatalf("seed %s: %d %v", path, code, b)
		}
		return b
	}
	id := func(path, body string) string { t.Helper(); return post(path, body, "id")["id"].(string) }
	for role, u := range members {
		if users.ValidRole(users.Role(role)) {
			p.join(t, app, u, users.Role(role))
		}
	}
	vars = map[string]string{"app": app, "unique": unique + "-new",
		"emptyapp": id("/applications", `{"name":"`+unique+`-empty"}`),
		"sparekey": id("/applications/"+app+"/keys", `{"name":"spare"}`),
		"task":     id("/tasks", `{"application_id":"`+app+`","name":"t","runner":{"type":"http","config":{"url":"https://api.example.com"}}}`),
		"webhook":  id("/webhooks", `{"application_id":"`+app+`","url":"https://hooks.example.com/a"}`),
		"member":   p.user(t, users.Active),
		"pending":  p.user(t, users.Pending)}
	p.join(t, app, vars["member"], users.Editor)
	vars["invitation"] = id("/invitations", "")
	inv := post("/applications/"+app+"/invitations", `{"role":"viewer"}`, "token")
	vars["appinvitation"], vars["invitetoken"] = inv["id"].(string), inv["token"].(string)
	// The user waiting for approval may have accepted the last invitation.
	p.exec(t, `UPDATE users SET status = 'pending' WHERE id = $1`, members["pending"])
	vars["execution"] = id("/tasks/"+vars["task"]+"/run", "")
	vars["delivery"] = id("/webhooks/"+vars["webhook"]+"/test", "")
	m := post("/monitors", `{"application_id":"`+app+`","name":"m","interval_seconds":3600}`, "token")
	vars["monitor"], vars["token"] = m["id"].(string), m["token"].(string)
	return vars, key
}

// Every documented route, called by every kind of caller.
func TestEveryRouteForEveryCaller(t *testing.T) {
	p := newPeople(t, func(d *Deps) {
		d.SignIn = SignIn{UIURL: "https://clockwork.example.com", Providers: map[string]signin.Provider{"google": &stubProvider{}}}
	})
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(openAPISpec, &spec); err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	for path, ops := range spec.Paths {
		for method := range ops {
			if method != "parameters" {
				documented[strings.ToUpper(method)+" "+path] = true
			}
		}
	}
	for r := range routeRules {
		if !documented[r] {
			t.Errorf("routeRules has %s, which is not a documented route", r)
		}
	}

	accounts := map[string]string{"pending": p.user(t, users.Pending), "stranger": p.user(t, users.Active),
		"viewer": p.user(t, users.Active), "editor": p.user(t, users.Active), "owner": p.user(t, users.Active)}
	strangersApp, anotherKey := newPgApp(t, p.srv, "another")
	p.join(t, strangersApp, accounts["stranger"], users.Owner)
	vars, key := p.seed(t, accounts)

	for route := range documented {
		rule, stated := routeRules[route]
		if !stated {
			t.Errorf("%s: say who may use it in routeRules", route)
			continue
		}
		if rule.access == redirect {
			continue
		}
		method, path, _ := strings.Cut(route, " ")
		if rule.path != "" {
			path = rule.path
		}
		if rule.access == list {
			path += "?application_id={app}"
		}
		for caller, codes := range want {
			var pairs []string
			for k, v := range vars {
				pairs = append(pairs, "{"+k+"}", v)
			}
			fill := strings.NewReplacer(pairs...)
			var bearer string
			var hdr map[string]string
			switch caller {
			case "nobody":
			case "operator":
				bearer = token
			case "api key":
				bearer = key
			case "another key":
				bearer = anotherKey
			default:
				hdr = p.signIn(t, accounts[caller])
			}
			expect, stated := codes[rule.access]
			if !stated {
				t.Fatalf("no expectation for %s on access %d", caller, rule.access)
			}
			code, body, _ := req(t, p.srv, method, "/api/v1"+fill.Replace(path), fill.Replace(rule.body), bearer, hdr)
			if (expect == ok && (code < 200 || code > 299)) || (expect != ok && code != expect) {
				t.Errorf("%s as %s = %d %v, want %d (0: success)", route, caller, code, body, expect)
			}
			// Someone outside the application learns nothing about it, even from a list that answers.
			if raw, _ := json.Marshal(body); (caller == "stranger" || caller == "another key" || caller == "pending") && strings.Contains(string(raw), vars["app"]) {
				t.Errorf("%s shows %s the application: %s", route, caller, raw)
			}
			// A call that succeeded may have used up what the next one needs.
			if code < 300 && (method != "GET" || rule.access == public) {
				vars, key = p.seed(t, accounts)
			}
		}
	}
}

func TestSessionRequests(t *testing.T) {
	p := newPeople(t)
	app, _ := newPgApp(t, p.srv, "shared")
	u := p.user(t, users.Active)
	p.join(t, app, u, users.Editor)
	hdr := p.signIn(t, u)
	with := func(kv ...string) map[string]string {
		h := map[string]string{"Cookie": hdr["Cookie"]}
		for i := 0; i < len(kv); i += 2 {
			h[kv[i]] = kv[i+1]
		}
		return h
	}
	newTask := func(name string) string {
		return fmt.Sprintf(`{"application_id":%q,"name":%q,"runner":{"type":"http","config":{"url":"https://api.example.com"}}}`, app, name)
	}
	for _, tc := range []struct {
		name, method, path, body, bearer string
		hdr                              map[string]string
		code                             int
		errCode                          any
	}{
		{"same origin", "POST", "/tasks", newTask("a"), "", with("Sec-Fetch-Site", "same-origin"), 201, nil},
		{"another site", "POST", "/tasks", newTask("b"), "", with("Sec-Fetch-Site", "cross-site"), 403, "cross_origin"},
		{"a sibling subdomain", "POST", "/tasks", newTask("c"), "", with("Sec-Fetch-Site", "same-site"), 403, "cross_origin"},
		{"another origin, older browser", "POST", "/tasks", newTask("d"), "", with("Origin", "https://evil.example"), 403, "cross_origin"},
		{"cross-site sign-out", "POST", "/auth/logout", "", "", with("Sec-Fetch-Site", "cross-site"), 403, "cross_origin"},
		{"a bearer token is not subject to it", "GET", "/tasks", "", token, with("Sec-Fetch-Site", "cross-site"), 200, nil},
		{"a bad token never falls back to the cookie", "GET", "/meta", "", "wrong", with(), 401, "unauthorized"},
		{"nor does another scheme", "GET", "/meta", "", "", with("Authorization", "Basic abc"), 401, "unauthorized"},
		{"an unknown session", "GET", "/meta", "", "", map[string]string{"Cookie": sessionCookie + "=cws_nope"}, 401, "unauthorized"},
		{"list without naming the application", "GET", "/tasks", "", "", with(), 422, "validation_failed"},
		{"stats without naming the application", "GET", "/stats", "", "", with(), 422, "validation_failed"},
		{"create without naming the application", "POST", "/monitors", `{"name":"m","interval_seconds":3600}`, "", with(), 422, "validation_failed"},
		{"the default application", "GET", "/tasks?application_id=app_clockwork", "", "", with(), 404, "not_found"},
		{"a shell task", "POST", "/tasks", fmt.Sprintf(`{"application_id":%q,"name":"sh","runner":{"type":"shell","config":{"command":"id"}}}`, app), "", with(), 422, "validation_failed"},
	} {
		code, body, _ := req(t, p.srv, tc.method, "/api/v1"+tc.path, tc.body, tc.bearer, tc.hdr)
		if code != tc.code || errCode(body) != tc.errCode {
			t.Errorf("%s: %d %v, want %d %v", tc.name, code, body, tc.code, tc.errCode)
		}
	}

	_, meta, h := req(t, p.srv, "GET", "/api/v1/meta", "", "", hdr)
	who := meta["principal"].(map[string]any)
	if who["type"] != "user" || who["user"].(map[string]any)["id"] != u || len(who["memberships"].([]any)) != 1 || meta["shell_enabled"] != false {
		t.Errorf("meta: %v", meta)
	}
	if !strings.Contains(h.Get("Cache-Control"), "no-store") {
		t.Errorf("a signed-in user's response may be cached: %q", h.Get("Cache-Control"))
	}

	code, _, h := req(t, p.srv, "POST", "/api/v1/auth/logout", "", "", hdr)
	if c := h.Get("Set-Cookie"); code != 204 || !strings.HasPrefix(c, sessionCookie+"=;") || !strings.Contains(c, "Max-Age=0") {
		t.Errorf("logout: %d, Set-Cookie %q", code, c)
	}
	if code, _, _ := req(t, p.srv, "GET", "/api/v1/meta", "", "", hdr); code != 401 {
		t.Errorf("the session works after signing out: %d", code)
	}
}

func TestMembersOverHTTP(t *testing.T) {
	p := newPeople(t)
	app, _ := newPgApp(t, p.srv, "shared")
	owner, viewer := p.user(t, users.Active), p.user(t, users.Active)
	p.join(t, app, owner, users.Owner)
	p.join(t, app, viewer, users.Viewer)
	asOwner, asViewer := p.signIn(t, owner), p.signIn(t, viewer)
	members := "/api/v1/applications/" + app + "/members"
	tasks := "/api/v1/tasks?application_id=" + app

	for _, m := range []struct{ method, body string }{{"DELETE", ""}, {"PATCH", `{"role":"viewer"}`}} {
		if code, b, _ := req(t, p.srv, m.method, members+"/"+owner, m.body, "", asOwner); code != 409 || errCode(b) != "last_owner" {
			t.Errorf("%s the last owner: %d %v", m.method, code, b)
		}
	}
	if code, b, _ := req(t, p.srv, "PATCH", members+"/"+viewer, `{"role":"boss"}`, "", asOwner); code != 422 {
		t.Errorf("unknown role: %d %v", code, b)
	}
	if _, a, _ := req(t, p.srv, "GET", "/api/v1/applications/"+app, "", "", asViewer); a["role"] != "viewer" {
		t.Errorf("the application does not show the caller's role: %v", a)
	}

	// A disabled application can still be read, but not changed.
	disable := func(off bool) {
		req(t, p.srv, "PATCH", "/api/v1/applications/"+app, fmt.Sprintf(`{"enabled":%v}`, !off), token, nil)
	}
	disable(true)
	if code, _, _ := req(t, p.srv, "GET", tasks, "", "", asOwner); code != 200 {
		t.Errorf("read a disabled application: %d", code)
	}
	body := `{"application_id":"` + app + `","name":"t","runner":{"type":"http","config":{"url":"https://api.example.com"}}}`
	if code, b, _ := req(t, p.srv, "POST", "/api/v1/tasks", body, "", asOwner); code != 403 || errCode(b) != "application_disabled" {
		t.Errorf("write to a disabled application: %d %v", code, b)
	}
	disable(false)

	// Removing a member takes effect on their next request; so does disabling a user.
	if code, _, _ := req(t, p.srv, "GET", tasks, "", "", asViewer); code != 200 {
		t.Fatalf("viewer reads: %d", code)
	}
	if code, _, _ := req(t, p.srv, "DELETE", members+"/"+viewer, "", "", asOwner); code != 204 {
		t.Fatalf("remove: %d", code)
	}
	if code, _, _ := req(t, p.srv, "GET", tasks, "", "", asViewer); code != 404 {
		t.Errorf("a removed member still reads: %d", code)
	}

	// A member may leave without being an owner.
	p.join(t, app, viewer, users.Viewer)
	if code, _, _ := req(t, p.srv, "DELETE", members+"/"+viewer, "", "", asViewer); code != 204 {
		t.Errorf("leave: %d", code)
	}

	if code, _, _ := req(t, p.srv, "PATCH", "/api/v1/users/"+owner, `{"enabled":false}`, token, nil); code != 200 {
		t.Fatalf("disable: %d", code)
	}
	if code, _, _ := req(t, p.srv, "GET", "/api/v1/meta", "", "", asOwner); code != 401 {
		t.Errorf("a disabled user is still signed in: %d", code)
	}
	if code, b, _ := req(t, p.srv, "POST", "/api/v1/users/"+owner+"/approve", "", token, nil); code != 409 {
		t.Errorf("approve a disabled user: %d %v", code, b)
	}
	if code, b, _ := req(t, p.srv, "GET", "/api/v1/users?status=disabled", "", token, nil); code != 200 || len(b["users"].([]any)) != 1 {
		t.Errorf("list disabled users: %d %v", code, b)
	}
	if code, _, _ := req(t, p.srv, "GET", "/api/v1/users?status=odd", "", token, nil); code != 400 {
		t.Errorf("list with a bad status: %d", code)
	}
}

func (p people) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := p.db.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
