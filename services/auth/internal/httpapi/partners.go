package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/services/auth/internal/db"
	"github.com/priyadarshi7/eventx/services/auth/internal/service"
)

// PartnerService is what the partner-application handlers need.
type PartnerService interface {
	Apply(ctx context.Context, userID uuid.UUID, orgName, kind string, note *string) (db.PartnerApplication, error)
	Mine(ctx context.Context, userID uuid.UUID) ([]db.PartnerApplication, error)
	ListByStatus(ctx context.Context, status string) ([]db.ListApplicationsByStatusRow, error)
	Decide(ctx context.Context, appID, adminID uuid.UUID, approve bool, note *string) (db.PartnerApplication, error)
	List(ctx context.Context) ([]db.ListPartnersRow, error)
	Revoke(ctx context.Context, userID uuid.UUID) error
}

// partnerRoutes are mounted only when Deps.Partners is set.
func (h *Handler) partnerRoutes(r chi.Router) {
	auth := RequireAuth(h.tokens, h.denylist)
	r.With(auth).Post("/partner-applications", h.applyPartner)
	r.With(auth).Get("/partner-applications/mine", h.myApplications)
	r.With(auth, requireAdmin).Get("/admin/partner-applications", h.listApplications)
	r.With(auth, requireAdmin).Post("/admin/partner-applications/{id}/decision", h.decideApplication)
	r.With(auth, requireAdmin).Get("/admin/partners", h.listPartners)
	r.With(auth, requireAdmin).Post("/admin/partners/{id}/revoke", h.revokePartner)
}

// requireAdmin runs after RequireAuth. The role comes from the signed token.
func requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := ClaimsFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
			return
		}
		if c.Role != "admin" {
			writeError(w, http.StatusForbidden, "forbidden", "admin role required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func claimsUserID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	c, ok := ClaimsFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
		return uuid.Nil, false
	}
	id, err := uuid.Parse(c.Subject)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
		return uuid.Nil, false
	}
	return id, true
}

type applyRequest struct {
	OrgName string  `json:"org_name"`
	Kind    string  `json:"kind"`
	Note    *string `json:"note"`
}

func (h *Handler) applyPartner(w http.ResponseWriter, r *http.Request) {
	uid, ok := claimsUserID(w, r)
	if !ok {
		return
	}
	var req applyRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	app, err := h.partners.Apply(r.Context(), uid, req.OrgName, req.Kind, req.Note)
	switch {
	case errors.Is(err, service.ErrInvalidApplication):
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "org_name is required and kind must be theatre or organiser")
	case errors.Is(err, service.ErrNotApplicable):
		writeError(w, http.StatusConflict, "not_applicable", "only regular users can apply")
	case errors.Is(err, service.ErrApplicationPending):
		writeError(w, http.StatusConflict, "already_pending", "you already have a pending application")
	case err != nil:
		slog.Error("apply partner", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		writeJSON(w, http.StatusCreated, app)
	}
}

func (h *Handler) myApplications(w http.ResponseWriter, r *http.Request) {
	uid, ok := claimsUserID(w, r)
	if !ok {
		return
	}
	apps, err := h.partners.Mine(r.Context(), uid)
	if err != nil {
		slog.Error("list my applications", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if apps == nil {
		apps = []db.PartnerApplication{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": apps})
}

func (h *Handler) listApplications(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "pending"
	}
	if status != "pending" && status != "approved" && status != "rejected" {
		writeError(w, http.StatusBadRequest, "invalid_status", "status must be pending, approved or rejected")
		return
	}
	apps, err := h.partners.ListByStatus(r.Context(), status)
	if err != nil {
		slog.Error("list applications", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if apps == nil {
		apps = []db.ListApplicationsByStatusRow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": apps})
}

type decisionRequest struct {
	Approve *bool   `json:"approve"` // pointer: "missing" must differ from false
	Note    *string `json:"note"`
}

func (h *Handler) decideApplication(w http.ResponseWriter, r *http.Request) {
	adminID, ok := claimsUserID(w, r)
	if !ok {
		return
	}
	appID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	var req decisionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Approve == nil {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "approve (true or false) is required")
		return
	}
	app, err := h.partners.Decide(r.Context(), appID, adminID, *req.Approve, req.Note)
	switch {
	case errors.Is(err, service.ErrApplicationNotFound):
		writeError(w, http.StatusNotFound, "not_found", "application not found")
	case errors.Is(err, service.ErrApplicationDecided):
		writeError(w, http.StatusConflict, "already_decided", "application was already decided")
	case errors.Is(err, service.ErrInvalidApplication):
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "note is too long")
	case err != nil:
		slog.Error("decide application", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		writeJSON(w, http.StatusOK, app)
	}
}

func (h *Handler) listPartners(w http.ResponseWriter, r *http.Request) {
	rows, err := h.partners.List(r.Context())
	if err != nil {
		slog.Error("list partners", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if rows == nil {
		rows = []db.ListPartnersRow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": rows})
}

// revokePartner takes the partner role back. The access token already issued keeps its
// role until it expires (<= 15 minutes); refreshing is no longer possible.
func (h *Handler) revokePartner(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	switch err := h.partners.Revoke(r.Context(), id); {
	case errors.Is(err, service.ErrNotPartner):
		writeError(w, http.StatusNotFound, "not_found", "partner not found")
	case err != nil:
		slog.Error("revoke partner", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
