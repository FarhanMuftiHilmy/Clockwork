// Package signin asks Google and GitHub who a person is.
//
// Both use the OAuth 2.0 authorization code flow with PKCE. Google adds OpenID
// Connect, so the answer is a signed ID token; GitHub has no OpenID Connect
// sign-in for users, so the answer comes from its API. Provider tokens are
// used for that one question and then discarded.
package signin

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Identity is a person as a provider knows them.
type Identity struct {
	Provider string // google or github
	Subject  string // the provider's stable identifier; never an email address or a login name
	Email    string // empty unless the provider verified it; for display only
	Name     string
}

// Provider is one way to sign in.
type Provider interface {
	// AuthURL is where to send the browser. state and nonce come back with the
	// answer; verifier is the PKCE secret, of which only a hash is sent.
	AuthURL(ctx context.Context, state, nonce, verifier string) (string, error)
	// Identity exchanges the code the browser came back with.
	Identity(ctx context.Context, code, nonce, verifier string) (Identity, error)
}

// Provider names, as used in URLs and in the database.
const (
	GoogleName = "google"
	GitHubName = "github"
)

// requestTimeout bounds all calls to a provider for one step of signing in.
const requestTimeout = 15 * time.Second

var client = &http.Client{Timeout: 10 * time.Second}

// NewVerifier returns a PKCE verifier.
func NewVerifier() string { return oauth2.GenerateVerifier() }

// Google signs people in with their Google account.
type Google struct {
	issuer string
	conf   oauth2.Config

	mu       sync.Mutex
	provider *oidc.Provider // fetched on first use, so an outage at Google never stops the server from starting
}

// NewGoogle builds the Google provider.
func NewGoogle(clientID, clientSecret, redirectURL string) *Google {
	return newGoogle("https://accounts.google.com", clientID, clientSecret, redirectURL)
}

func newGoogle(issuer, clientID, clientSecret, redirectURL string) *Google {
	return &Google{issuer: issuer, conf: oauth2.Config{ClientID: clientID, ClientSecret: clientSecret, RedirectURL: redirectURL,
		Scopes: []string{oidc.ScopeOpenID, "email", "profile"}}}
}

// discover returns Google's OpenID configuration, cached once it was fetched.
func (g *Google) discover(ctx context.Context) (*oidc.Provider, oauth2.Config, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.provider == nil {
		p, err := oidc.NewProvider(oidc.ClientContext(ctx, client), g.issuer)
		if err != nil {
			return nil, oauth2.Config{}, fmt.Errorf("google discovery: %w", err)
		}
		g.provider = p
	}
	conf := g.conf
	conf.Endpoint = g.provider.Endpoint()
	return g.provider, conf, nil
}

// AuthURL implements Provider.
func (g *Google) AuthURL(ctx context.Context, state, nonce, verifier string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	_, conf, err := g.discover(ctx)
	if err != nil {
		return "", err
	}
	return conf.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce),
		oauth2.SetAuthURLParam("prompt", "select_account")), nil
}

// Identity implements Provider. It checks the ID token's signature, issuer,
// audience and expiry (go-oidc) and its nonce.
func (g *Google) Identity(ctx context.Context, code, nonce, verifier string) (Identity, error) {
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, oauth2.HTTPClient, client), requestTimeout)
	defer cancel()
	provider, conf, err := g.discover(ctx)
	if err != nil {
		return Identity{}, err
	}
	tok, err := conf.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return Identity{}, fmt.Errorf("google code exchange: %w", err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return Identity{}, errors.New("google sent no ID token")
	}
	idt, err := provider.Verifier(&oidc.Config{ClientID: conf.ClientID}).Verify(ctx, raw)
	if err != nil {
		return Identity{}, fmt.Errorf("google ID token: %w", err)
	}
	if nonce == "" || subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(nonce)) != 1 {
		return Identity{}, errors.New("google ID token: wrong nonce")
	}
	var c struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
	}
	if err := idt.Claims(&c); err != nil {
		return Identity{}, fmt.Errorf("google ID token: %w", err)
	}
	if idt.Subject == "" {
		return Identity{}, errors.New("google ID token: no subject")
	}
	if !c.EmailVerified {
		c.Email = ""
	}
	return Identity{Provider: GoogleName, Subject: idt.Subject, Email: c.Email, Name: c.Name}, nil
}

// GitHub signs people in with their GitHub account.
type GitHub struct {
	conf oauth2.Config
	api  string
}

// NewGitHub builds the GitHub provider.
func NewGitHub(clientID, clientSecret, redirectURL string) *GitHub {
	return newGitHub("https://github.com", "https://api.github.com", clientID, clientSecret, redirectURL)
}

func newGitHub(web, api, clientID, clientSecret, redirectURL string) *GitHub {
	return &GitHub{api: api, conf: oauth2.Config{ClientID: clientID, ClientSecret: clientSecret, RedirectURL: redirectURL,
		Scopes: []string{"user:email"},
		Endpoint: oauth2.Endpoint{AuthURL: web + "/login/oauth/authorize", TokenURL: web + "/login/oauth/access_token",
			AuthStyle: oauth2.AuthStyleInParams}}}
}

// AuthURL implements Provider. GitHub has no nonce; state and PKCE tie the
// answer to this browser.
func (g *GitHub) AuthURL(_ context.Context, state, _, verifier string) (string, error) {
	return g.conf.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)), nil
}

// Identity implements Provider.
func (g *GitHub) Identity(ctx context.Context, code, _, verifier string) (Identity, error) {
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, oauth2.HTTPClient, client), requestTimeout)
	defer cancel()
	tok, err := g.conf.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return Identity{}, fmt.Errorf("github code exchange: %w", err)
	}
	c := g.conf.Client(ctx, tok)
	// The numeric id is the identity: a login can be renamed and then taken by someone else.
	var u struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Name  string `json:"name"`
	}
	if err := g.get(ctx, c, "/user", &u); err != nil {
		return Identity{}, err
	}
	if u.ID <= 0 {
		return Identity{}, errors.New("github sent no user id")
	}
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := g.get(ctx, c, "/user/emails", &emails); err != nil {
		return Identity{}, err
	}
	id := Identity{Provider: GitHubName, Subject: strconv.FormatInt(u.ID, 10), Name: u.Name}
	if id.Name == "" {
		id.Name = u.Login
	}
	for _, e := range emails {
		if e.Primary && e.Verified {
			id.Email = e.Email
		}
	}
	return id, nil
}

func (g *GitHub) get(ctx context.Context, c *http.Client, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.api+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("github %s: %w", path, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("github %s: status %d", path, res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(dst); err != nil {
		return fmt.Errorf("github %s: %w", path, err)
	}
	return nil
}
