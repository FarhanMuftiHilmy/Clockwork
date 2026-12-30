package httpapi

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/farhan-hilmy/clockwork/internal/apps"
	"github.com/farhan-hilmy/clockwork/internal/users"
)

// userHandlers manage user accounts, which is admin-only, and the members of
// an application, which its owners do too.
type userHandlers struct {
	svc   *users.Service
	uiURL string // for invitation links
	apps  *apps.Service
	tasks *taskHandlers // shared access and internal-error handling
}

func (h *userHandlers) list(w http.ResponseWriter, r *http.Request) {
	st := users.Status(r.URL.Query().Get("status"))
	if st != "" && !users.ValidStatus(st) {
		writeError(w, http.StatusBadRequest, "invalid_parameter", "status must be pending, active, rejected or disabled", nil)
		return
	}
	list, err := h.svc.List(r.Context(), st)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": list})
}

func (h *userHandlers) approve(w http.ResponseWriter, r *http.Request) {
	u, err := h.svc.Approve(r.Context(), chi.URLParam(r, "id"))
	h.answer(w, r, u, err)
}

func (h *userHandlers) reject(w http.ResponseWriter, r *http.Request) {
	u, err := h.svc.Reject(r.Context(), chi.URLParam(r, "id"))
	h.answer(w, r, u, err)
}

func (h *userHandlers) update(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Enabled == nil {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "one or more fields are invalid", map[string]string{"enabled": "is required"})
		return
	}
	u, err := h.svc.SetEnabled(r.Context(), chi.URLParam(r, "id"), *in.Enabled)
	h.answer(w, r, u, err)
}

func (h *userHandlers) answer(w http.ResponseWriter, r *http.Request, u users.User, err error) {
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (h *userHandlers) delete(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Delete(r.Context(), chi.URLParam(r, "id")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *userHandlers) members(w http.ResponseWriter, r *http.Request) {
	id, ok := allowedApp(w, r, Read)
	if !ok {
		return
	}
	if _, err := h.apps.Get(r.Context(), id); err != nil { // the admin may name any application
		h.fail(w, r, err)
		return
	}
	list, err := h.svc.Members(r.Context(), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": list})
}

func (h *userHandlers) setRole(w http.ResponseWriter, r *http.Request) {
	id, ok := allowedApp(w, r, Manage)
	if !ok {
		return
	}
	var in struct {
		Role users.Role `json:"role"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := h.svc.SetRole(r.Context(), id, chi.URLParam(r, "userID"), in.Role); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeMember lets an owner remove anyone, and any member leave.
func (h *userHandlers) removeMember(w http.ResponseWriter, r *http.Request) {
	userID, need := chi.URLParam(r, "userID"), Manage
	if p := principal(r); p.isUser() && p.User.ID == userID {
		need = Read
	}
	id, ok := allowedApp(w, r, need)
	if !ok {
		return
	}
	if err := h.svc.RemoveMember(r.Context(), id, userID); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *userHandlers) appInvitations(w http.ResponseWriter, r *http.Request) {
	if id, ok := allowedApp(w, r, Manage); ok {
		h.listInvitations(w, r, id)
	}
}

func (h *userHandlers) invitations(w http.ResponseWriter, r *http.Request) {
	h.listInvitations(w, r, "")
}

func (h *userHandlers) listInvitations(w http.ResponseWriter, r *http.Request, appID string) {
	list, err := h.svc.Invitations(r.Context(), appID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invitations": list})
}

func (h *userHandlers) inviteToApp(w http.ResponseWriter, r *http.Request) {
	id, ok := allowedApp(w, r, Manage)
	if !ok {
		return
	}
	var in struct {
		Role users.Role `json:"role"`
	}
	if decodeJSON(w, r, &in) {
		h.createInvitation(w, r, id, in.Role)
	}
}

func (h *userHandlers) invite(w http.ResponseWriter, r *http.Request) {
	h.createInvitation(w, r, "", "")
}

// createInvitation returns the link exactly once. The token follows a #, so a
// browser never sends it to a server or in a Referer header.
func (h *userHandlers) createInvitation(w http.ResponseWriter, r *http.Request, appID string, role users.Role) {
	inv, err := h.svc.Invite(r.Context(), appID, role, principal(r).User.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if h.uiURL != "" {
		inv.URL = h.uiURL + "/invite#" + inv.Token
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, inv)
}

func (h *userHandlers) revokeAppInvitation(w http.ResponseWriter, r *http.Request) {
	if id, ok := allowedApp(w, r, Manage); ok {
		h.revoke(w, r, id)
	}
}

func (h *userHandlers) revokeInvitation(w http.ResponseWriter, r *http.Request) { h.revoke(w, r, "") }

func (h *userHandlers) revoke(w http.ResponseWriter, r *http.Request, appID string) {
	if err := h.svc.RevokeInvitation(r.Context(), appID, chi.URLParam(r, "invitationID")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// acceptInvitation is for someone already signed in, approved or not. A new
// person's invitation travels through the sign-in instead.
func (h *userHandlers) acceptInvitation(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.isUser() {
		writeError(w, http.StatusForbidden, "forbidden", "only a signed-in user can accept an invitation", nil)
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := h.svc.AcceptInvitation(r.Context(), p.User.ID, in.Token); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *userHandlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, users.ErrNotFound), errors.Is(err, users.ErrMemberNotFound), errors.Is(err, apps.ErrNotFound),
		errors.Is(err, users.ErrAppNotFound), errors.Is(err, users.ErrInvitationNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error(), nil)
	case errors.Is(err, users.ErrLastOwner):
		writeError(w, http.StatusConflict, "last_owner", err.Error(), nil)
	case errors.Is(err, users.ErrInvitation):
		writeError(w, http.StatusConflict, "invitation_invalid", err.Error(), nil)
	case errors.Is(err, users.ErrRefused):
		writeError(w, http.StatusForbidden, "forbidden", err.Error(), nil)
	case errors.Is(err, users.ErrState), errors.Is(err, users.ErrNoMembers):
		writeError(w, http.StatusConflict, "conflict", err.Error(), nil)
	case errors.Is(err, users.ErrRole):
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "one or more fields are invalid", map[string]string{"role": err.Error()})
	default:
		h.tasks.internal(w, r, err)
	}
}
