package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/farhan-hilmy/clockwork/internal/tasks"
	"github.com/farhan-hilmy/clockwork/internal/webhooks"
)

type taskHandlers struct {
	svc *tasks.Service
	log *slog.Logger
}

// shellForbidden is returned when an application tries to use the shell runner.
// Shell tasks run arbitrary commands on the Clockwork host, so only the operator may create them.
var shellForbidden = &tasks.ValidationError{Fields: map[string]string{"runner.type": "applications cannot use the shell runner"}}

func (h *taskHandlers) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scope, ok := listScope(w, r)
	if !ok {
		return
	}
	p := tasks.ListParams{
		ApplicationID: scope.filter(),
		Query:         q.Get("q"),
		Cursor:        q.Get("cursor"),
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			writeError(w, http.StatusBadRequest, "invalid_parameter", "limit must be an integer between 1 and 200", nil)
			return
		}
		p.Limit = n
	}
	switch rt := tasks.RunnerType(q.Get("runner")); rt {
	case "":
	case tasks.RunnerHTTP, tasks.RunnerShell:
		p.RunnerType = rt
	default:
		writeError(w, http.StatusBadRequest, "invalid_parameter", "runner must be http or shell", nil)
		return
	}
	if v := q.Get("enabled"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_parameter", "enabled must be true or false", nil)
			return
		}
		p.Enabled = &b
	}
	page, err := h.svc.List(r.Context(), p)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *taskHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in tasks.CreateInput
	if !decodeJSON(w, r, &in) {
		return
	}
	appID, ok := createScope(w, r, in.ApplicationID)
	if !ok {
		return
	}
	in.ApplicationID = appID
	if !principal(r).Admin && in.Runner.Type == tasks.RunnerShell {
		h.fail(w, r, shellForbidden)
		return
	}
	t, err := h.svc.Create(r.Context(), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/tasks/"+t.ID)
	writeJSON(w, http.StatusCreated, t)
}

// allowed loads a task and checks the caller may do a to it. A task of another
// application is reported as not found, so its existence does not leak.
func (h *taskHandlers) allowed(w http.ResponseWriter, r *http.Request, a Action) (tasks.Task, bool) {
	t, err := h.svc.Get(r.Context(), chi.URLParam(r, "id"))
	if err == nil {
		err = principal(r).access(a, t.ApplicationID, tasks.ErrNotFound)
	}
	if err != nil {
		h.fail(w, r, err)
		return tasks.Task{}, false
	}
	return t, true
}

func (h *taskHandlers) get(w http.ResponseWriter, r *http.Request) {
	if t, ok := h.allowed(w, r, Read); ok {
		writeJSON(w, http.StatusOK, t)
	}
}

func (h *taskHandlers) update(w http.ResponseWriter, r *http.Request) {
	var in tasks.UpdateInput
	if !decodeJSON(w, r, &in) {
		return
	}
	t, ok := h.allowed(w, r, Write)
	if !ok {
		return
	}
	if !principal(r).Admin && in.Runner.Set && in.Runner.Value.Type == tasks.RunnerShell {
		h.fail(w, r, shellForbidden)
		return
	}
	t, err := h.svc.Update(r.Context(), t.ID, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *taskHandlers) setEnabled(enabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t, ok := h.allowed(w, r, Write)
		if !ok {
			return
		}
		t, err := h.svc.SetEnabled(r.Context(), t.ID, enabled)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, t)
	}
}

func (h *taskHandlers) delete(w http.ResponseWriter, r *http.Request) {
	t, ok := h.allowed(w, r, Write)
	if !ok {
		return
	}
	if err := h.svc.Delete(r.Context(), t.ID); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// fail maps domain errors to HTTP responses.
func (h *taskHandlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	if ve, ok := tasks.IsValidation(err); ok {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "one or more fields are invalid", ve.Fields)
		return
	}
	switch {
	case errors.Is(err, tasks.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error(), nil)
	case errors.Is(err, tasks.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", err.Error(), nil)
	case errors.Is(err, tasks.ErrLimit), errors.Is(err, webhooks.ErrLimit):
		writeError(w, http.StatusConflict, "limit_reached", err.Error(), nil)
	default:
		h.internal(w, r, err)
	}
}

// internal ends every handler's error mapping: access errors, which are common
// to all of them, and otherwise a logged 500.
func (h *taskHandlers) internal(w http.ResponseWriter, r *http.Request, err error) {
	if writeDenied(w, err) {
		return
	}
	h.log.Error("request failed", "err", err, "path", logPath(r.URL.Path), "request_id", middleware.GetReqID(r.Context()))
	writeError(w, http.StatusInternalServerError, "internal", "internal server error", nil)
}
