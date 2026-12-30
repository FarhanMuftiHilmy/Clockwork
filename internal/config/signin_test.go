package config

import (
	"strings"
	"testing"
)

func TestSignInSettings(t *testing.T) {
	google := map[string]string{"CLOCKWORK_GOOGLE_CLIENT_ID": "id", "CLOCKWORK_GOOGLE_CLIENT_SECRET": "s"}
	for _, tc := range []struct {
		name string
		env  map[string]string
		ui   string
		err  string // empty: valid
	}{
		{"nothing set", nil, "", ""},
		{"google", google, "https://clockwork.example.com/", ""},
		{"localhost over http", google, "http://localhost:8080", ""},
		{"no UI URL", google, "", "CLOCKWORK_UI_URL is required"},
		{"plain http elsewhere", google, "http://clockwork.example.com", "must be https"},
		{"a host that only starts with localhost", google, "http://localhost.example.com", "must be https"},
		{"a path", google, "https://example.com/clockwork", "without a path"},
		{"not a URL", google, "clockwork.example.com", "must be an origin"},
		{"id without secret", map[string]string{"CLOCKWORK_GITHUB_CLIENT_ID": "id"}, "https://c.example.com", "CLOCKWORK_GITHUB_CLIENT_SECRET must be set together"},
		{"unknown signup mode", map[string]string{"CLOCKWORK_AUTH_SIGNUP": "yes"}, "", "CLOCKWORK_AUTH_SIGNUP"},
	} {
		env := map[string]string{"CLOCKWORK_DATABASE_URL": "postgres://x", "CLOCKWORK_ADMIN_TOKEN": "0123456789abcdef", "CLOCKWORK_UI_URL": tc.ui}
		for k, v := range tc.env {
			env[k] = v
		}
		cfg, err := Load(func(k string) string { return env[k] })
		switch {
		case tc.err == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
			t.Errorf("%s: %v, want an error with %q", tc.name, err, tc.err)
		case tc.err == "" && tc.env == nil && (cfg.AuthSignup != "approval" || cfg.SignInEnabled()):
			t.Errorf("%s: signup %q, enabled %v", tc.name, cfg.AuthSignup, cfg.SignInEnabled())
		}
	}
}
