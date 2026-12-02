package main

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/httpx"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/outbox"
)

// Service implements the Discussion Service business rules.
type Service struct {
	cfg    Config
	store  *Store
	outbox *outbox.Writer
	logger *logx.Logger
}

// NewService wires the service.
func NewService(cfg Config, store *Store, writer *outbox.Writer, logger *logx.Logger) *Service {
	return &Service{cfg: cfg, store: store, outbox: writer, logger: logger}
}

var (
	validModes       = map[string]bool{"INFORMATIF": true, "KLARIFIKATIF": true, "EKSPLORATIF": true, "EVALUATIF": true, "ARGUMENTATIF": true, "PRAKTIS": true}
	validDisciplines = map[string]bool{"BEBAS": true, "RASIONAL": true, "AKADEMIK": true, "PROFESIONAL": true}
)

func isStaff(role string) bool { return authn.HasRole(role, authn.RoleModerator) }
func isAdmin(role string) bool { return role == authn.RoleAdmin }

func validUUID(id string) bool {
	_, err := uuid.Parse(id)
	return err == nil
}

// Categories ---------------------------------------------------------------

// ListCategories returns the category tree.
func (s *Service) ListCategories(ctx context.Context) ([]*CategoryNode, *httpx.Error) {
	list, err := s.store.ListCategories(ctx)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	nodes := make(map[string]*CategoryNode, len(list))
	for _, c := range list {
		c := c
		nodes[c.ID] = &CategoryNode{Category: c, Children: []*CategoryNode{}}
	}
	roots := make([]*CategoryNode, 0, len(list))
	for _, c := range list {
		node := nodes[c.ID]
		if c.ParentID != nil {
			if parent, ok := nodes[*c.ParentID]; ok {
				parent.Children = append(parent.Children, node)
				continue
			}
		}
		roots = append(roots, node)
	}
	sort.SliceStable(roots, func(i, j int) bool { return roots[i].Name < roots[j].Name })
	return roots, nil
}

// Discussions --------------------------------------------------------------

// ListDiscussions returns a cursor page.
func (s *Service) ListDiscussions(ctx context.Context, id authn.Identity, f DiscussionFilter) ([]DiscussionView, httpx.Page, *httpx.Error) {
	if f.Sort == "" {
		f.Sort = "recent"
	}
	if f.Visibility == "" {
		f.Visibility = "visible"
	}
	if f.Sort != "recent" && f.Sort != "top" {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "sort", Issue: "INVALID", Message: "Sort harus recent atau top."})
	}
	if f.Visibility != "visible" && f.Visibility != "hidden" {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "visibility", Issue: "INVALID", Message: "Visibility harus visible atau hidden."})
	}
	if f.Visibility == "hidden" && !isStaff(id.Role) {
		return nil, httpx.Page{}, httpx.Forbidden("Anda tidak memiliki izin untuk melihat konten tersembunyi.")
	}
	if len([]rune(f.Query)) > 200 {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "q", Issue: "TOO_LONG", Message: "Pencarian maksimal 200 karakter."})
	}
	if f.PseudonymID != "" && !validUUID(f.PseudonymID) {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "pseudonym_id", Issue: "INVALID", Message: "pseudonym_id tidak valid."})
	}
	if f.Sort == "top" && f.Cursor.ID != "" && f.Cursor.Score == nil {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "cursor", Issue: "INVALID", Message: "Cursor tidak valid. Ulangi dari awal."})
	}
	f.ViewerID = id.UserID
	f.Staff = isStaff(id.Role)
	rows, err := s.store.ListDiscussions(ctx, f)
	if err != nil {
		return nil, httpx.Page{}, httpx.Internal(err)
	}
	page, rows := httpx.PageFromRows(rows, f.Limit, func(d DiscussionView) httpx.Cursor {
		c := httpx.Cursor{CreatedAt: d.CreatedAt, ID: d.ID}
		if f.Sort == "top" {
			score := int64(d.Score)
			c.Score = &score
		}
		return c
	})
	return rows, page, nil
}

// GetDiscussion returns one discussion or a contract-shaped 404.
func (s *Service) GetDiscussion(ctx context.Context, id authn.Identity, discussionID string) (*DiscussionView, *httpx.Error) {
	if !validUUID(discussionID) {
		return nil, httpx.NotFound("Diskusi tidak ditemukan.")
	}
	d, err := s.store.GetDiscussion(ctx, discussionID, id.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("Diskusi tidak ditemukan.")
		}
		return nil, httpx.Internal(err)
	}
	if d.DeletedAt != nil || (d.IsHidden && !isStaff(id.Role)) {
		return nil, httpx.NotFound("Diskusi tidak ditemukan.")
	}
	return d, nil
}

// CreateDiscussion validates, inserts and emits discussion.created.
func (s *Service) CreateDiscussion(ctx context.Context, id authn.Identity, req createDiscussionRequest, traceID string) (*DiscussionView, *httpx.Error) {
	title := strings.TrimSpace(req.Title)
	content := strings.TrimSpace(req.Content)
	var details []httpx.FieldError
	if !validUUID(req.CategoryID) {
		details = append(details, httpx.FieldError{Field: "category_id", Issue: "REQUIRED", Message: "Kategori wajib dipilih."})
	}
	if n := len([]rune(title)); n < 5 || n > 200 {
		details = append(details, httpx.FieldError{Field: "title", Issue: "LENGTH", Message: "Judul harus 5 sampai 200 karakter."})
	}
	if n := len([]rune(content)); n < 10 || n > 20000 {
		details = append(details, httpx.FieldError{Field: "content", Issue: "LENGTH", Message: "Konten harus 10 sampai 20.000 karakter."})
	}
	if !validModes[req.Mode] {
		details = append(details, httpx.FieldError{Field: "mode", Issue: "INVALID", Message: "Mode tidak valid."})
	}
	if !validDisciplines[req.Discipline] {
		details = append(details, httpx.FieldError{Field: "discipline", Issue: "INVALID", Message: "Disiplin tidak valid."})
	}
	if len(details) > 0 {
		return nil, httpx.ValidationFailed(details...)
	}
	category, err := s.store.GetCategoryByID(ctx, req.CategoryID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.ValidationFailed(httpx.FieldError{Field: "category_id", Issue: "NOT_FOUND", Message: "Kategori tidak ditemukan."})
		}
		return nil, httpx.Internal(err)
	}
	now := time.Now().UTC()
	discussionID, err := newID()
	if err != nil {
		return nil, httpx.Internal(err)
	}
	d := Discussion{
		ID: discussionID, CategoryID: category.ID, AuthorID: id.UserID, AuthorRef: id.ActorRef,
		PseudonymID: id.PseudonymID, AuthorHandle: id.PseudonymHandle, Title: title, Content: content,
		Mode: req.Mode, Discipline: req.Discipline, CreatedAt: now, UpdatedAt: now,
	}
	event, err := outbox.Build("discussion.created", outbox.ProducerDiscussion, "discussion", discussionID,
		id.ActorRef, traceID, map[string]any{
			"discussion_id": discussionID, "pseudonym_id": id.PseudonymID,
			"category_id": category.ID, "category_slug": category.Slug,
			"mode": req.Mode, "discipline": req.Discipline,
			"title_length": len([]rune(title)), "content_length": len([]rune(content)),
		}, now)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	if err := s.store.WithTx(ctx, func(tx pgxTx) error {
		if err := s.store.InsertDiscussion(ctx, tx, d); err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	}); err != nil {
		return nil, httpx.Internal(err)
	}
	view, err := s.store.GetDiscussion(ctx, discussionID, id.UserID)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	return view, nil
}

// UpdateDiscussion updates owner-editable fields and emits discussion.updated
// with the changed field names only.
func (s *Service) UpdateDiscussion(ctx context.Context, id authn.Identity, discussionID string, req updateDiscussionRequest, traceID string) (*DiscussionView, *httpx.Error) {
	if !validUUID(discussionID) {
		return nil, httpx.NotFound("Diskusi tidak ditemukan.")
	}
	current, err := s.store.GetDiscussion(ctx, discussionID, id.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("Diskusi tidak ditemukan.")
		}
		return nil, httpx.Internal(err)
	}
	if current.DeletedAt != nil || (current.IsHidden && !isStaff(id.Role)) {
		return nil, httpx.NotFound("Diskusi tidak ditemukan.")
	}
	if current.AuthorID != id.UserID {
		return nil, httpx.Forbidden("Anda hanya dapat mengubah diskusi milik sendiri.")
	}

	var details []httpx.FieldError
	var title, content, categoryID, mode, discipline *string
	if req.Title != nil {
		v := strings.TrimSpace(*req.Title)
		if n := len([]rune(v)); n < 5 || n > 200 {
			details = append(details, httpx.FieldError{Field: "title", Issue: "LENGTH", Message: "Judul harus 5 sampai 200 karakter."})
		}
		title = &v
	}
	if req.Content != nil {
		v := strings.TrimSpace(*req.Content)
		if n := len([]rune(v)); n < 10 || n > 20000 {
			details = append(details, httpx.FieldError{Field: "content", Issue: "LENGTH", Message: "Konten harus 10 sampai 20.000 karakter."})
		}
		content = &v
	}
	if req.CategoryID != nil {
		if !validUUID(*req.CategoryID) {
			details = append(details, httpx.FieldError{Field: "category_id", Issue: "INVALID", Message: "Kategori tidak valid."})
		} else if _, err := s.store.GetCategoryByID(ctx, *req.CategoryID); err != nil {
			details = append(details, httpx.FieldError{Field: "category_id", Issue: "NOT_FOUND", Message: "Kategori tidak ditemukan."})
		}
		categoryID = req.CategoryID
	}
	if req.Mode != nil {
		if !validModes[*req.Mode] {
			details = append(details, httpx.FieldError{Field: "mode", Issue: "INVALID", Message: "Mode tidak valid."})
		}
		mode = req.Mode
	}
	if req.Discipline != nil {
		if !validDisciplines[*req.Discipline] {
			details = append(details, httpx.FieldError{Field: "discipline", Issue: "INVALID", Message: "Disiplin tidak valid."})
		}
		discipline = req.Discipline
	}
	if len(details) > 0 {
		return nil, httpx.ValidationFailed(details...)
	}

	changed := make([]string, 0, 5)
	if title != nil && *title != current.Title {
		changed = append(changed, "title")
	} else if title != nil {
		title = nil
	}
	if content != nil && *content != current.Content {
		changed = append(changed, "content")
	} else if content != nil {
		content = nil
	}
	if categoryID != nil && *categoryID != current.CategoryID {
		changed = append(changed, "category_id")
	} else if categoryID != nil {
		categoryID = nil
	}
	if mode != nil && *mode != current.Mode {
		changed = append(changed, "mode")
	} else if mode != nil {
		mode = nil
	}
	if discipline != nil && *discipline != current.Discipline {
		changed = append(changed, "discipline")
	} else if discipline != nil {
		discipline = nil
	}
	if len(changed) == 0 {
		return nil, httpx.ValidationFailed(httpx.FieldError{Field: "body", Issue: "NO_CHANGES", Message: "Tidak ada field yang diubah."})
	}
	now := time.Now().UTC()
	event, err := outbox.Build("discussion.updated", outbox.ProducerDiscussion, "discussion", discussionID,
		id.ActorRef, traceID, map[string]any{"discussion_id": discussionID, "changed_fields": changed}, now)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	if err := s.store.WithTx(ctx, func(tx pgxTx) error {
		if err := s.store.UpdateDiscussion(ctx, tx, discussionID, title, content, categoryID, mode, discipline, now); err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	}); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("Diskusi tidak ditemukan.")
		}
		return nil, httpx.Internal(err)
	}
	view, err := s.store.GetDiscussion(ctx, discussionID, id.UserID)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	return view, nil
}

// DeleteDiscussion soft deletes an owner or ADMIN discussion.
func (s *Service) DeleteDiscussion(ctx context.Context, id authn.Identity, discussionID, traceID string) *httpx.Error {
	if !validUUID(discussionID) {
		return httpx.NotFound("Diskusi tidak ditemukan.")
	}
	current, err := s.store.GetDiscussion(ctx, discussionID, id.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return httpx.NotFound("Diskusi tidak ditemukan.")
		}
		return httpx.Internal(err)
	}
	if current.DeletedAt != nil || (current.IsHidden && !isStaff(id.Role)) {
		return httpx.NotFound("Diskusi tidak ditemukan.")
	}
	if current.AuthorID != id.UserID && !isAdmin(id.Role) {
		return httpx.Forbidden("Anda tidak memiliki izin untuk menghapus diskusi ini.")
	}
	deletedBy := "OWNER"
	if isAdmin(id.Role) && current.AuthorID != id.UserID {
		deletedBy = "ADMIN"
	}
	now := time.Now().UTC()
	event, err := outbox.Build("discussion.deleted", outbox.ProducerDiscussion, "discussion", discussionID,
		id.ActorRef, traceID, map[string]any{"discussion_id": discussionID, "deleted_by": deletedBy}, now)
	if err != nil {
		return httpx.Internal(err)
	}
	if err := s.store.WithTx(ctx, func(tx pgxTx) error {
		if err := s.store.SoftDeleteDiscussion(ctx, tx, discussionID, now); err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	}); err != nil {
		if errors.Is(err, ErrNotFound) {
			return httpx.NotFound("Diskusi tidak ditemukan.")
		}
		return httpx.Internal(err)
	}
	return nil
}

// Comments -----------------------------------------------------------------

// ListDiscussionComments returns top-level or direct replies of a discussion.
func (s *Service) ListDiscussionComments(ctx context.Context, id authn.Identity, discussionID, parentID string, f CommentFilter) ([]CommentView, httpx.Page, *httpx.Error) {
	d, appErr := s.GetDiscussion(ctx, id, discussionID)
	if appErr != nil {
		return nil, httpx.Page{}, appErr
	}
	if f.Visibility == "" {
		f.Visibility = "visible"
	}
	if f.Visibility != "visible" && f.Visibility != "hidden" {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "visibility", Issue: "INVALID", Message: "Visibility harus visible atau hidden."})
	}
	if f.Visibility == "hidden" && !isStaff(id.Role) {
		return nil, httpx.Page{}, httpx.Forbidden("Anda tidak memiliki izin untuk melihat konten tersembunyi.")
	}
	if parentID != "" {
		if !validUUID(parentID) {
			return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "parent_id", Issue: "INVALID", Message: "parent_id tidak valid."})
		}
		f.ParentID = &parentID
	}
	f.DiscussionID = &d.ID
	f.TopLevelOnly = parentID == ""
	f.ViewerID = id.UserID
	f.Staff = isStaff(id.Role)
	rows, err := s.store.ListComments(ctx, f)
	if err != nil {
		return nil, httpx.Page{}, httpx.Internal(err)
	}
	page, rows := httpx.PageFromRows(rows, f.Limit, func(c CommentView) httpx.Cursor {
		return httpx.Cursor{CreatedAt: c.CreatedAt, ID: c.ID}
	})
	return rows, page, nil
}

// ListComments returns the global comment feed.
func (s *Service) ListComments(ctx context.Context, id authn.Identity, f CommentFilter) ([]CommentView, httpx.Page, *httpx.Error) {
	if f.Visibility == "" {
		f.Visibility = "visible"
	}
	if f.Visibility != "visible" && f.Visibility != "hidden" {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "visibility", Issue: "INVALID", Message: "Visibility harus visible atau hidden."})
	}
	if f.Visibility == "hidden" && !isStaff(id.Role) {
		return nil, httpx.Page{}, httpx.Forbidden("Anda tidak memiliki izin untuk melihat konten tersembunyi.")
	}
	if f.PseudonymID != "" && !validUUID(f.PseudonymID) {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "pseudonym_id", Issue: "INVALID", Message: "pseudonym_id tidak valid."})
	}
	f.ViewerID = id.UserID
	f.Staff = isStaff(id.Role)
	rows, err := s.store.ListComments(ctx, f)
	if err != nil {
		return nil, httpx.Page{}, httpx.Internal(err)
	}
	page, rows := httpx.PageFromRows(rows, f.Limit, func(c CommentView) httpx.Cursor {
		return httpx.Cursor{CreatedAt: c.CreatedAt, ID: c.ID}
	})
	return rows, page, nil
}

// CreateComment validates the parent, inserts the comment and emits
// comment.created.
func (s *Service) CreateComment(ctx context.Context, id authn.Identity, discussionID string, req createCommentRequest, traceID string) (*CommentView, *httpx.Error) {
	if !validUUID(discussionID) {
		return nil, httpx.NotFound("Diskusi tidak ditemukan.")
	}
	d, appErr := s.GetDiscussion(ctx, id, discussionID)
	if appErr != nil {
		return nil, appErr
	}
	content := strings.TrimSpace(req.Content)
	if n := len([]rune(content)); n < 1 || n > 5000 {
		return nil, httpx.ValidationFailed(httpx.FieldError{Field: "content", Issue: "LENGTH", Message: "Komentar harus 1 sampai 5.000 karakter."})
	}
	var parentID *string
	depth := 1
	if req.ParentID != nil && strings.TrimSpace(*req.ParentID) != "" {
		if !validUUID(*req.ParentID) {
			return nil, httpx.ValidationFailed(httpx.FieldError{Field: "parent_id", Issue: "INVALID", Message: "parent_id tidak valid."})
		}
		parent, err := s.store.GetComment(ctx, *req.ParentID, id.UserID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, httpx.ValidationFailed(httpx.FieldError{Field: "parent_id", Issue: "NOT_FOUND", Message: "Komentar induk tidak valid."})
			}
			s.logger.Error(ctx, "get parent comment failed", err, map[string]any{"comment_id": *req.ParentID})
			return nil, httpx.Internal(err)
		}
		if parent.DiscussionID != discussionID || parent.DeletedAt != nil {
			return nil, httpx.ValidationFailed(httpx.FieldError{Field: "parent_id", Issue: "INVALID", Message: "Komentar induk tidak valid."})
		}
		depth = 2
		if parent.Depth == 2 {
			if parent.ParentID == nil {
				return nil, httpx.ValidationFailed(httpx.FieldError{Field: "parent_id", Issue: "INVALID", Message: "Komentar induk tidak valid."})
			}
			parentID = parent.ParentID
		} else {
			parentID = &parent.ID
		}
	}
	commentID, err := newID()
	if err != nil {
		return nil, httpx.Internal(err)
	}
	now := time.Now().UTC()
	c := Comment{
		ID: commentID, DiscussionID: d.ID, ParentID: parentID, Depth: depth, AuthorID: id.UserID,
		AuthorRef: id.ActorRef, PseudonymID: id.PseudonymID, AuthorHandle: id.PseudonymHandle,
		Content: content, CreatedAt: now, UpdatedAt: now,
	}
	event, err := outbox.Build("comment.created", outbox.ProducerDiscussion, "comment", commentID,
		id.ActorRef, traceID, map[string]any{
			"comment_id": commentID, "discussion_id": d.ID, "parent_comment_id": parentID,
			"depth": depth, "content_length": len([]rune(content)), "pseudonym_id": id.PseudonymID,
		}, now)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	if err := s.store.WithTx(ctx, func(tx pgxTx) error {
		if err := s.store.InsertComment(ctx, tx, c, now); err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	}); err != nil {
		s.logger.Error(ctx, "create comment transaction failed", err, map[string]any{"comment_id": commentID})
		return nil, httpx.Internal(err)
	}
	return &CommentView{Comment: c}, nil
}

// UpdateComment changes the content of an owned comment.
func (s *Service) UpdateComment(ctx context.Context, id authn.Identity, commentID string, req updateCommentRequest, traceID string) (*CommentView, *httpx.Error) {
	if !validUUID(commentID) {
		return nil, httpx.NotFound("Komentar tidak ditemukan.")
	}
	current, err := s.store.GetComment(ctx, commentID, id.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("Komentar tidak ditemukan.")
		}
		return nil, httpx.Internal(err)
	}
	if current.DeletedAt != nil || current.DiscussionDeleted || (current.IsHidden && !isStaff(id.Role)) || (current.DiscussionHidden && !isStaff(id.Role)) {
		return nil, httpx.NotFound("Komentar tidak ditemukan.")
	}
	if current.AuthorID != id.UserID {
		return nil, httpx.Forbidden("Anda hanya dapat mengubah komentar milik sendiri.")
	}
	content := strings.TrimSpace(req.Content)
	if n := len([]rune(content)); n < 1 || n > 5000 {
		return nil, httpx.ValidationFailed(httpx.FieldError{Field: "content", Issue: "LENGTH", Message: "Komentar harus 1 sampai 5.000 karakter."})
	}
	now := time.Now().UTC()
	event, err := outbox.Build("comment.updated", outbox.ProducerDiscussion, "comment", commentID,
		id.ActorRef, traceID, map[string]any{
			"comment_id": commentID, "discussion_id": current.DiscussionID, "content_length": len([]rune(content)),
		}, now)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	if err := s.store.WithTx(ctx, func(tx pgxTx) error {
		if err := s.store.UpdateComment(ctx, tx, commentID, content, now); err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	}); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("Komentar tidak ditemukan.")
		}
		return nil, httpx.Internal(err)
	}
	current.Content = content
	current.UpdatedAt = now
	return current, nil
}

// DeleteComment soft deletes an owner or ADMIN comment.
func (s *Service) DeleteComment(ctx context.Context, id authn.Identity, commentID, traceID string) *httpx.Error {
	if !validUUID(commentID) {
		return httpx.NotFound("Komentar tidak ditemukan.")
	}
	current, err := s.store.GetComment(ctx, commentID, id.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return httpx.NotFound("Komentar tidak ditemukan.")
		}
		return httpx.Internal(err)
	}
	if current.DeletedAt != nil || current.DiscussionDeleted || (current.IsHidden && !isStaff(id.Role)) || (current.DiscussionHidden && !isStaff(id.Role)) {
		return httpx.NotFound("Komentar tidak ditemukan.")
	}
	if current.AuthorID != id.UserID && !isAdmin(id.Role) {
		return httpx.Forbidden("Anda tidak memiliki izin untuk menghapus komentar ini.")
	}
	deletedBy := "OWNER"
	if isAdmin(id.Role) && current.AuthorID != id.UserID {
		deletedBy = "ADMIN"
	}
	now := time.Now().UTC()
	event, err := outbox.Build("comment.deleted", outbox.ProducerDiscussion, "comment", commentID,
		id.ActorRef, traceID, map[string]any{
			"comment_id": commentID, "discussion_id": current.DiscussionID, "deleted_by": deletedBy,
		}, now)
	if err != nil {
		return httpx.Internal(err)
	}
	if err := s.store.WithTx(ctx, func(tx pgxTx) error {
		if err := s.store.SoftDeleteComment(ctx, tx, current.Comment, now); err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	}); err != nil {
		if errors.Is(err, ErrNotFound) {
			return httpx.NotFound("Komentar tidak ditemukan.")
		}
		return httpx.Internal(err)
	}
	return nil
}

// Votes --------------------------------------------------------------------

// VoteDiscussion applies an idempotent -1/0/1 vote to a discussion.
func (s *Service) VoteDiscussion(ctx context.Context, id authn.Identity, discussionID string, value int, traceID string) (*VoteResult, *httpx.Error) {
	if !validUUID(discussionID) {
		return nil, httpx.NotFound("Diskusi tidak ditemukan.")
	}
	return s.vote(ctx, id, "DISCUSSION", discussionID, value, traceID)
}

// VoteComment applies an idempotent -1/0/1 vote to a comment.
func (s *Service) VoteComment(ctx context.Context, id authn.Identity, commentID string, value int, traceID string) (*VoteResult, *httpx.Error) {
	if !validUUID(commentID) {
		return nil, httpx.NotFound("Komentar tidak ditemukan.")
	}
	return s.vote(ctx, id, "COMMENT", commentID, value, traceID)
}

func (s *Service) vote(ctx context.Context, id authn.Identity, targetType, targetID string, value int, traceID string) (*VoteResult, *httpx.Error) {
	if value != -1 && value != 0 && value != 1 {
		return nil, httpx.ValidationFailed(httpx.FieldError{Field: "value", Issue: "INVALID", Message: "Nilai vote harus -1, 0, atau 1."})
	}
	voteID := voteUUID(id.UserID, targetType, targetID)
	result := &VoteResult{TargetID: targetID, Value: value}
	err := s.store.WithTx(ctx, func(tx pgxTx) error {
		var score int
		var hidden bool
		var err error
		if targetType == "DISCUSSION" {
			score, hidden, err = s.store.LockDiscussionForVote(ctx, tx, targetID)
		} else {
			var discussionHidden bool
			score, hidden, discussionHidden, err = s.store.LockCommentForVote(ctx, tx, targetID)
			hidden = hidden || discussionHidden
		}
		if err != nil {
			return err
		}
		if hidden && !isStaff(id.Role) {
			return ErrNotFound
		}
		previous, err := s.store.GetVoteValue(ctx, tx, targetType, id.UserID, targetID)
		if err != nil {
			return err
		}
		result.Score = score
		if previous == value {
			return nil
		}
		now := time.Now().UTC()
		if value == 0 {
			if err := s.store.DeleteVote(ctx, tx, targetType, id.UserID, targetID); err != nil {
				return err
			}
		} else if err := s.store.UpsertVote(ctx, tx, voteID, id.UserID, targetType, targetID, value, now); err != nil {
			return err
		}
		delta := value - previous
		if targetType == "DISCUSSION" {
			result.Score, err = s.store.AddDiscussionScore(ctx, tx, targetID, delta, now)
		} else {
			result.Score, err = s.store.AddCommentScore(ctx, tx, targetID, delta, now)
		}
		if err != nil {
			return err
		}
		event, err := outbox.Build("vote.cast", outbox.ProducerDiscussion, "vote", voteID,
			id.ActorRef, traceID, map[string]any{
				"vote_id": voteID, "target_type": targetType, "target_id": targetID,
				"value": value, "previous_value": previous,
			}, now)
		if err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("Konten tidak ditemukan.")
		}
		return nil, httpx.Internal(err)
	}
	return result, nil
}

// voteUUID is the deterministic UUID v5 of (user, target) required by the
// contract so a retracted and re-cast vote keeps the same aggregate id.
func voteUUID(userID, targetType, targetID string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(userID+"|"+targetType+"|"+targetID)).String()
}

// Internal -----------------------------------------------------------------

// InternalContent returns the moderation-facing snapshot.
func (s *Service) InternalContent(ctx context.Context, targetType, targetID string) (*ContentSnapshot, *httpx.Error) {
	targetType = strings.ToUpper(strings.TrimSpace(targetType))
	if targetType != "DISCUSSION" && targetType != "COMMENT" {
		return nil, httpx.ValidationFailed(httpx.FieldError{Field: "target_type", Issue: "INVALID", Message: "target_type harus DISCUSSION atau COMMENT."})
	}
	if !validUUID(targetID) {
		return nil, httpx.NotFound("Konten tidak ditemukan.")
	}
	snap, err := s.store.InternalSnapshot(ctx, targetType, targetID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("Konten tidak ditemukan.")
		}
		return nil, httpx.Internal(err)
	}
	return snap, nil
}

// SetVisibility applies a moderation hide/unhide.
func (s *Service) SetVisibility(ctx context.Context, targetType, targetID string, hidden bool, actionID string) *httpx.Error {
	targetType = strings.ToUpper(strings.TrimSpace(targetType))
	if targetType != "DISCUSSION" && targetType != "COMMENT" {
		return httpx.ValidationFailed(httpx.FieldError{Field: "target_type", Issue: "INVALID", Message: "target_type harus DISCUSSION atau COMMENT."})
	}
	if !validUUID(targetID) {
		return httpx.NotFound("Konten tidak ditemukan.")
	}
	if !validUUID(actionID) {
		return httpx.ValidationFailed(httpx.FieldError{Field: "action_id", Issue: "INVALID", Message: "action_id harus UUID."})
	}
	if err := s.store.SetVisibility(ctx, targetType, targetID, hidden, actionID, time.Now().UTC()); err != nil {
		if errors.Is(err, ErrNotFound) {
			return httpx.NotFound("Konten tidak ditemukan.")
		}
		s.logger.Error(ctx, "set visibility failed", err, map[string]any{
			"target_type": targetType, "target_id": targetID, "action_id": actionID,
		})
		return httpx.Internal(err)
	}
	return nil
}

func newID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// pgxTx is an alias kept local so the service reads cleanly.
type pgxTx = pgx.Tx
