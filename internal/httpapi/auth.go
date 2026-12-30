package httpapi

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/farhan-hilmy/clockwork/internal/apps"
	"github.com/farhan-hilmy/clockwork/internal/users"
)

// Principal is who a request acts as: the operator (admin token), one
// application (API key), or a user signed in to the web UI (session cookie).
// The zero Principal can do nothing.
type Principal struct {
	Admin       bool
	App         apps.Application // set for an API key
	User        users.User       // set for a signed-in user
	Memberships []users.Membership
}

func (p Principal) isUser() bool { return p.User.ID != "" }

// Action is what a caller wants to do to an application's resources.
type Action int

// The zero Action is deliberately not a valid one.
const (
	Read   Action = iota + 1 // see tasks, executions, monitors and webhooks
	Write                    // create, change, run and delete them
	Manage                   // the application's API keys and members
)

// Why a principal may not do something. errHidden must be reported as "not
// found", so that another application's resources do not leak their existence.
var (
	errHidden           = errors.New("not found")
	errRole             = errors.New("your role in this application does not allow this")
	errAppDisabled      = errors.New("the application is disabled; its members can only read")
	errNoScope          = errors.New("the caller has no access to any application")
	errOtherApplication = errors.New("the caller is confined to another application")
	errNameApplication  = errors.New("name the application")
)

// check says whether the principal may do a to resources of appID, and if not,
// why. It denies by default.
func (p Principal) check(a Action, appID string) error {
	switch {
	case p.Admin:
		return nil
	case p.isUser():
		if p.User.Status != users.Active {
			return errHidden
		}
		for _, m := range p.Memberships {
			if appID != "" && m.ApplicationID == appID {
				return checkMember(a, m)
			}
		}
		return errHidden
	case p.App.ID == "" || p.App.ID != appID:
		return errHidden
	case a == Read || a == Write:
		return nil
	}
	return errRole
}

func checkMember(a Action, m users.Membership) error {
	var ok bool
	switch m.Role {
	case users.Owner:
		ok = a == Read || a == Write || a == Manage
	case users.Editor:
		ok = a == Read || a == Write
	case users.Viewer:
		ok = a == Read
	}
	switch {
	case !ok:
		return errRole
	case a != Read && !m.ApplicationEnabled:
		return errAppDisabled
	}
	return nil
}

// can is check without the reason.
func (p Principal) can(a Action, appID string) bool { return p.check(a, appID) == nil }

// access is check for a resource already loaded: a hidden one is reported as
// notFound, the error its handler gives for one that does not exist.
func (p Principal) access(a Action, appID string, notFound error) error {
	err := p.check(a, appID)
	if errors.Is(err, errHidden) {
		return notFound
	}
	return err
}

// Scope is the application a list or create applies to, or all of them.
type Scope struct {
	all   bool
	appID string
}

// filter is the scope as a domain list filter, where "" means every
// application. A Scope that names nothing must never turn into that.
func (s Scope) filter() string {
	if !s.all && s.appID == "" {
		panic("httpapi: empty scope used as a list filter")
	}
	return s.appID
}

// scope resolves the application a list (Read) or create (Write) applies to.
// Only the admin can get every application, and only for reading. A user must
// name one of theirs. An API key always gets its own: naming another is
// ignored when reading, as it always has been, and an error when writing.
func (p Principal) scope(a Action, requested string) (Scope, error) {
	switch {
	case p.Admin && requested != "":
		return Scope{appID: requested}, nil
	case p.Admin && a == Read:
		return Scope{all: true}, nil
	case p.Admin:
		return Scope{appID: apps.DefaultID}, nil
	case p.isUser():
		if requested == "" {
			return Scope{}, errNameApplication
		}
		if err := p.check(a, requested); err != nil {
			return Scope{}, err
		}
		return Scope{appID: requested}, nil
	case !p.can(a, p.App.ID):
		return Scope{}, errNoScope
	case a != Read && requested != "" && requested != p.App.ID:
		return Scope{}, errOtherApplication
	}
	return Scope{appID: p.App.ID}, nil
}

// writeDenied answers an access error. It returns false for any other error.
func writeDenied(w http.ResponseWriter, err error) bool {
	invalid := func(msg string) {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "one or more fields are invalid", map[string]string{"application_id": msg})
	}
	switch {
	case errors.Is(err, errHidden):
		writeError(w, http.StatusNotFound, "not_found", apps.ErrNotFound.Error(), nil)
	case errors.Is(err, errRole):
		writeError(w, http.StatusForbidden, "insufficient_role", err.Error(), nil)
	case errors.Is(err, errAppDisabled):
		writeError(w, http.StatusForbidden, "application_disabled", err.Error(), nil)
	case errors.Is(err, errNoScope):
		writeError(w, http.StatusForbidden, "forbidden", err.Error(), nil)
	case errors.Is(err, errNameApplication):
		invalid("is required: name one of your applications")
	case errors.Is(err, errOtherApplication):
		invalid("an application can only create resources for itself; omit this field")
	default:
		return false
	}
	return true
}

// listScope resolves the application filter of a list request, from its
// application_id parameter. When it returns false, it has answered.
func listScope(w http.ResponseWriter, r *http.Request) (Scope, bool) {
	s, err := principal(r).scope(Read, r.URL.Query().Get("application_id"))
	return s, !writeDenied(w, err)
}

// createScope resolves the application a new resource belongs to. When it
// returns false, it has answered.
func createScope(w http.ResponseWriter, r *http.Request, requested string) (string, bool) {
	s, err := principal(r).scope(Write, requested)
	return s.appID, !writeDenied(w, err)
}

type principalKey struct{}

func principal(r *http.Request) Principal {
	p, _ := r.Context().Value(principalKey{}).(Principal)
	return p
}

// callerKey holds a *Principal that the request logger reads afterwards.
type callerKey struct{}

// logAttrs says who made a request: by ID only, never a name or an email
// address. It is empty for a request nobody was authenticated for.
func (p Principal) logAttrs() []any {
	switch {
	case p.Admin:
		return []any{"principal", "admin"}
	case p.isUser():
		return []any{"principal", "user", "user_id", p.User.ID}
	case p.App.ID != "":
		return []any{"principal", "application", "application_id", p.App.ID}
	}
	return nil
}

// The session cookie. Browsers accept the __Host- prefix only on a Secure
// cookie for the whole host, so no other site or subdomain can plant one.
const (
	sessionCookie = "__Host-clockwork_session"
	signInCookie  = "__Host-clockwork_signin"
)

// authenticator resolves the caller of a request.
type authenticator struct {
	adminToken []byte
	apps       *apps.Service
	users      *users.Service // nil: no one can sign in
	cookie     string
	csrf       *http.CrossOriginProtection
	log        *slog.Logger
}

// middleware stores the request's Principal in its context, or refuses it.
//
// Only one credential counts. A request with an Authorization header is judged
// by that header alone; a bad token never falls back to the session cookie.
func (a *authenticator) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p Principal
		var ok bool
		if _, has := r.Header["Authorization"]; has {
			p, ok = a.bearer(w, r)
		} else {
			p, ok = a.session(w, r)
		}
		if ok {
			if caller, has := r.Context().Value(callerKey{}).(*Principal); has {
				*caller = p
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
		}
	})
}

// bearer accepts the admin token or an application's API key. When it returns
// false, it has answered.
func (a *authenticator) bearer(w http.ResponseWriter, r *http.Request) (Principal, bool) {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch {
	case !ok || got == "":
		unauthorized(w)
		return Principal{}, false
	case subtle.ConstantTimeCompare([]byte(got), a.adminToken) == 1:
		return Principal{Admin: true}, true
	case !strings.HasPrefix(got, apps.KeyPrefix):
		unauthorized(w)
		return Principal{}, false
	}
	app, err := a.apps.Authenticate(r.Context(), got)
	switch {
	case errors.Is(err, apps.ErrUnauthorized):
		unauthorized(w)
	case errors.Is(err, apps.ErrAppDisabled):
		writeError(w, http.StatusForbidden, "application_disabled", err.Error(), nil)
	case err != nil:
		a.failed(w, r, "api key lookup failed", err)
	default:
		return Principal{App: app}, true
	}
	return Principal{}, false
}

// session accepts a signed-in user's cookie. A browser sends cookies by
// itself, so a request another site caused must be refused here.
func (a *authenticator) session(w http.ResponseWriter, r *http.Request) (Principal, bool) {
	c, err := r.Cookie(a.cookie)
	if err != nil || a.users == nil {
		unauthorized(w)
		return Principal{}, false
	}
	if err := a.csrf.Check(r); err != nil {
		writeError(w, http.StatusForbidden, "cross_origin", "requests from another site are refused", nil)
		return Principal{}, false
	}
	u, ms, err := a.users.Authenticate(r.Context(), c.Value)
	switch {
	case errors.Is(err, users.ErrNoSession):
		unauthorized(w)
		return Principal{}, false
	case err != nil:
		a.failed(w, r, "session lookup failed", err)
		return Principal{}, false
	}
	w.Header().Set("Cache-Control", "private, no-store")
	return Principal{User: u, Memberships: ms}, true
}

func (a *authenticator) failed(w http.ResponseWriter, r *http.Request, msg string, err error) {
	a.log.Error(msg, "err", err, "request_id", middleware.GetReqID(r.Context()))
	writeError(w, http.StatusInternalServerError, "internal", "internal server error", nil)
}

// logout ends the caller's session. For a bearer token there is nothing to end.
func (a *authenticator) logout(w http.ResponseWriter, r *http.Request) {
	if principal(r).isUser() {
		if c, err := r.Cookie(a.cookie); err == nil {
			if err := a.users.EndSession(r.Context(), c.Value); err != nil {
				a.failed(w, r, "ending a session failed", err)
				return
			}
		}
		setCookie(w, a.cookie, "", -1)
	}
	w.WriteHeader(http.StatusNoContent)
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="clockwork"`)
	writeError(w, http.StatusUnauthorized, "unauthorized", "a valid bearer token is required: the admin token or an application API key", nil)
}

// activeOnly rejects a signed-in user the operator has not approved.
func activeOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p := principal(r); p.isUser() && p.User.Status != users.Active {
			writeError(w, http.StatusForbidden, "account_pending", "your account is waiting for the operator's approval", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// adminOnly rejects everyone but the operator.
func adminOnly(next http.Handler) http.Handler {
	return onlyIf(next, func(p Principal) bool { return p.Admin }, "this endpoint requires the admin token")
}

// noAPIKeys rejects application API keys. The handlers check users' roles.
func noAPIKeys(next http.Handler) http.Handler {
	return onlyIf(next, func(p Principal) bool { return p.Admin || p.isUser() }, "this endpoint is not available to API keys")
}

func onlyIf(next http.Handler, ok func(Principal) bool, msg string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ok(principal(r)) {
			writeError(w, http.StatusForbidden, "forbidden", msg, nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}
