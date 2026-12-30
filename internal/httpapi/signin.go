package httpapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/farhan-hilmy/clockwork/internal/metrics"
	"github.com/farhan-hilmy/clockwork/internal/signin"
	"github.com/farhan-hilmy/clockwork/internal/users"
)

// SignIn configures how people sign in to the web UI.
type SignIn struct {
	Providers map[string]signin.Provider // by name; empty: nobody can sign in
	UIURL     string                     // the web UI's origin
	Signup    users.Signup
}

// CallbackURL is the address a provider sends the browser back to.
func (s SignIn) CallbackURL(provider string) string {
	return s.UIURL + "/api/v1/auth/" + provider + "/callback"
}

// Names lists the providers, in a stable order.
func (s SignIn) Names() []string {
	names := []string{}
	for n := range s.Providers {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

const hostPrefix = "__Host-"

// cookieName drops the __Host- prefix on plain http, which the configuration
// allows only on localhost: browsers refuse such a cookie there.
func (s SignIn) cookieName(name string) string {
	if strings.HasPrefix(s.UIURL, "http://") {
		return strings.TrimPrefix(name, hostPrefix)
	}
	return name
}

// crossOrigin refuses requests other sites make. The UI's own origin is
// trusted by name too, in case a proxy rewrites the Host header.
func (s SignIn) crossOrigin() *http.CrossOriginProtection {
	c := http.NewCrossOriginProtection()
	if s.UIURL != "" {
		_ = c.AddTrustedOrigin(s.UIURL) // the configuration has checked it is an origin
	}
	return c
}

// setCookie sets a cookie that scripts cannot read; maxAge < 0 deletes it.
// SameSite=Lax still sends it when a provider redirects the browser back.
func setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		Secure: strings.HasPrefix(name, hostPrefix), SameSite: http.SameSiteLaxMode})
}

// attemptTTL is how long someone has to finish signing in.
const attemptTTL = 10 * time.Minute

// attempt is a sign-in under way. It lives in a cookie, not in memory, so any
// instance can finish it, and only the browser that started it can.
type attempt struct {
	Provider   string `json:"p"`
	State      string `json:"s"`
	Nonce      string `json:"n"`
	Verifier   string `json:"v"`
	Invitation string `json:"i,omitempty"`
	Expires    int64  `json:"e"`
}

type signInHandlers struct {
	SignIn
	auth    *authenticator
	metrics *metrics.Metrics
}

func (h *signInHandlers) providers(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"providers": h.Names(), "signup": h.Signup})
}

// start answers with the provider's URL for the UI to open. It is not a
// redirect: the UI's content security policy keeps forms from leaving its origin.
func (h *signInHandlers) start(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	p, ok := h.Providers[name]
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "this sign-in provider is not configured", nil)
		return
	}
	if err := h.auth.csrf.Check(r); err != nil {
		writeError(w, http.StatusForbidden, "cross_origin", "requests from another site are refused", nil)
		return
	}
	var in struct {
		Invitation string `json:"invitation"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if len(in.Invitation) > 200 {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "one or more fields are invalid", map[string]string{"invitation": "is not an invitation token"})
		return
	}
	a := attempt{Provider: name, State: rand.Text(), Nonce: rand.Text(), Verifier: signin.NewVerifier(), Invitation: in.Invitation,
		Expires: time.Now().Add(attemptTTL).Unix()}
	u, err := p.AuthURL(r.Context(), a.State, a.Nonce, a.Verifier)
	if err != nil {
		h.auth.log.Error("starting a sign-in failed", "provider", name, "err", err)
		writeError(w, http.StatusBadGateway, "provider_unavailable", "the sign-in provider cannot be reached; try again later", nil)
		return
	}
	raw, _ := json.Marshal(a)
	setCookie(w, h.cookieName(signInCookie), base64.RawURLEncoding.EncodeToString(raw), int(attemptTTL/time.Second))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"url": u})
}

// callback finishes a sign-in. The browser is navigating, so it always gets a
// redirect to the UI: to its start page, with ?signin_error=<code> on failure.
// The destination never comes from the request.
func (h *signInHandlers) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	setCookie(w, h.cookieName(signInCookie), "", -1) // one try per attempt
	to, result := h.UIURL+"/", "ok"
	if code := h.finish(w, r); code != "" {
		to += "?signin_error=" + code
		result = code
	}
	// Only configured names: anything else in the path would become a label.
	if name := chi.URLParam(r, "provider"); h.Providers[name] != nil {
		h.metrics.Login(name, result)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// finish signs the browser in, or returns an error code for the UI.
func (h *signInHandlers) finish(w http.ResponseWriter, r *http.Request) string {
	name, q := chi.URLParam(r, "provider"), r.URL.Query()
	p, ok := h.Providers[name]
	if !ok {
		return "failed"
	}
	a, ok := h.attempt(r)
	if !ok || a.Provider != name || subtle.ConstantTimeCompare([]byte(a.State), []byte(q.Get("state"))) != 1 {
		return "expired"
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		return "denied"
	}
	log := h.auth.log.With("provider", name)
	id, err := p.Identity(r.Context(), q.Get("code"), a.Nonce, a.Verifier)
	if err != nil {
		log.Warn("sign-in failed at the provider", "err", err)
		return "failed"
	}
	u, err := h.auth.users.SignIn(r.Context(), users.Identity(id), h.Signup, a.Invitation)
	for refusal, code := range map[error]string{users.ErrRefused: "refused", users.ErrInviteOnly: "invite_only",
		users.ErrTooManyPending: "too_many_pending", users.ErrInvitation: "invitation_invalid"} {
		if errors.Is(err, refusal) {
			log.Info("sign-in refused", "reason", code)
			return code
		}
	}
	var secret string
	if err == nil {
		secret, err = h.auth.users.StartSession(r.Context(), u.ID)
	}
	if err != nil {
		log.Error("sign-in failed", "err", err)
		return "failed"
	}
	if old, err := r.Cookie(h.auth.cookie); err == nil {
		_ = h.auth.users.EndSession(r.Context(), old.Value) // best effort; it expires by itself
	}
	setCookie(w, h.auth.cookie, secret, int(users.SessionMax/time.Second))
	log.Info("signed in", "user_id", u.ID, "status", u.Status)
	return ""
}

func (h *signInHandlers) attempt(r *http.Request) (a attempt, ok bool) {
	c, err := r.Cookie(h.cookieName(signInCookie))
	if err != nil {
		return a, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil || json.Unmarshal(raw, &a) != nil {
		return attempt{}, false
	}
	return a, a.State != "" && time.Now().Unix() < a.Expires
}
