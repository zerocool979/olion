package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/httpx"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/outbox"
)

// Service implements the Moderation Service business rules.
type Service struct {
	cfg     Config
	store   *Store
	discuss *DiscussionClient
	outbox  *outbox.Writer
	logger  *logx.Logger
}

// NewService wires the service.
func NewService(cfg Config, store *Store, discuss *DiscussionClient, writer *outbox.Writer, logger *logx.Logger) *Service {
	return &Service{cfg: cfg, store: store, discuss: discuss, outbox: writer, logger: logger}
}

var (
	validReasons      = map[string]bool{"SPAM": true, "HARASSMENT": true, "HATE": true, "MISINFORMATION": true, "ADULT": true, "OTHER": true}
	validTargets      = map[string]bool{"DISCUSSION": true, "COMMENT": true}
	validActionTypes  = map[string]bool{"HIDE": true, "UNHIDE": true, "RESOLVE_REPORT": true, "DISMISS_REPORT": true}
	validReportStatus = map[string]bool{"PENDING": true, "RESOLVED": true, "DISMISSED": true}
)

func validUUID(id string) bool {
	_, err := uuid.Parse(id)
	return err == nil
}

// CreateReport checks the target through Discussion and inserts a pending
// report without exposing reporter identity.
func (s *Service) CreateReport(ctx context.Context, id authn.Identity, req createReportRequest, traceID string) (*Report, *httpx.Error) {
	targetType := strings.ToUpper(strings.TrimSpace(req.TargetType))
	reason := strings.ToUpper(strings.TrimSpace(req.ReasonCode))
	var details []httpx.FieldError
	if !validTargets[targetType] {
		details = append(details, httpx.FieldError{Field: "target_type", Issue: "INVALID", Message: "target_type harus DISCUSSION atau COMMENT."})
	}
	if !validUUID(req.TargetID) {
		details = append(details, httpx.FieldError{Field: "target_id", Issue: "INVALID", Message: "target_id tidak valid."})
	}
	if !validReasons[reason] {
		details = append(details, httpx.FieldError{Field: "reason_code", Issue: "INVALID", Message: "reason_code tidak valid."})
	}
	if req.Detail != nil && len([]rune(*req.Detail)) > 500 {
		details = append(details, httpx.FieldError{Field: "detail", Issue: "TOO_LONG", Message: "Detail maksimal 500 karakter."})
	}
	if len(details) > 0 {
		return nil, httpx.ValidationFailed(details...)
	}
	snapshot, err := s.discuss.Snapshot(ctx, targetType, req.TargetID)
	if err != nil {
		if errors.Is(err, ErrContentNotFound) {
			return nil, httpx.NotFound("Konten tidak ditemukan.")
		}
		return nil, httpx.Upstream(err)
	}
	excerpt := truncateRunes(snapshot.Excerpt, 200)
	if excerpt == "" {
		excerpt = "(konten tanpa teks)"
	}
	reportID, err := newID()
	if err != nil {
		return nil, httpx.Internal(err)
	}
	now := time.Now().UTC()
	r := Report{
		ID: reportID, ReporterID: id.UserID, ReporterRef: id.ActorRef,
		TargetType: targetType, TargetID: req.TargetID, TargetExcerpt: excerpt,
		ReasonCode: reason, Detail: req.Detail, Status: "PENDING", CreatedAt: now, UpdatedAt: now,
	}
	event, err := outbox.Build("report.submitted", outbox.ProducerModeration, "report", reportID,
		id.ActorRef, traceID, map[string]any{
			"report_id": reportID, "target_type": targetType, "target_id": req.TargetID,
			"reason_code": reason, "has_detail": req.Detail != nil && strings.TrimSpace(*req.Detail) != "",
		}, now)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	if err := s.store.WithTx(ctx, func(tx pgxTx) error {
		if err := s.store.InsertReport(ctx, tx, r); err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	}); err != nil {
		if IsUniqueViolation(err, "") {
			return nil, httpx.Conflict(httpx.CodeDuplicateReport, "Anda sudah melaporkan konten ini dan laporannya masih menunggu.")
		}
		return nil, httpx.Internal(err)
	}
	return &r, nil
}

// ListReports returns the moderation queue.
func (s *Service) ListReports(ctx context.Context, f ReportFilter) ([]Report, httpx.Page, *httpx.Error) {
	f.Status = strings.ToUpper(strings.TrimSpace(f.Status))
	f.TargetType = strings.ToUpper(strings.TrimSpace(f.TargetType))
	if f.Status != "" && !validReportStatus[f.Status] {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "status", Issue: "INVALID", Message: "status tidak valid."})
	}
	if f.TargetType != "" && !validTargets[f.TargetType] {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "target_type", Issue: "INVALID", Message: "target_type tidak valid."})
	}
	rows, err := s.store.ListReports(ctx, f)
	if err != nil {
		return nil, httpx.Page{}, httpx.Internal(err)
	}
	page, rows := httpx.PageFromRows(rows, f.Limit, func(r Report) httpx.Cursor {
		return httpx.Cursor{CreatedAt: r.CreatedAt, ID: r.ID}
	})
	return rows, page, nil
}

// GetReport returns one report for moderators.
func (s *Service) GetReport(ctx context.Context, reportID string) (*Report, *httpx.Error) {
	if !validUUID(reportID) {
		return nil, httpx.NotFound("Laporan tidak ditemukan.")
	}
	r, err := s.store.GetReport(ctx, reportID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("Laporan tidak ditemukan.")
		}
		return nil, httpx.Internal(err)
	}
	return r, nil
}

// CreateAction applies hide/unhide to Discussion first, then records the audit
// action and event (D-09).
func (s *Service) CreateAction(ctx context.Context, id authn.Identity, req createActionRequest, traceID string) (*Action, *httpx.Error) {
	actionType := strings.ToUpper(strings.TrimSpace(req.ActionType))
	targetType := strings.ToUpper(strings.TrimSpace(req.TargetType))
	reason := strings.ToUpper(strings.TrimSpace(req.ReasonCode))
	var details []httpx.FieldError
	if actionType != "HIDE" && actionType != "UNHIDE" {
		details = append(details, httpx.FieldError{Field: "action_type", Issue: "INVALID", Message: "action_type harus HIDE atau UNHIDE."})
	}
	if !validTargets[targetType] {
		details = append(details, httpx.FieldError{Field: "target_type", Issue: "INVALID", Message: "target_type tidak valid."})
	}
	if !validUUID(req.TargetID) {
		details = append(details, httpx.FieldError{Field: "target_id", Issue: "INVALID", Message: "target_id tidak valid."})
	}
	if !validReasons[reason] {
		details = append(details, httpx.FieldError{Field: "reason_code", Issue: "INVALID", Message: "reason_code tidak valid."})
	}
	if req.Note != nil && len([]rune(*req.Note)) > 1000 {
		details = append(details, httpx.FieldError{Field: "note", Issue: "TOO_LONG", Message: "Catatan maksimal 1.000 karakter."})
	}
	if req.ReportID != nil && !validUUID(*req.ReportID) {
		details = append(details, httpx.FieldError{Field: "report_id", Issue: "INVALID", Message: "report_id tidak valid."})
	}
	if req.ActionID != nil && strings.TrimSpace(*req.ActionID) != "" && !validUUID(strings.TrimSpace(*req.ActionID)) {
		details = append(details, httpx.FieldError{Field: "action_id", Issue: "INVALID", Message: "action_id harus UUID."})
	}
	if len(details) > 0 {
		return nil, httpx.ValidationFailed(details...)
	}
	if req.ReportID != nil {
		report, err := s.store.GetReport(ctx, *req.ReportID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, httpx.NotFound("Laporan tidak ditemukan.")
			}
			return nil, httpx.Internal(err)
		}
		if report.TargetType != targetType || report.TargetID != req.TargetID {
			return nil, httpx.ValidationFailed(httpx.FieldError{Field: "report_id", Issue: "MISMATCH", Message: "Laporan tidak merujuk pada target yang sama."})
		}
	}
	var (
		actionID string
		err      error
	)
	if req.ActionID != nil && strings.TrimSpace(*req.ActionID) != "" {
		actionID = strings.TrimSpace(*req.ActionID)
		existing, err := s.store.GetAction(ctx, actionID)
		if err == nil {
			existingReason := ""
			if existing.ReasonCode != nil {
				existingReason = *existing.ReasonCode
			}
			if existing.ActionType != actionType || existing.TargetType != targetType || existing.TargetID != req.TargetID ||
				existingReason != reason || !sameOptString(existing.ReportID, req.ReportID) || !sameOptString(existing.Note, req.Note) {
				return nil, httpx.Conflict(httpx.CodeConflict, "action_id sudah dipakai untuk tindakan lain.")
			}
			// Idempotent replay: return the original action without applying
			// the visibility change again or writing a second outbox event.
			return existing, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, httpx.Internal(err)
		}
	} else {
		actionID, err = newID()
		if err != nil {
			return nil, httpx.Internal(err)
		}
	}
	if err := s.discuss.SetVisibility(ctx, targetType, req.TargetID, actionType == "HIDE", actionID); err != nil {
		if errors.Is(err, ErrContentNotFound) {
			return nil, httpx.NotFound("Konten tidak ditemukan.")
		}
		return nil, httpx.Upstream(err)
	}
	now := time.Now().UTC()
	reasonPtr := reason
	a := Action{
		ID: actionID, ActionType: actionType, TargetType: targetType, TargetID: req.TargetID,
		ReportID: req.ReportID, ModeratorID: id.UserID, ModeratorRef: id.ActorRef,
		ModeratorPseudonymID: id.PseudonymID, ModeratorHandle: id.PseudonymHandle,
		ReasonCode: &reasonPtr, Note: req.Note, CreatedAt: now,
	}
	event, err := outbox.Build("moderation.action_recorded", outbox.ProducerModeration, "moderation_action", actionID,
		id.ActorRef, traceID, map[string]any{
			"action_id": actionID, "action_type": actionType, "target_type": targetType,
			"target_id": req.TargetID, "report_id": req.ReportID, "reason_code": reason,
		}, now)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	if err := s.store.WithTx(ctx, func(tx pgxTx) error {
		if err := s.store.InsertAction(ctx, tx, a); err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	}); err != nil {
		// A concurrent replay with the same action_id can pass the pre-check
		// above; the unique constraint decides the winner. Return the stored
		// action so both callers observe one audit record and one event.
		if IsUniqueViolation(err, "") {
			if existing, getErr := s.store.GetAction(ctx, actionID); getErr == nil {
				return existing, nil
			}
		}
		return nil, httpx.Internal(err)
	}
	return &a, nil
}

// ResolveReport closes a pending report and records the matching audit action.
func (s *Service) ResolveReport(ctx context.Context, id authn.Identity, reportID string, req resolveReportRequest, traceID string) (*Report, *Action, *httpx.Error) {
	if !validUUID(reportID) {
		return nil, nil, httpx.NotFound("Laporan tidak ditemukan.")
	}
	resolution := strings.ToUpper(strings.TrimSpace(req.Resolution))
	if resolution != "ACTION_TAKEN" && resolution != "DISMISSED" {
		return nil, nil, httpx.ValidationFailed(httpx.FieldError{Field: "resolution", Issue: "INVALID", Message: "resolution harus ACTION_TAKEN atau DISMISSED."})
	}
	if req.Note != nil && len([]rune(*req.Note)) > 1000 {
		return nil, nil, httpx.ValidationFailed(httpx.FieldError{Field: "note", Issue: "TOO_LONG", Message: "Catatan maksimal 1.000 karakter."})
	}
	report, err := s.store.GetReport(ctx, reportID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil, httpx.NotFound("Laporan tidak ditemukan.")
		}
		return nil, nil, httpx.Internal(err)
	}
	if report.Status != "PENDING" {
		return nil, nil, httpx.Conflict(httpx.CodeAlreadyResolved, "Laporan sudah diselesaikan.")
	}
	status := "RESOLVED"
	actionType := "RESOLVE_REPORT"
	if resolution == "DISMISSED" {
		status = "DISMISSED"
		actionType = "DISMISS_REPORT"
	}
	actionID, err := newID()
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}
	now := time.Now().UTC()
	a := Action{
		ID: actionID, ActionType: actionType, TargetType: report.TargetType, TargetID: report.TargetID,
		ReportID: &report.ID, ModeratorID: id.UserID, ModeratorRef: id.ActorRef,
		ModeratorPseudonymID: id.PseudonymID, ModeratorHandle: id.PseudonymHandle,
		ReasonCode: nil, Note: req.Note, CreatedAt: now,
	}
	event, err := outbox.Build("moderation.action_recorded", outbox.ProducerModeration, "moderation_action", actionID,
		id.ActorRef, traceID, map[string]any{
			"action_id": actionID, "action_type": actionType, "target_type": report.TargetType,
			"target_id": report.TargetID, "report_id": report.ID, "reason_code": nil,
		}, now)
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}
	if err := s.store.WithTx(ctx, func(tx pgxTx) error {
		if err := s.store.ResolveReport(ctx, tx, report.ID, status, id.UserID, req.Note, now); err != nil {
			return err
		}
		if err := s.store.InsertAction(ctx, tx, a); err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	}); err != nil {
		if errors.Is(err, ErrAlreadyResolved) {
			return nil, nil, httpx.Conflict(httpx.CodeAlreadyResolved, "Laporan sudah diselesaikan.")
		}
		return nil, nil, httpx.Internal(err)
	}
	report.Status = status
	report.ResolvedBy = &id.UserID
	report.ResolvedAt = &now
	report.ResolutionNote = req.Note
	report.UpdatedAt = now
	return report, &a, nil
}

// ListActions returns the moderation audit trail.
func (s *Service) ListActions(ctx context.Context, f ActionFilter) ([]Action, httpx.Page, *httpx.Error) {
	f.TargetType = strings.ToUpper(strings.TrimSpace(f.TargetType))
	f.ActionType = strings.ToUpper(strings.TrimSpace(f.ActionType))
	if f.TargetType != "" && !validTargets[f.TargetType] {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "target_type", Issue: "INVALID", Message: "target_type tidak valid."})
	}
	if f.ActionType != "" && !validActionTypes[f.ActionType] {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "action_type", Issue: "INVALID", Message: "action_type tidak valid."})
	}
	if f.TargetID != "" && !validUUID(f.TargetID) {
		return nil, httpx.Page{}, httpx.ValidationFailed(httpx.FieldError{Field: "target_id", Issue: "INVALID", Message: "target_id tidak valid."})
	}
	rows, err := s.store.ListActions(ctx, f)
	if err != nil {
		return nil, httpx.Page{}, httpx.Internal(err)
	}
	page, rows := httpx.PageFromRows(rows, f.Limit, func(a Action) httpx.Cursor {
		return httpx.Cursor{CreatedAt: a.CreatedAt, ID: a.ID}
	})
	return rows, page, nil
}

func newID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

func truncateRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n])
}

func sameOptString(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// pgxTx is an alias kept local so the service reads cleanly.
type pgxTx = pgx.Tx
