package main

import (
	"net/http"
	"strings"

	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/httpx"
	"github.com/zerocool979/olion/pkg/logx"
)

// Handler exposes the Moderation Service HTTP contract.
type Handler struct {
	cfg    Config
	svc    *Service
	logger *logx.Logger
}

// NewHandler creates the HTTP layer.
func NewHandler(cfg Config, svc *Service, logger *logx.Logger) *Handler {
	return &Handler{cfg: cfg, svc: svc, logger: logger}
}

// Router registers every public moderation route. The gateway applies the
// same role check first; the service verifies it again.
func (h *Handler) Router(verifier *authn.Verifier) http.Handler {
	mux := http.NewServeMux()
	moderator := func(fn http.HandlerFunc) http.Handler {
		return authn.RequireAuth(verifier, authn.RequireRole(authn.RoleModerator, fn))
	}
	mux.Handle("POST /api/v1/reports", authn.RequireAuth(verifier, http.HandlerFunc(h.createReport)))
	mux.Handle("GET /api/v1/moderation/reports", moderator(h.listReports))
	mux.Handle("GET /api/v1/moderation/reports/{id}", moderator(h.getReport))
	mux.Handle("POST /api/v1/moderation/actions", moderator(h.createAction))
	mux.Handle("POST /api/v1/moderation/reports/{id}/resolve", moderator(h.resolveReport))
	mux.Handle("GET /api/v1/moderation/actions", moderator(h.listActions))
	return mux
}

// DTOs ---------------------------------------------------------------------

type reportDTO struct {
	ID             string  `json:"id"`
	TargetType     string  `json:"target_type"`
	TargetID       string  `json:"target_id"`
	TargetExcerpt  string  `json:"target_excerpt"`
	ReasonCode     string  `json:"reason_code"`
	Detail         *string `json:"detail"`
	Status         string  `json:"status"`
	ResolutionNote *string `json:"resolution_note"`
	CreatedAt      string  `json:"created_at"`
	ResolvedAt     *string `json:"resolved_at"`
}

type moderatorDTO struct {
	PseudonymID string `json:"pseudonym_id"`
	Handle      string `json:"handle"`
}

type actionDTO struct {
	ID         string       `json:"id"`
	ActionType string       `json:"action_type"`
	TargetType string       `json:"target_type"`
	TargetID   string       `json:"target_id"`
	ReportID   *string      `json:"report_id"`
	ReasonCode *string      `json:"reason_code"`
	Note       *string      `json:"note"`
	Moderator  moderatorDTO `json:"moderator"`
	CreatedAt  string       `json:"created_at"`
}

func toReportDTO(r Report) reportDTO {
	dto := reportDTO{
		ID: r.ID, TargetType: r.TargetType, TargetID: r.TargetID, TargetExcerpt: r.TargetExcerpt,
		ReasonCode: r.ReasonCode, Detail: r.Detail, Status: r.Status, ResolutionNote: r.ResolutionNote,
		CreatedAt: httpx.FormatTime(r.CreatedAt),
	}
	if r.ResolvedAt != nil {
		s := httpx.FormatTime(*r.ResolvedAt)
		dto.ResolvedAt = &s
	}
	return dto
}

func toActionDTO(a Action) actionDTO {
	return actionDTO{
		ID: a.ID, ActionType: a.ActionType, TargetType: a.TargetType, TargetID: a.TargetID,
		ReportID: a.ReportID, ReasonCode: a.ReasonCode, Note: a.Note,
		Moderator: moderatorDTO{PseudonymID: a.ModeratorPseudonymID, Handle: a.ModeratorHandle},
		CreatedAt: httpx.FormatTime(a.CreatedAt),
	}
}

// Requests -----------------------------------------------------------------

type createReportRequest struct {
	TargetType string  `json:"target_type"`
	TargetID   string  `json:"target_id"`
	ReasonCode string  `json:"reason_code"`
	Detail     *string `json:"detail"`
}

type createActionRequest struct {
	ActionType string  `json:"action_type"`
	TargetType string  `json:"target_type"`
	TargetID   string  `json:"target_id"`
	ReasonCode string  `json:"reason_code"`
	Note       *string `json:"note"`
	ReportID   *string `json:"report_id"`
	// ActionID is the idempotency key. It may also be supplied through the
	// Idempotency-Key header for clients that prefer a header-based key.
	ActionID *string `json:"action_id"`
}

type resolveReportRequest struct {
	Resolution string  `json:"resolution"`
	Note       *string `json:"note"`
}

// Handlers -----------------------------------------------------------------

func (h *Handler) createReport(w http.ResponseWriter, r *http.Request) {
	var req createReportRequest
	if appErr := httpx.DecodeJSON(w, r, &req); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	id, _ := authn.IdentityFromRequest(r)
	report, appErr := h.svc.CreateReport(r.Context(), id, req, httpx.FromRequest(r).TraceID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusCreated, toReportDTO(*report))
}

func (h *Handler) listReports(w http.ResponseWriter, r *http.Request) {
	limit, appErr := httpx.ParseLimit(r.URL.Query())
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	cursor, appErr := httpx.ParseCursor(r.URL.Query())
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	f := ReportFilter{
		Status:     r.URL.Query().Get("status"),
		TargetType: r.URL.Query().Get("target_type"),
		Limit:      limit,
		Cursor:     Cursor{CreatedAt: cursor.CreatedAt, ID: cursor.ID},
	}
	rows, page, appErr := h.svc.ListReports(r.Context(), f)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	out := make([]reportDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, toReportDTO(row))
	}
	httpx.WritePage(w, r, http.StatusOK, out, page)
}

func (h *Handler) getReport(w http.ResponseWriter, r *http.Request) {
	report, appErr := h.svc.GetReport(r.Context(), r.PathValue("id"))
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, toReportDTO(*report))
}

func (h *Handler) createAction(w http.ResponseWriter, r *http.Request) {
	var req createActionRequest
	if appErr := httpx.DecodeJSON(w, r, &req); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	if req.ActionID == nil || strings.TrimSpace(*req.ActionID) == "" {
		if key := strings.TrimSpace(r.Header.Get("Idempotency-Key")); key != "" {
			req.ActionID = &key
		}
	}
	id, _ := authn.IdentityFromRequest(r)
	action, appErr := h.svc.CreateAction(r.Context(), id, req, httpx.FromRequest(r).TraceID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusCreated, toActionDTO(*action))
}

func (h *Handler) resolveReport(w http.ResponseWriter, r *http.Request) {
	var req resolveReportRequest
	if appErr := httpx.DecodeJSON(w, r, &req); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	id, _ := authn.IdentityFromRequest(r)
	report, action, appErr := h.svc.ResolveReport(r.Context(), id, r.PathValue("id"), req, httpx.FromRequest(r).TraceID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, map[string]any{
		"report": toReportDTO(*report),
		"action": toActionDTO(*action),
	})
}

func (h *Handler) listActions(w http.ResponseWriter, r *http.Request) {
	limit, appErr := httpx.ParseLimit(r.URL.Query())
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	cursor, appErr := httpx.ParseCursor(r.URL.Query())
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	f := ActionFilter{
		TargetType: r.URL.Query().Get("target_type"),
		TargetID:   r.URL.Query().Get("target_id"),
		ActionType: r.URL.Query().Get("action_type"),
		Limit:      limit,
		Cursor:     Cursor{CreatedAt: cursor.CreatedAt, ID: cursor.ID},
	}
	rows, page, appErr := h.svc.ListActions(r.Context(), f)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	out := make([]actionDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, toActionDTO(row))
	}
	httpx.WritePage(w, r, http.StatusOK, out, page)
}
