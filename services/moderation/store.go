package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when a moderation row does not exist.
var ErrNotFound = errors.New("moderation: not found")

// ErrAlreadyResolved is returned when a report leaves PENDING twice.
var ErrAlreadyResolved = errors.New("moderation: already resolved")

// Store owns every SQL statement against the moderation schema.
type Store struct{ pool *pgxpool.Pool }

// NewStore creates the repository.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Pool exposes the pool for health checks.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// WithTx runs fn in a transaction.
func (s *Store) WithTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

const reportColumns = `id, reporter_id, reporter_ref, target_type, target_id, target_excerpt,
	reason_code, detail, status, resolved_by, resolved_at, resolution_note, created_at, updated_at`

func scanReport(row pgx.Row) (*Report, error) {
	var r Report
	err := row.Scan(&r.ID, &r.ReporterID, &r.ReporterRef, &r.TargetType, &r.TargetID, &r.TargetExcerpt,
		&r.ReasonCode, &r.Detail, &r.Status, &r.ResolvedBy, &r.ResolvedAt, &r.ResolutionNote, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// InsertReport inserts a pending report.
func (s *Store) InsertReport(ctx context.Context, tx pgx.Tx, r Report) error {
	_, err := tx.Exec(ctx, `INSERT INTO moderation.reports
		(id, reporter_id, reporter_ref, target_type, target_id, target_excerpt, reason_code,
		 detail, status, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'PENDING',$9,$9)`,
		r.ID, r.ReporterID, r.ReporterRef, r.TargetType, r.TargetID, r.TargetExcerpt,
		r.ReasonCode, r.Detail, r.CreatedAt)
	return err
}

// GetReport returns one report.
func (s *Store) GetReport(ctx context.Context, id string) (*Report, error) {
	return scanReport(s.pool.QueryRow(ctx, `SELECT `+reportColumns+` FROM moderation.reports WHERE id = $1`, id))
}

// ListReports returns a keyset page of reports.
func (s *Store) ListReports(ctx context.Context, f ReportFilter) ([]Report, error) {
	var b strings.Builder
	args := make([]any, 0, 6)
	b.WriteString(`SELECT ` + reportColumns + ` FROM moderation.reports WHERE true`)
	if f.Status != "" {
		args = append(args, f.Status)
		b.WriteString(fmt.Sprintf(` AND status = $%d`, len(args)))
	}
	if f.TargetType != "" {
		args = append(args, f.TargetType)
		b.WriteString(fmt.Sprintf(` AND target_type = $%d`, len(args)))
	}
	if f.Cursor.ID != "" {
		args = append(args, f.Cursor.CreatedAt, f.Cursor.ID)
		b.WriteString(fmt.Sprintf(` AND (created_at, id) < ($%d::timestamptz, $%d::uuid)`, len(args)-1, len(args)))
	}
	b.WriteString(` ORDER BY created_at DESC, id DESC`)
	args = append(args, f.Limit+1)
	b.WriteString(fmt.Sprintf(` LIMIT $%d`, len(args)))

	rows, err := s.pool.Query(ctx, b.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Report
	for rows.Next() {
		var r Report
		if err := rows.Scan(&r.ID, &r.ReporterID, &r.ReporterRef, &r.TargetType, &r.TargetID, &r.TargetExcerpt,
			&r.ReasonCode, &r.Detail, &r.Status, &r.ResolvedBy, &r.ResolvedAt, &r.ResolutionNote, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ResolveReport transitions a pending report. It returns ErrAlreadyResolved
// when the row is no longer pending.
func (s *Store) ResolveReport(ctx context.Context, tx pgx.Tx, id, status, resolvedBy string, note *string, at time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE moderation.reports
		SET status = $2, resolved_by = $3, resolved_at = $4, resolution_note = $5, updated_at = $4
		WHERE id = $1 AND status = 'PENDING'`, id, status, resolvedBy, at, note)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrAlreadyResolved
	}
	return nil
}

const actionColumns = `id, action_type, target_type, target_id, report_id, moderator_id, moderator_ref,
	moderator_pseudonym_id, moderator_handle, reason_code, note, created_at`

func scanAction(row pgx.Row) (*Action, error) {
	var a Action
	err := row.Scan(&a.ID, &a.ActionType, &a.TargetType, &a.TargetID, &a.ReportID, &a.ModeratorID, &a.ModeratorRef,
		&a.ModeratorPseudonymID, &a.ModeratorHandle, &a.ReasonCode, &a.Note, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// InsertAction appends an audit action.
func (s *Store) InsertAction(ctx context.Context, tx pgx.Tx, a Action) error {
	_, err := tx.Exec(ctx, `INSERT INTO moderation.moderation_actions
		(id, action_type, target_type, target_id, report_id, moderator_id, moderator_ref,
		 moderator_pseudonym_id, moderator_handle, reason_code, note, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		a.ID, a.ActionType, a.TargetType, a.TargetID, a.ReportID, a.ModeratorID, a.ModeratorRef,
		a.ModeratorPseudonymID, a.ModeratorHandle, a.ReasonCode, a.Note, a.CreatedAt)
	return err
}

// GetAction returns one action.
func (s *Store) GetAction(ctx context.Context, id string) (*Action, error) {
	return scanAction(s.pool.QueryRow(ctx, `SELECT `+actionColumns+` FROM moderation.moderation_actions WHERE id = $1`, id))
}

// ListActions returns a keyset page of audit actions.
func (s *Store) ListActions(ctx context.Context, f ActionFilter) ([]Action, error) {
	var b strings.Builder
	args := make([]any, 0, 8)
	b.WriteString(`SELECT ` + actionColumns + ` FROM moderation.moderation_actions WHERE true`)
	if f.TargetType != "" {
		args = append(args, f.TargetType)
		b.WriteString(fmt.Sprintf(` AND target_type = $%d`, len(args)))
	}
	if f.TargetID != "" {
		args = append(args, f.TargetID)
		b.WriteString(fmt.Sprintf(` AND target_id = $%d::uuid`, len(args)))
	}
	if f.ActionType != "" {
		args = append(args, f.ActionType)
		b.WriteString(fmt.Sprintf(` AND action_type = $%d`, len(args)))
	}
	if f.Cursor.ID != "" {
		args = append(args, f.Cursor.CreatedAt, f.Cursor.ID)
		b.WriteString(fmt.Sprintf(` AND (created_at, id) < ($%d::timestamptz, $%d::uuid)`, len(args)-1, len(args)))
	}
	b.WriteString(` ORDER BY created_at DESC, id DESC`)
	args = append(args, f.Limit+1)
	b.WriteString(fmt.Sprintf(` LIMIT $%d`, len(args)))

	rows, err := s.pool.Query(ctx, b.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Action
	for rows.Next() {
		var a Action
		if err := rows.Scan(&a.ID, &a.ActionType, &a.TargetType, &a.TargetID, &a.ReportID, &a.ModeratorID, &a.ModeratorRef,
			&a.ModeratorPseudonymID, &a.ModeratorHandle, &a.ReasonCode, &a.Note, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// IsUniqueViolation reports whether err is a unique violation.
func IsUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return false
	}
	return constraint == "" || pgErr.ConstraintName == constraint
}
