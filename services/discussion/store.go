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

// ErrNotFound is returned when a row is absent or not visible.
var ErrNotFound = errors.New("discussion: not found")

// Store owns every SQL statement against the discussion schema.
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

// Categories ---------------------------------------------------------------

const categoryColumns = `id, name, slug, description, color, border_color, parent_id, created_at, updated_at`

func scanCategory(row pgx.Row) (*Category, error) {
	var c Category
	err := row.Scan(&c.ID, &c.Name, &c.Slug, &c.Description, &c.Color, &c.BorderColor, &c.ParentID, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// ListCategories returns all categories ordered by name.
func (s *Store) ListCategories(ctx context.Context) ([]Category, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+categoryColumns+` FROM discussion.categories ORDER BY name ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Category
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.ID, &c.Name, &c.Slug, &c.Description, &c.Color, &c.BorderColor, &c.ParentID, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetCategoryByID returns one category.
func (s *Store) GetCategoryByID(ctx context.Context, id string) (*Category, error) {
	return scanCategory(s.pool.QueryRow(ctx, `SELECT `+categoryColumns+` FROM discussion.categories WHERE id = $1`, id))
}

// Discussions --------------------------------------------------------------

const discussionSelect = `d.id, d.category_id, c.slug, c.name, d.author_id, d.author_ref,
	d.pseudonym_id, d.author_handle, d.title, d.content, d.mode, d.discipline,
	d.view_count, d.score, d.comment_count, d.is_hidden, d.hidden_at, d.deleted_at,
	d.created_at, d.updated_at`

func scanDiscussionView(row pgx.Row) (*DiscussionView, error) {
	var d DiscussionView
	err := row.Scan(&d.ID, &d.CategoryID, &d.CategorySlug, &d.CategoryName, &d.AuthorID, &d.AuthorRef,
		&d.PseudonymID, &d.AuthorHandle, &d.Title, &d.Content, &d.Mode, &d.Discipline,
		&d.ViewCount, &d.Score, &d.CommentCount, &d.IsHidden, &d.HiddenAt, &d.DeletedAt,
		&d.CreatedAt, &d.UpdatedAt, &d.MyVote)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// GetDiscussion returns one discussion with category and viewer vote.
func (s *Store) GetDiscussion(ctx context.Context, id, viewerID string) (*DiscussionView, error) {
	var viewer any
	if viewerID != "" {
		viewer = viewerID
	}
	return scanDiscussionView(s.pool.QueryRow(ctx, `SELECT `+discussionSelect+`,
		COALESCE(v.value, 0)
		FROM discussion.discussions d
		JOIN discussion.categories c ON c.id = d.category_id
		LEFT JOIN discussion.votes v ON v.discussion_id = d.id AND v.user_id = $2::uuid
		WHERE d.id = $1`, id, viewer))
}

// ListDiscussions returns a keyset page of visible or hidden discussions.
func (s *Store) ListDiscussions(ctx context.Context, f DiscussionFilter) ([]DiscussionView, error) {
	var b strings.Builder
	args := make([]any, 0, 10)
	var viewer any
	if f.ViewerID != "" {
		viewer = f.ViewerID
	}
	args = append(args, viewer)
	b.WriteString(`SELECT ` + discussionSelect + `, COALESCE(v.value, 0)
		FROM discussion.discussions d
		JOIN discussion.categories c ON c.id = d.category_id
		LEFT JOIN discussion.votes v ON v.discussion_id = d.id AND v.user_id = $1::uuid
		WHERE d.deleted_at IS NULL`)
	args = append(args, f.Visibility == "hidden")
	b.WriteString(fmt.Sprintf(` AND d.is_hidden = $%d`, len(args)))
	if f.CategorySlug != "" {
		args = append(args, f.CategorySlug)
		b.WriteString(fmt.Sprintf(` AND c.slug = $%d`, len(args)))
	}
	if f.Query != "" {
		args = append(args, likePattern(f.Query))
		b.WriteString(fmt.Sprintf(` AND (d.title ILIKE $%d ESCAPE '\' OR d.content ILIKE $%d ESCAPE '\')`, len(args), len(args)))
	}
	if f.PseudonymID != "" {
		args = append(args, f.PseudonymID)
		b.WriteString(fmt.Sprintf(` AND d.pseudonym_id = $%d::uuid`, len(args)))
	}
	if f.Cursor.ID != "" {
		if f.Sort == "top" && f.Cursor.Score != nil {
			args = append(args, *f.Cursor.Score, f.Cursor.CreatedAt, f.Cursor.ID)
			b.WriteString(fmt.Sprintf(` AND (d.score, d.created_at, d.id) < ($%d, $%d::timestamptz, $%d::uuid)`,
				len(args)-2, len(args)-1, len(args)))
		} else {
			args = append(args, f.Cursor.CreatedAt, f.Cursor.ID)
			b.WriteString(fmt.Sprintf(` AND (d.created_at, d.id) < ($%d::timestamptz, $%d::uuid)`,
				len(args)-1, len(args)))
		}
	}
	if f.Sort == "top" {
		b.WriteString(` ORDER BY d.score DESC, d.created_at DESC, d.id DESC`)
	} else {
		b.WriteString(` ORDER BY d.created_at DESC, d.id DESC`)
	}
	args = append(args, f.Limit+1)
	b.WriteString(fmt.Sprintf(` LIMIT $%d`, len(args)))

	rows, err := s.pool.Query(ctx, b.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DiscussionView
	for rows.Next() {
		d, err := scanDiscussionView(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// InsertDiscussion inserts a discussion inside the caller's transaction.
func (s *Store) InsertDiscussion(ctx context.Context, tx pgx.Tx, d Discussion) error {
	_, err := tx.Exec(ctx, `INSERT INTO discussion.discussions
		(id, category_id, author_id, author_ref, pseudonym_id, author_handle, title, content,
		 mode, discipline, view_count, score, comment_count, is_hidden, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,0,0,0,false,$11,$11)`,
		d.ID, d.CategoryID, d.AuthorID, d.AuthorRef, d.PseudonymID, d.AuthorHandle, d.Title, d.Content,
		d.Mode, d.Discipline, d.CreatedAt)
	return err
}

// UpdateDiscussion applies the non-nil fields and returns the new updated_at.
func (s *Store) UpdateDiscussion(ctx context.Context, tx pgx.Tx, id string, title, content, categoryID, mode, discipline *string, at time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE discussion.discussions SET
		title = COALESCE($2, title),
		content = COALESCE($3, content),
		category_id = COALESCE($4::uuid, category_id),
		mode = COALESCE($5, mode),
		discipline = COALESCE($6, discipline),
		updated_at = $7
		WHERE id = $1 AND deleted_at IS NULL`, id, title, content, categoryID, mode, discipline, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

// SoftDeleteDiscussion marks a discussion deleted.
func (s *Store) SoftDeleteDiscussion(ctx context.Context, tx pgx.Tx, id string, at time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE discussion.discussions
		SET deleted_at = $2, updated_at = $2 WHERE id = $1 AND deleted_at IS NULL`, id, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

// Comments -----------------------------------------------------------------

const commentSelect = `cm.id, cm.discussion_id, cm.parent_id, cm.depth, cm.author_id, cm.author_ref,
	cm.pseudonym_id, cm.author_handle, cm.content, cm.score, cm.is_hidden, cm.hidden_at,
	cm.deleted_at, cm.created_at, cm.updated_at`

func scanCommentView(row pgx.Row) (*CommentView, error) {
	var c CommentView
	err := row.Scan(&c.ID, &c.DiscussionID, &c.ParentID, &c.Depth, &c.AuthorID, &c.AuthorRef,
		&c.PseudonymID, &c.AuthorHandle, &c.Content, &c.Score, &c.IsHidden, &c.HiddenAt,
		&c.DeletedAt, &c.CreatedAt, &c.UpdatedAt, &c.MyVote, &c.DiscussionHidden, &c.DiscussionDeleted)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// GetComment returns one comment with parent discussion visibility.
func (s *Store) GetComment(ctx context.Context, id, viewerID string) (*CommentView, error) {
	var viewer any
	if viewerID != "" {
		viewer = viewerID
	}
	return scanCommentView(s.pool.QueryRow(ctx, `SELECT `+commentSelect+`,
		COALESCE(v.value, 0), d.is_hidden, d.deleted_at IS NOT NULL
		FROM discussion.comments cm
		JOIN discussion.discussions d ON d.id = cm.discussion_id
		LEFT JOIN discussion.votes v ON v.comment_id = cm.id AND v.user_id = $2::uuid
		WHERE cm.id = $1`, id, viewer))
}

// ListComments returns a keyset page of comments.
func (s *Store) ListComments(ctx context.Context, f CommentFilter) ([]CommentView, error) {
	var b strings.Builder
	args := make([]any, 0, 10)
	var viewer any
	if f.ViewerID != "" {
		viewer = f.ViewerID
	}
	args = append(args, viewer)
	b.WriteString(`SELECT ` + commentSelect + `, COALESCE(v.value, 0), d.is_hidden, d.deleted_at IS NOT NULL
		FROM discussion.comments cm
		JOIN discussion.discussions d ON d.id = cm.discussion_id
		LEFT JOIN discussion.votes v ON v.comment_id = cm.id AND v.user_id = $1::uuid
		WHERE cm.deleted_at IS NULL AND d.deleted_at IS NULL`)
	args = append(args, f.Visibility == "hidden")
	b.WriteString(fmt.Sprintf(` AND cm.is_hidden = $%d`, len(args)))
	if !f.Staff {
		b.WriteString(` AND d.is_hidden = false`)
	}
	if f.DiscussionID != nil {
		args = append(args, *f.DiscussionID)
		b.WriteString(fmt.Sprintf(` AND cm.discussion_id = $%d::uuid`, len(args)))
	}
	if f.ParentID != nil {
		args = append(args, *f.ParentID)
		b.WriteString(fmt.Sprintf(` AND cm.parent_id = $%d::uuid`, len(args)))
	} else if f.TopLevelOnly {
		b.WriteString(` AND cm.parent_id IS NULL`)
	}
	if f.PseudonymID != "" {
		args = append(args, f.PseudonymID)
		b.WriteString(fmt.Sprintf(` AND cm.pseudonym_id = $%d::uuid`, len(args)))
	}
	if f.Cursor.ID != "" {
		args = append(args, f.Cursor.CreatedAt, f.Cursor.ID)
		b.WriteString(fmt.Sprintf(` AND (cm.created_at, cm.id) < ($%d::timestamptz, $%d::uuid)`,
			len(args)-1, len(args)))
	}
	b.WriteString(` ORDER BY cm.created_at DESC, cm.id DESC`)
	args = append(args, f.Limit+1)
	b.WriteString(fmt.Sprintf(` LIMIT $%d`, len(args)))

	rows, err := s.pool.Query(ctx, b.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CommentView
	for rows.Next() {
		c, err := scanCommentView(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// InsertComment inserts a comment and increments the discussion counter.
func (s *Store) InsertComment(ctx context.Context, tx pgx.Tx, c Comment, at time.Time) error {
	if _, err := tx.Exec(ctx, `INSERT INTO discussion.comments
		(id, discussion_id, parent_id, depth, author_id, author_ref, pseudonym_id,
		 author_handle, content, score, is_hidden, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,0,false,$10,$10)`,
		c.ID, c.DiscussionID, c.ParentID, c.Depth, c.AuthorID, c.AuthorRef, c.PseudonymID,
		c.AuthorHandle, c.Content, at); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE discussion.discussions
		SET comment_count = comment_count + 1, updated_at = $2 WHERE id = $1`, c.DiscussionID, at)
	return err
}

// UpdateComment changes the content.
func (s *Store) UpdateComment(ctx context.Context, tx pgx.Tx, id, content string, at time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE discussion.comments
		SET content = $2, updated_at = $3 WHERE id = $1 AND deleted_at IS NULL`, id, content, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

// SoftDeleteComment marks a comment deleted and decrements the counter.
func (s *Store) SoftDeleteComment(ctx context.Context, tx pgx.Tx, c Comment, at time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE discussion.comments
		SET deleted_at = $2, updated_at = $2 WHERE id = $1 AND deleted_at IS NULL`, c.ID, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	_, err = tx.Exec(ctx, `UPDATE discussion.discussions
		SET comment_count = GREATEST(0, comment_count - 1), updated_at = $2 WHERE id = $1`, c.DiscussionID, at)
	return err
}

// Votes --------------------------------------------------------------------

// LockDiscussionForVote locks the target row and returns its score and hidden
// flag. It is called inside the vote transaction.
func (s *Store) LockDiscussionForVote(ctx context.Context, tx pgx.Tx, id string) (score int, hidden bool, err error) {
	err = tx.QueryRow(ctx, `SELECT score, is_hidden FROM discussion.discussions
		WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, id).Scan(&score, &hidden)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, ErrNotFound
	}
	return score, hidden, err
}

// LockCommentForVote locks a comment and returns its score and both visibility
// flags.
func (s *Store) LockCommentForVote(ctx context.Context, tx pgx.Tx, id string) (score int, hidden, discussionHidden bool, err error) {
	err = tx.QueryRow(ctx, `SELECT cm.score, cm.is_hidden, d.is_hidden
		FROM discussion.comments cm JOIN discussion.discussions d ON d.id = cm.discussion_id
		WHERE cm.id = $1 AND cm.deleted_at IS NULL AND d.deleted_at IS NULL
		FOR UPDATE OF cm`, id).Scan(&score, &hidden, &discussionHidden)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, false, ErrNotFound
	}
	return score, hidden, discussionHidden, err
}

// GetVoteValue returns the current vote or 0.
func (s *Store) GetVoteValue(ctx context.Context, tx pgx.Tx, targetType, userID, targetID string) (int, error) {
	var value int
	var err error
	if targetType == "DISCUSSION" {
		err = tx.QueryRow(ctx, `SELECT value FROM discussion.votes
			WHERE user_id = $1 AND discussion_id = $2 FOR UPDATE`, userID, targetID).Scan(&value)
	} else {
		err = tx.QueryRow(ctx, `SELECT value FROM discussion.votes
			WHERE user_id = $1 AND comment_id = $2 FOR UPDATE`, userID, targetID).Scan(&value)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return value, err
}

// UpsertVote writes a -1/1 vote.
func (s *Store) UpsertVote(ctx context.Context, tx pgx.Tx, voteID, userID, targetType, targetID string, value int, at time.Time) error {
	if targetType == "DISCUSSION" {
		_, err := tx.Exec(ctx, `INSERT INTO discussion.votes
			(id, user_id, target_type, discussion_id, value, created_at, updated_at)
			VALUES ($1,$2,'DISCUSSION',$3,$4,$5,$5)
			ON CONFLICT (user_id, discussion_id) WHERE discussion_id IS NOT NULL
			DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at`,
			voteID, userID, targetID, value, at)
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO discussion.votes
		(id, user_id, target_type, comment_id, value, created_at, updated_at)
		VALUES ($1,$2,'COMMENT',$3,$4,$5,$5)
		ON CONFLICT (user_id, comment_id) WHERE comment_id IS NOT NULL
		DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at`,
		voteID, userID, targetID, value, at)
	return err
}

// DeleteVote removes a retracted vote.
func (s *Store) DeleteVote(ctx context.Context, tx pgx.Tx, targetType, userID, targetID string) error {
	if targetType == "DISCUSSION" {
		_, err := tx.Exec(ctx, `DELETE FROM discussion.votes WHERE user_id = $1 AND discussion_id = $2`, userID, targetID)
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM discussion.votes WHERE user_id = $1 AND comment_id = $2`, userID, targetID)
	return err
}

// AddDiscussionScore applies a score delta and returns the new score.
func (s *Store) AddDiscussionScore(ctx context.Context, tx pgx.Tx, id string, delta int, at time.Time) (int, error) {
	var score int
	err := tx.QueryRow(ctx, `UPDATE discussion.discussions
		SET score = score + $2, updated_at = $3 WHERE id = $1 RETURNING score`, id, delta, at).Scan(&score)
	return score, err
}

// AddCommentScore applies a score delta and returns the new score.
func (s *Store) AddCommentScore(ctx context.Context, tx pgx.Tx, id string, delta int, at time.Time) (int, error) {
	var score int
	err := tx.QueryRow(ctx, `UPDATE discussion.comments
		SET score = score + $2, updated_at = $3 WHERE id = $1 RETURNING score`, id, delta, at).Scan(&score)
	return score, err
}

// Internal -----------------------------------------------------------------

// InternalSnapshot returns the moderation-facing content snapshot.
func (s *Store) InternalSnapshot(ctx context.Context, targetType, id string) (*ContentSnapshot, error) {
	snap := &ContentSnapshot{TargetType: targetType, TargetID: id}
	var title, content string
	var deleted *time.Time
	var err error
	if targetType == "DISCUSSION" {
		err = s.pool.QueryRow(ctx, `SELECT author_ref, title, content, is_hidden, deleted_at
			FROM discussion.discussions WHERE id = $1`, id).
			Scan(&snap.AuthorRef, &title, &content, &snap.IsHidden, &deleted)
		if err == nil {
			snap.Excerpt = truncateRunes(title+" "+content, 280)
		}
	} else {
		err = s.pool.QueryRow(ctx, `SELECT author_ref, content, is_hidden, deleted_at
			FROM discussion.comments WHERE id = $1`, id).
			Scan(&snap.AuthorRef, &content, &snap.IsHidden, &deleted)
		if err == nil {
			snap.Excerpt = truncateRunes(content, 280)
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if deleted != nil {
		return nil, ErrNotFound
	}
	return snap, nil
}

// SetVisibility applies hide/unhide. The action id is stored for audit and
// makes repeated calls converge to the same state.
func (s *Store) SetVisibility(ctx context.Context, targetType, id string, hidden bool, actionID string, at time.Time) error {
	var tag pgconn.CommandTag
	var err error
	if targetType == "DISCUSSION" {
		tag, err = s.pool.Exec(ctx, `UPDATE discussion.discussions SET
			is_hidden = $2,
			hidden_at = CASE WHEN $2 THEN $4::timestamptz ELSE NULL END,
			hidden_by_action_id = CASE WHEN $2 THEN $3::uuid ELSE NULL END,
			updated_at = $4
			WHERE id = $1 AND deleted_at IS NULL`, id, hidden, actionID, at)
	} else {
		tag, err = s.pool.Exec(ctx, `UPDATE discussion.comments SET
			is_hidden = $2,
			hidden_at = CASE WHEN $2 THEN $4::timestamptz ELSE NULL END,
			hidden_by_action_id = CASE WHEN $2 THEN $3::uuid ELSE NULL END,
			updated_at = $4
			WHERE id = $1 AND deleted_at IS NULL`, id, hidden, actionID, at)
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

func likePattern(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

func truncateRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n])
}
