package main

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/httpx"
	"github.com/zerocool979/olion/pkg/logx"
)

// Handler exposes the Discussion Service public and internal contracts.
type Handler struct {
	cfg    Config
	svc    *Service
	logger *logx.Logger
}

// NewHandler creates the HTTP layer.
func NewHandler(cfg Config, svc *Service, logger *logx.Logger) *Handler {
	return &Handler{cfg: cfg, svc: svc, logger: logger}
}

// Router registers public routes only. Internal routes live on a separate
// listener and are never reachable through the gateway.
func (h *Handler) Router(verifier *authn.Verifier) http.Handler {
	mux := http.NewServeMux()
	optional := func(fn http.HandlerFunc) http.Handler { return authn.OptionalAuth(verifier, fn) }
	required := func(fn http.HandlerFunc) http.Handler { return authn.RequireAuth(verifier, fn) }

	mux.HandleFunc("GET /api/v1/categories", h.categories)
	mux.Handle("GET /api/v1/discussions", optional(h.listDiscussions))
	mux.Handle("POST /api/v1/discussions", required(h.createDiscussion))
	mux.Handle("GET /api/v1/discussions/{id}", optional(h.getDiscussion))
	mux.Handle("PATCH /api/v1/discussions/{id}", required(h.updateDiscussion))
	mux.Handle("DELETE /api/v1/discussions/{id}", required(h.deleteDiscussion))
	mux.Handle("GET /api/v1/discussions/{id}/comments", optional(h.listDiscussionComments))
	mux.Handle("POST /api/v1/discussions/{id}/comments", required(h.createComment))
	mux.Handle("GET /api/v1/comments", optional(h.listComments))
	mux.Handle("PATCH /api/v1/comments/{id}", required(h.updateComment))
	mux.Handle("DELETE /api/v1/comments/{id}", required(h.deleteComment))
	mux.Handle("PUT /api/v1/discussions/{id}/vote", required(h.voteDiscussion))
	mux.Handle("PUT /api/v1/comments/{id}/vote", required(h.voteComment))
	return mux
}

// InternalRouter registers the only two internal endpoints.
func (h *Handler) InternalRouter() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/v1/content/{target_type}/{target_id}", h.internalContent)
	mux.HandleFunc("PUT /internal/v1/content/{target_type}/{target_id}/visibility", h.internalVisibility)
	return internalAuth(h.cfg.InternalKey, mux)
}

// DTOs ---------------------------------------------------------------------

type authorDTO struct {
	PseudonymID string `json:"pseudonym_id"`
	Handle      string `json:"handle"`
}

type categoryRefDTO struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type categoryDTO struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Slug        string         `json:"slug"`
	Description *string        `json:"description"`
	Color       *string        `json:"color"`
	BorderColor *string        `json:"border_color"`
	ParentID    *string        `json:"parent_id"`
	Children    []*categoryDTO `json:"children"`
}

type discussionDTO struct {
	ID           string         `json:"id"`
	Category     categoryRefDTO `json:"category"`
	Title        string         `json:"title"`
	Content      string         `json:"content"`
	Mode         string         `json:"mode"`
	Discipline   string         `json:"discipline"`
	Author       authorDTO      `json:"author"`
	Score        int            `json:"score"`
	CommentCount int            `json:"comment_count"`
	MyVote       int            `json:"my_vote"`
	IsHidden     bool           `json:"is_hidden"`
	CreatedAt    string         `json:"created_at"`
	UpdatedAt    string         `json:"updated_at"`
}

type commentDTO struct {
	ID           string    `json:"id"`
	DiscussionID string    `json:"discussion_id"`
	ParentID     *string   `json:"parent_id"`
	Depth        int       `json:"depth"`
	Author       authorDTO `json:"author"`
	Content      string    `json:"content"`
	Score        int       `json:"score"`
	MyVote       int       `json:"my_vote"`
	IsHidden     bool      `json:"is_hidden"`
	CreatedAt    string    `json:"created_at"`
	UpdatedAt    string    `json:"updated_at"`
}

func toCategoryDTO(n *CategoryNode) *categoryDTO {
	dto := &categoryDTO{
		ID: n.ID, Name: n.Name, Slug: n.Slug, Description: n.Description,
		Color: n.Color, BorderColor: n.BorderColor, ParentID: n.ParentID,
		Children: make([]*categoryDTO, 0, len(n.Children)),
	}
	for _, child := range n.Children {
		dto.Children = append(dto.Children, toCategoryDTO(child))
	}
	return dto
}

func toDiscussionDTO(d DiscussionView) discussionDTO {
	return discussionDTO{
		ID:       d.ID,
		Category: categoryRefDTO{ID: d.CategoryID, Slug: d.CategorySlug, Name: d.CategoryName},
		Title:    d.Title, Content: d.Content, Mode: d.Mode, Discipline: d.Discipline,
		Author: authorDTO{PseudonymID: d.PseudonymID, Handle: d.AuthorHandle},
		Score:  d.Score, CommentCount: d.CommentCount, MyVote: d.MyVote, IsHidden: d.IsHidden,
		CreatedAt: httpx.FormatTime(d.CreatedAt), UpdatedAt: httpx.FormatTime(d.UpdatedAt),
	}
}

func toCommentDTO(c CommentView) commentDTO {
	return commentDTO{
		ID: c.ID, DiscussionID: c.DiscussionID, ParentID: c.ParentID, Depth: c.Depth,
		Author:  authorDTO{PseudonymID: c.PseudonymID, Handle: c.AuthorHandle},
		Content: c.Content, Score: c.Score, MyVote: c.MyVote, IsHidden: c.IsHidden,
		CreatedAt: httpx.FormatTime(c.CreatedAt), UpdatedAt: httpx.FormatTime(c.UpdatedAt),
	}
}

// Requests -----------------------------------------------------------------

type createDiscussionRequest struct {
	CategoryID string `json:"category_id"`
	Title      string `json:"title"`
	Content    string `json:"content"`
	Mode       string `json:"mode"`
	Discipline string `json:"discipline"`
}

type updateDiscussionRequest struct {
	Title      *string `json:"title"`
	Content    *string `json:"content"`
	CategoryID *string `json:"category_id"`
	Mode       *string `json:"mode"`
	Discipline *string `json:"discipline"`
}

type createCommentRequest struct {
	Content  string  `json:"content"`
	ParentID *string `json:"parent_id"`
}

type updateCommentRequest struct {
	Content string `json:"content"`
}

type voteRequest struct {
	Value *int `json:"value"`
}

type visibilityRequest struct {
	Hidden   bool   `json:"hidden"`
	ActionID string `json:"action_id"`
}

// Public handlers ----------------------------------------------------------

func (h *Handler) categories(w http.ResponseWriter, r *http.Request) {
	nodes, appErr := h.svc.ListCategories(r.Context())
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	out := make([]*categoryDTO, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, toCategoryDTO(n))
	}
	httpx.WriteData(w, r, http.StatusOK, out)
}

func (h *Handler) listDiscussions(w http.ResponseWriter, r *http.Request) {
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
	f := DiscussionFilter{
		CategorySlug: r.URL.Query().Get("category"),
		Query:        strings.TrimSpace(r.URL.Query().Get("q")),
		Sort:         r.URL.Query().Get("sort"),
		PseudonymID:  r.URL.Query().Get("pseudonym_id"),
		Visibility:   r.URL.Query().Get("visibility"),
		Limit:        limit,
		Cursor:       Cursor{CreatedAt: cursor.CreatedAt, ID: cursor.ID, Score: cursor.Score},
	}
	id, _ := authn.IdentityFromRequest(r)
	rows, page, appErr := h.svc.ListDiscussions(r.Context(), id, f)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	out := make([]discussionDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDiscussionDTO(row))
	}
	httpx.WritePage(w, r, http.StatusOK, out, page)
}

func (h *Handler) createDiscussion(w http.ResponseWriter, r *http.Request) {
	var req createDiscussionRequest
	if appErr := httpx.DecodeJSON(w, r, &req); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	id, _ := authn.IdentityFromRequest(r)
	d, appErr := h.svc.CreateDiscussion(r.Context(), id, req, httpx.FromRequest(r).TraceID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusCreated, toDiscussionDTO(*d))
}

func (h *Handler) getDiscussion(w http.ResponseWriter, r *http.Request) {
	id, _ := authn.IdentityFromRequest(r)
	d, appErr := h.svc.GetDiscussion(r.Context(), id, r.PathValue("id"))
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, toDiscussionDTO(*d))
}

func (h *Handler) updateDiscussion(w http.ResponseWriter, r *http.Request) {
	var req updateDiscussionRequest
	if appErr := httpx.DecodeJSON(w, r, &req); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	id, _ := authn.IdentityFromRequest(r)
	d, appErr := h.svc.UpdateDiscussion(r.Context(), id, r.PathValue("id"), req, httpx.FromRequest(r).TraceID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, toDiscussionDTO(*d))
}

func (h *Handler) deleteDiscussion(w http.ResponseWriter, r *http.Request) {
	id, _ := authn.IdentityFromRequest(r)
	if appErr := h.svc.DeleteDiscussion(r.Context(), id, r.PathValue("id"), httpx.FromRequest(r).TraceID); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteNoContent(w, r)
}

func (h *Handler) listDiscussionComments(w http.ResponseWriter, r *http.Request) {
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
	id, _ := authn.IdentityFromRequest(r)
	f := CommentFilter{
		Visibility: r.URL.Query().Get("visibility"),
		Limit:      limit,
		Cursor:     Cursor{CreatedAt: cursor.CreatedAt, ID: cursor.ID},
	}
	rows, page, appErr := h.svc.ListDiscussionComments(r.Context(), id, r.PathValue("id"), r.URL.Query().Get("parent_id"), f)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	out := make([]commentDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, toCommentDTO(row))
	}
	httpx.WritePage(w, r, http.StatusOK, out, page)
}

func (h *Handler) createComment(w http.ResponseWriter, r *http.Request) {
	var req createCommentRequest
	if appErr := httpx.DecodeJSON(w, r, &req); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	id, _ := authn.IdentityFromRequest(r)
	c, appErr := h.svc.CreateComment(r.Context(), id, r.PathValue("id"), req, httpx.FromRequest(r).TraceID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusCreated, toCommentDTO(*c))
}

func (h *Handler) listComments(w http.ResponseWriter, r *http.Request) {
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
	id, _ := authn.IdentityFromRequest(r)
	f := CommentFilter{
		PseudonymID: r.URL.Query().Get("pseudonym_id"),
		Visibility:  r.URL.Query().Get("visibility"),
		Limit:       limit,
		Cursor:      Cursor{CreatedAt: cursor.CreatedAt, ID: cursor.ID},
	}
	rows, page, appErr := h.svc.ListComments(r.Context(), id, f)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	out := make([]commentDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, toCommentDTO(row))
	}
	httpx.WritePage(w, r, http.StatusOK, out, page)
}

func (h *Handler) updateComment(w http.ResponseWriter, r *http.Request) {
	var req updateCommentRequest
	if appErr := httpx.DecodeJSON(w, r, &req); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	id, _ := authn.IdentityFromRequest(r)
	c, appErr := h.svc.UpdateComment(r.Context(), id, r.PathValue("id"), req, httpx.FromRequest(r).TraceID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, toCommentDTO(*c))
}

func (h *Handler) deleteComment(w http.ResponseWriter, r *http.Request) {
	id, _ := authn.IdentityFromRequest(r)
	if appErr := h.svc.DeleteComment(r.Context(), id, r.PathValue("id"), httpx.FromRequest(r).TraceID); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteNoContent(w, r)
}

func (h *Handler) voteDiscussion(w http.ResponseWriter, r *http.Request) {
	h.vote(w, r, "DISCUSSION")
}

func (h *Handler) voteComment(w http.ResponseWriter, r *http.Request) {
	h.vote(w, r, "COMMENT")
}

func (h *Handler) vote(w http.ResponseWriter, r *http.Request, targetType string) {
	var req voteRequest
	if appErr := httpx.DecodeJSON(w, r, &req); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	if req.Value == nil {
		httpx.WriteError(w, r, httpx.ValidationFailed(httpx.FieldError{Field: "value", Issue: "REQUIRED", Message: "Nilai vote wajib diisi."}))
		return
	}
	id, _ := authn.IdentityFromRequest(r)
	var result *VoteResult
	var appErr *httpx.Error
	if targetType == "DISCUSSION" {
		result, appErr = h.svc.VoteDiscussion(r.Context(), id, r.PathValue("id"), *req.Value, httpx.FromRequest(r).TraceID)
	} else {
		result, appErr = h.svc.VoteComment(r.Context(), id, r.PathValue("id"), *req.Value, httpx.FromRequest(r).TraceID)
	}
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, result)
}

// Internal handlers --------------------------------------------------------

func (h *Handler) internalContent(w http.ResponseWriter, r *http.Request) {
	snap, appErr := h.svc.InternalContent(r.Context(), r.PathValue("target_type"), r.PathValue("target_id"))
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, snap)
}

func (h *Handler) internalVisibility(w http.ResponseWriter, r *http.Request) {
	var req visibilityRequest
	if appErr := httpx.DecodeJSON(w, r, &req); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	if appErr := h.svc.SetVisibility(r.Context(), r.PathValue("target_type"), r.PathValue("target_id"), req.Hidden, req.ActionID); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, map[string]any{
		"target_type": strings.ToUpper(r.PathValue("target_type")),
		"target_id":   r.PathValue("target_id"),
		"is_hidden":   req.Hidden,
		"action_id":   req.ActionID,
	})
}

func internalAuth(key string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("X-Internal-Key")
		if key == "" || subtle.ConstantTimeCompare([]byte(got), []byte(key)) != 1 {
			httpx.WriteError(w, r, httpx.Unauthenticated("Internal key tidak valid."))
			return
		}
		next.ServeHTTP(w, r)
	})
}
