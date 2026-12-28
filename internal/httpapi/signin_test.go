package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/farhan-hilmy/clockwork/internal/metrics"
	"github.com/farhan-hilmy/clockwork/internal/signin"
	"github.com/farhan-hilmy/clockwork/internal/users"
)

// stubProvider answers with a fixed identity if it gets back what it sent out.
type stubProvider struct {
	id              signin.Identity
	down            bool
	nonce, verifier string
}

func (s *stubProvider) AuthURL(_ context.Context, state, nonce, verifier string) (string, error) {
	if s.down {
		return "", errors.New("down")
	}
	s.nonce, s.verifier = nonce, verifier
	return "https://provider.example/auth?state=" + state, nil
}

func (s *stubProvider) Identity(_ context.Context, code, nonce, verifier string) (signin.Identity, error) {
	if code != "good" || nonce != s.nonce || verifier != s.verifier {
		return signin.Identity{}, errors.New("refused")
	}
	return s.id, nil
}

// browser keeps cookies and does not follow redirects. The test server is
// plain http, so it plays a browser on http://localhost.
type browser struct {
	*http.Client
	srv *httptest.Server
}

func newBrowser(t *testing.T, srv *httptest.Server) browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return browser{&http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, srv}
}

// start begins a sign-in and returns the state the provider would send back.
func (b browser) start(t *testing.T, provider, body string) string {
	t.Helper()
	code, out := b.do(t, "POST", "/auth/"+provider+"/start", body)
	raw, _ := out["url"].(string)
	u, err := url.Parse(raw)
	if code != 200 || err != nil || u.Host != "provider.example" {
		t.Fatalf("start: %d %v", code, out)
	}
	return u.Query().Get("state")
}

// back is the provider sending the browser back. It returns where it ends up.
func (b browser) back(t *testing.T, provider, query string) string {
	t.Helper()
	res, err := b.Get(b.srv.URL + "/api/v1/auth/" + provider + "/callback?" + query)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("callback: %d", res.StatusCode)
	}
	to, ok := strings.CutPrefix(res.Header.Get("Location"), "http://localhost:8080/")
	if !ok {
		t.Fatalf("redirected away from the UI: %q", res.Header.Get("Location"))
	}
	return to
}

func (b browser) do(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	old := http.DefaultClient
	http.DefaultClient = b.Client // req uses it; these tests do not run in parallel
	defer func() { http.DefaultClient = old }()
	code, out, _ := req(t, b.srv, method, "/api/v1"+path, body, "", nil)
	return code, out
}

func (b browser) status(t *testing.T) any {
	t.Helper()
	code, out := b.do(t, "GET", "/meta", "")
	if code != 200 {
		return code
	}
	return out["principal"].(map[string]any)["user"].(map[string]any)["status"]
}

func TestSignInOverHTTP(t *testing.T) {
	google, github := &stubProvider{}, &stubProvider{}
	cfg := SignIn{UIURL: "http://localhost:8080", Signup: users.SignupApproval, Providers: map[string]signin.Provider{"google": google, "github": github}}
	p := newPeople(t, func(d *Deps) { d.SignIn = cfg })
	is := func(subject string) {
		google.id = signin.Identity{Provider: "google", Subject: subject, Email: "sam@example.com", Name: "Sam"}
		github.id = google.id
		github.id.Provider = "github"
	}
	is("1")

	if _, out := newBrowser(t, p.srv).do(t, "GET", "/auth/providers", ""); len(out["providers"].([]any)) != 2 || out["signup"] != "approval" {
		t.Errorf("providers: %v", out)
	}

	// Ask, wait, be approved, get in.
	b := newBrowser(t, p.srv)
	if to := b.back(t, "google", "code=good&state="+b.start(t, "google", `{}`)); to != "" {
		t.Fatalf("sign in: %q", to)
	}
	if st := b.status(t); st != "pending" {
		t.Fatalf("a new person is %v, want pending", st)
	}
	if code, out := b.do(t, "GET", "/applications", ""); code != 403 || errCode(out) != "account_pending" {
		t.Errorf("a pending user lists applications: %d %v", code, out)
	}
	_, list, _ := req(t, p.srv, "GET", "/api/v1/users?status=pending", "", token, nil)
	waiting := list["users"].([]any)
	if len(waiting) != 1 {
		t.Fatalf("waiting: %v", list)
	}
	if code, out, _ := req(t, p.srv, "POST", "/api/v1/users/"+waiting[0].(map[string]any)["id"].(string)+"/approve", "", token, nil); code != 200 {
		t.Fatalf("approve: %d %v", code, out)
	}
	_, out := b.do(t, "GET", "/applications", "")
	if apps, _ := out["applications"].([]any); len(apps) != 1 || apps[0].(map[string]any)["role"] != "owner" {
		t.Fatalf("after approval, in the same session: %v", out)
	}

	// The same email at another provider is another person.
	other := newBrowser(t, p.srv)
	if to := other.back(t, "github", "code=good&state="+other.start(t, "github", `{}`)); to != "" || other.status(t) != "pending" {
		t.Errorf("the same email at GitHub: %q, %v", to, other.status(t))
	}

	// Signing in again replaces the session.
	before := p.count(t, `SELECT count(*) FROM sessions`)
	if to := b.back(t, "google", "code=good&state="+b.start(t, "google", `{}`)); to != "" || b.status(t) != "active" {
		t.Errorf("again: %q", to)
	}
	if after := p.count(t, `SELECT count(*) FROM sessions`); after != before {
		t.Errorf("signing in again left the old session: %d, then %d", before, after)
	}

	// Everything that must not sign anyone in.
	is("2")
	for _, tc := range []struct {
		name string
		do   func(b browser) string
		want string
	}{
		{"no attempt", func(b browser) string { return b.back(t, "google", "code=good&state=x") }, "expired"},
		{"no attempt and no state", func(b browser) string { return b.back(t, "google", "code=good") }, "expired"},
		{"wrong state", func(b browser) string {
			b.start(t, "google", `{}`)
			return b.back(t, "google", "code=good&state=x")
		}, "expired"},
		{"another browser's state", func(b browser) string {
			return b.back(t, "google", "code=good&state="+newBrowser(t, p.srv).start(t, "google", `{}`))
		}, "expired"},
		{"another provider's callback", func(b browser) string {
			return b.back(t, "github", "code=good&state="+b.start(t, "google", `{}`))
		}, "expired"},
		{"used twice", func(b browser) string {
			st := b.start(t, "google", `{}`)
			b.back(t, "google", "error=access_denied&state="+st)
			return b.back(t, "google", "code=good&state="+st)
		}, "expired"},
		{"cancelled", func(b browser) string {
			return b.back(t, "google", "error=access_denied&state="+b.start(t, "google", `{}`))
		}, "denied"},
		{"refused by the provider", func(b browser) string {
			return b.back(t, "google", "code=bad&state="+b.start(t, "google", `{}`))
		}, "failed"},
		{"unknown provider", func(b browser) string { return b.back(t, "gitlab", "code=good") }, "failed"},
		{"bad invitation", func(b browser) string {
			return b.back(t, "google", "code=good&state="+b.start(t, "google", `{"invitation":"cwi_nope"}`))
		}, "invitation_invalid"},
	} {
		b := newBrowser(t, p.srv)
		if got := tc.do(b); got != "?signin_error="+tc.want {
			t.Errorf("%s: %q, want error %s", tc.name, got, tc.want)
		}
		if st := b.status(t); st != 401 {
			t.Errorf("%s: signed in as %v", tc.name, st)
		}
	}
	if n := p.count(t, `SELECT count(*) FROM users WHERE subject = '2'`); n != 0 {
		t.Error("a failed sign-in left an account")
	}

	// Starting.
	if code, _ := newBrowser(t, p.srv).do(t, "POST", "/auth/gitlab/start", `{}`); code != 404 {
		t.Errorf("start with an unknown provider: %d", code)
	}
	if code, out, _ := req(t, p.srv, "POST", "/api/v1/auth/google/start", `{}`, "", map[string]string{"Sec-Fetch-Site": "cross-site"}); code != 403 {
		t.Errorf("start from another site: %d %v", code, out)
	}
	google.down = true
	if code, out := newBrowser(t, p.srv).do(t, "POST", "/auth/google/start", `{}`); code != 502 || errCode(out) != "provider_unavailable" {
		t.Errorf("start while the provider is down: %d %v", code, out)
	}
	google.down = false

	// An owner's invitation lets a new person in without approval, as a viewer.
	appID := out["applications"].([]any)[0].(map[string]any)["id"].(string)
	code, inv := b.do(t, "POST", "/applications/"+appID+"/invitations", `{"role":"viewer"}`)
	tok, _ := inv["token"].(string)
	if code != 201 || inv["url"] != "http://localhost:8080/invite#"+tok || inv["invited_by"] == nil {
		t.Fatalf("invite: %d %v", code, inv)
	}
	guest := newBrowser(t, p.srv)
	if to := guest.back(t, "google", "code=good&state="+guest.start(t, "google", `{"invitation":"`+tok+`"}`)); to != "" || guest.status(t) != "active" {
		t.Fatalf("invited: %q, %v", to, guest.status(t))
	}
	if _, out := guest.do(t, "GET", "/applications", ""); len(out["applications"].([]any)) != 1 || out["applications"].([]any)[0].(map[string]any)["role"] != "viewer" {
		t.Errorf("the guest's applications: %v", out)
	}
	if code, out := other.do(t, "POST", "/invitations/accept", `{"token":"`+tok+`"}`); code != 409 || errCode(out) != "invitation_invalid" {
		t.Errorf("a used link: %d %v", code, out)
	}
}

func TestSignInsAreCountedAndCallersLogged(t *testing.T) {
	google := &stubProvider{id: signin.Identity{Provider: "google", Subject: "1", Email: "sam@example.com", Name: "Sam Secret"}}
	logs := &syncBuffer{}
	p := newPeople(t, func(d *Deps) {
		d.SignIn = SignIn{UIURL: "http://localhost:8080", Signup: users.SignupApproval, Providers: map[string]signin.Provider{"google": google}}
		d.Metrics, d.MetricsToken = metrics.New(metrics.Options{}), metricsToken
		d.Logger = slog.New(slog.NewTextHandler(logs, nil))
	})

	b := newBrowser(t, p.srv)
	b.back(t, "google", "code=good&state="+b.start(t, "google", `{}`))
	b.back(t, "google", "code=good&state=wrong")
	b.back(t, "nonsense", "code=good")
	_, text := getMetrics(t, p.srv, metricsToken)
	for _, want := range []string{`clockwork_logins_total{provider="google",result="ok"} 1`, `clockwork_logins_total{provider="google",result="expired"} 1`} {
		if !strings.Contains(text, want) {
			t.Errorf("metrics lack %s", want)
		}
	}
	if strings.Contains(text, `provider="nonsense"`) {
		t.Error("an unknown provider became a label")
	}

	appID, key := newPgApp(t, p.srv, "billing")
	_, out := b.do(t, "GET", "/meta", "")
	userID := out["principal"].(map[string]any)["user"].(map[string]any)["id"].(string)
	req(t, p.srv, "GET", "/api/v1/tasks", "", key, nil)
	req(t, p.srv, "GET", "/api/v1/stats", "", "wrong", nil)
	for path, want := range map[string]string{
		"/api/v1/meta":  "principal=user user_id=" + userID,
		"/api/v1/tasks": "principal=application application_id=" + appID,
		"/api/v1/applications/" + appID + "/keys": "principal=admin",
		"/api/v1/stats": "",
	} {
		// The line is written just after the answer is sent.
		var line string
		for range 100 {
			for l := range strings.Lines(logs.String()) {
				if strings.Contains(l, " path="+path+" ") {
					line = strings.TrimSpace(l)
				}
			}
			if line != "" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if line == "" || (want == "") == strings.Contains(line, "principal=") || !strings.HasSuffix(line, want) {
			t.Errorf("%s logged %q, want it to end in %q", path, line, want)
		}
	}
	for _, private := range []string{"sam@example.com", "Sam Secret", key} {
		if strings.Contains(logs.String(), private) {
			t.Errorf("the log contains %q", private)
		}
	}
}

func TestCookieAttributes(t *testing.T) {
	for ui, prefix := range map[string]string{"https://clockwork.example.com": "__Host-", "http://localhost:8080": ""} {
		s := SignIn{UIURL: ui, Providers: map[string]signin.Provider{"google": &stubProvider{}}}
		h := NewRouter(Deps{SignIn: s, AdminToken: token})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/auth/google/start", strings.NewReader(`{}`)))
		c := w.Header().Get("Set-Cookie")
		if !strings.HasPrefix(c, prefix+"clockwork_signin=") || !strings.Contains(c, "HttpOnly") || !strings.Contains(c, "SameSite=Lax") ||
			strings.Contains(c, "; Secure") != (prefix != "") || strings.Contains(c, "Domain") {
			t.Errorf("%s: Set-Cookie %q", ui, c)
		}
	}
}
