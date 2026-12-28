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
)

// Principal is who a request acts as: the operator (admin token) or one application (API key).
type Principal struct {
	Admin bool
	App   apps.Application // set when Admin is false
}

// Action is what a caller wants to do to an application's resources.
type Action int

// The zero Action is deliberately not a valid one.
const (
	Read   Action = iota + 1 // see tasks, executions, monitors and webhooks
	Write                    // create, change, run and delete them
	Manage                   // the application's API keys
)

// can reports whether the principal may do a to resources of appID. It denies
// by default: the zero Principal can do nothing.
func (p Principal) can(a Action, appID string) bool {
	if p.Admin {
		return true
	}
	if p.App.ID == "" || p.App.ID != appID {
		return false
	}
	return a == Read || a == Write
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

var (
	errNoScope          = errors.New("the caller has no access to any application")
	errOtherApplication = errors.New("the caller is confined to another application")
)

// scope resolves the application a list (Read) or create (Write) applies to.
// Only the admin can get every application, and only for reading. An API key
// always gets its own: naming another is ignored when reading, as it always
// has been, and an error when writing.
func (p Principal) scope(a Action, requested string) (Scope, error) {
	switch {
	case p.Admin && requested != "":
		return Scope{appID: requested}, nil
	case p.Admin && a == Read:
		return Scope{all: true}, nil
	case p.Admin:
		return Scope{appID: apps.DefaultID}, nil
	case !p.can(a, p.App.ID):
		return Scope{}, errNoScope
	case a != Read && requested != "" && requested != p.App.ID:
		return Scope{}, errOtherApplication
	}
	return Scope{appID: p.App.ID}, nil
}

// listScope resolves the application filter of a list request, from its
// application_id parameter. When it returns false, it has answered.
func listScope(w http.ResponseWriter, r *http.Request) (Scope, bool) {
	s, err := principal(r).scope(Read, r.URL.Query().Get("application_id"))
	if err != nil {
		writeError(w, http.StatusForbidden, "forbidden", err.Error(), nil)
		return Scope{}, false
	}
	return s, true
}

// createScope resolves the application a new resource belongs to. kind names
// the resource in the error, such as "tasks". When it returns false, it has answered.
func createScope(w http.ResponseWriter, r *http.Request, requested, kind string) (string, bool) {
	s, err := principal(r).scope(Write, requested)
	switch {
	case errors.Is(err, errOtherApplication):
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "one or more fields are invalid",
			map[string]string{"application_id": "an application can only create " + kind + " for itself; omit this field"})
		return "", false
	case err != nil:
		writeError(w, http.StatusForbidden, "forbidden", err.Error(), nil)
		return "", false
	}
	return s.appID, true
}

type principalKey struct{}

func principal(r *http.Request) Principal {
	p, _ := r.Context().Value(principalKey{}).(Principal)
	return p
}

// authenticate accepts either the admin token or an application's API key as a
// bearer token, and stores the resulting Principal in the request context.
func authenticate(adminToken string, keys *apps.Service, log *slog.Logger) func(http.Handler) http.Handler {
	want := []byte(adminToken)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			var p Principal
			switch {
			case !ok || got == "":
				unauthorized(w)
				return
			case subtle.ConstantTimeCompare([]byte(got), want) == 1:
				p = Principal{Admin: true}
			case strings.HasPrefix(got, apps.KeyPrefix):
				app, err := keys.Authenticate(r.Context(), got)
				switch {
				case errors.Is(err, apps.ErrUnauthorized):
					unauthorized(w)
					return
				case errors.Is(err, apps.ErrAppDisabled):
					writeError(w, http.StatusForbidden, "application_disabled", err.Error(), nil)
					return
				case err != nil:
					log.Error("api key lookup failed", "err", err, "request_id", middleware.GetReqID(r.Context()))
					writeError(w, http.StatusInternalServerError, "internal", "internal server error", nil)
					return
				}
				p = Principal{App: app}
			default:
				unauthorized(w)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
		})
	}
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="clockwork"`)
	writeError(w, http.StatusUnauthorized, "unauthorized", "a valid bearer token is required: the admin token or an application API key", nil)
}

// adminOnly rejects application API keys.
func adminOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !principal(r).Admin {
			writeError(w, http.StatusForbidden, "forbidden", "this endpoint requires the admin token", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}
