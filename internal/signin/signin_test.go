package signin

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	clientID = "client-1"
	secret   = "client-secret"
	redirect = "https://clockwork.example.com/api/v1/auth/x/callback"
	goodCode = "code-1"
)

// fake is an identity provider that speaks enough of Google and GitHub.
type fake struct {
	*httptest.Server
	key       *rsa.PrivateKey // published in the JWKS
	signWith  *rsa.PrivateKey // signs ID tokens
	challenge string          // the PKCE challenge of the last authorization URL
	claims    map[string]any
	user      string
	emails    string
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newFake(t *testing.T) *fake {
	t.Helper()
	f := &fake{key: newKey(t)}
	f.signWith = f.key
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"issuer": f.URL, "authorization_endpoint": f.URL + "/auth", "token_endpoint": f.URL + "/token",
			"jwks_uri": f.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &f.key.PublicKey, KeyID: "k", Algorithm: "RS256", Use: "sig"}}})
	})
	token := func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		id, sec, basic := r.BasicAuth()
		if !basic {
			id, sec = r.Form.Get("client_id"), r.Form.Get("client_secret")
		}
		if r.Form.Get("code") != goodCode || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge ||
			id != clientID || sec != secret || r.Form.Get("redirect_uri") != redirect {
			w.WriteHeader(http.StatusBadRequest)
			reply(w, map[string]string{"error": "invalid_grant"})
			return
		}
		out := map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 60}
		if f.claims != nil {
			s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: f.signWith, KeyID: "k"}}, nil)
			if err != nil {
				t.Error(err)
				return
			}
			raw, _ := json.Marshal(f.claims)
			sig, err := s.Sign(raw)
			if err != nil {
				t.Error(err)
				return
			}
			out["id_token"], _ = sig.CompactSerialize()
		}
		reply(w, out)
	}
	mux.HandleFunc("/token", token)
	mux.HandleFunc("/login/oauth/access_token", token)
	api := func(body *string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer at" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(*body))
		}
	}
	mux.HandleFunc("/user", api(&f.user))
	mux.HandleFunc("/user/emails", api(&f.emails))
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

// authorize asks p for the authorization URL, as the browser would open it.
func (f *fake) authorize(t *testing.T, p Provider, verifier string) url.Values {
	t.Helper()
	raw, err := p.AuthURL(t.Context(), "state-1", "nonce-1", verifier)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	f.challenge = q.Get("code_challenge")
	if q.Get("state") != "state-1" || q.Get("code_challenge_method") != "S256" || q.Get("redirect_uri") != redirect || q.Get("client_id") != clientID {
		t.Fatalf("authorization URL: %s", raw)
	}
	if strings.Contains(raw, verifier) || strings.Contains(raw, secret) {
		t.Fatalf("the authorization URL gives away a secret: %s", raw)
	}
	return q
}

func TestGoogle(t *testing.T) {
	f := newFake(t)
	good := func() map[string]any {
		return map[string]any{"iss": f.URL, "aud": clientID, "sub": "g-1", "nonce": "nonce-1", "exp": time.Now().Add(time.Hour).Unix(),
			"iat": time.Now().Unix(), "email": "sam@example.com", "email_verified": true, "name": "Sam"}
	}
	other := newKey(t)
	for _, tc := range []struct {
		name   string
		change func(map[string]any)
		key    *rsa.PrivateKey
		code   string
		verify string // a different PKCE verifier than the one the flow started with
		want   Identity
		err    string
	}{
		{name: "good", want: Identity{"google", "g-1", "sam@example.com", "Sam"}},
		{name: "unverified email is not used", change: func(c map[string]any) { c["email_verified"] = false }, want: Identity{"google", "g-1", "", "Sam"}},
		{name: "wrong nonce", change: func(c map[string]any) { c["nonce"] = "other" }, err: "nonce"},
		{name: "no nonce", change: func(c map[string]any) { delete(c, "nonce") }, err: "nonce"},
		{name: "wrong audience", change: func(c map[string]any) { c["aud"] = "someone-else" }, err: "audience"},
		{name: "wrong issuer", change: func(c map[string]any) { c["iss"] = "https://evil.example" }, err: "issue"},
		{name: "expired", change: func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }, err: "expired"},
		{name: "signed by someone else", key: other, err: "signature"},
		{name: "unknown code", code: "stolen", err: "exchange"},
		{name: "wrong PKCE verifier", verify: "another-verifier-another-verifier-another-1", err: "exchange"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGoogle(f.URL, clientID, secret, redirect)
			v := NewVerifier()
			if q := f.authorize(t, g, v); q.Get("nonce") != "nonce-1" || q.Get("scope") != "openid email profile" {
				t.Fatalf("authorization URL: %v", q)
			}
			f.claims, f.signWith = good(), f.key
			if tc.change != nil {
				tc.change(f.claims)
			}
			if tc.key != nil {
				f.signWith = tc.key
			}
			code := goodCode
			if tc.code != "" {
				code = tc.code
			}
			if tc.verify != "" {
				v = tc.verify
			}
			got, err := g.Identity(t.Context(), code, "nonce-1", v)
			check(t, got, err, tc.want, tc.err)
		})
	}
}

// An outage at Google must not be remembered once it is over.
func TestGoogleDiscoveryRecovers(t *testing.T) {
	up := false
	f := newFake(t)
	proxy := httptest.NewServer(nil)
	defer proxy.Close()
	proxy.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		reply(w, map[string]any{"issuer": proxy.URL, "authorization_endpoint": f.URL + "/auth", "token_endpoint": f.URL + "/token", "jwks_uri": f.URL + "/keys"})
	})
	g := newGoogle(proxy.URL, clientID, secret, redirect)
	if _, err := g.AuthURL(t.Context(), "s", "n", NewVerifier()); err == nil {
		t.Fatal("no error while the provider is down")
	}
	up = true
	if _, err := g.AuthURL(t.Context(), "s", "n", NewVerifier()); err != nil {
		t.Fatalf("still failing once it is back: %v", err)
	}
}

func TestGitHub(t *testing.T) {
	f := newFake(t)
	for _, tc := range []struct {
		name, user, emails, code string
		want                     Identity
		err                      string
	}{
		{name: "good", user: `{"id":42,"login":"sam","name":"Sam Lee"}`, emails: `[{"email":"old@example.com","primary":false,"verified":true},{"email":"sam@example.com","primary":true,"verified":true}]`,
			want: Identity{"github", "42", "sam@example.com", "Sam Lee"}},
		{name: "no name, unverified email", user: `{"id":42,"login":"sam","name":null}`, emails: `[{"email":"sam@example.com","primary":true,"verified":false}]`,
			want: Identity{"github", "42", "", "sam"}},
		{name: "no id", user: `{"login":"sam"}`, emails: `[]`, err: "no user id"},
		{name: "unknown code", code: "stolen", err: "exchange"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGitHub(f.URL, f.URL, clientID, secret, redirect)
			v := NewVerifier()
			if q := f.authorize(t, g, v); q.Get("scope") != "user:email" {
				t.Fatalf("scope: %v", q)
			}
			f.user, f.emails = tc.user, tc.emails
			code := goodCode
			if tc.code != "" {
				code = tc.code
			}
			got, err := g.Identity(t.Context(), code, "", v)
			check(t, got, err, tc.want, tc.err)
		})
	}
}

func check(t *testing.T, got Identity, err error, want Identity, wantErr string) {
	t.Helper()
	switch {
	case wantErr != "" && (err == nil || !strings.Contains(err.Error(), wantErr)):
		t.Fatalf("got %+v, %v; want an error about %q", got, err, wantErr)
	case wantErr == "" && (err != nil || got != want):
		t.Fatalf("got %+v, %v; want %+v", got, err, want)
	}
}
