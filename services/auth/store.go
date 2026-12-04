package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// User is the internal auth.users row. PasswordHash never leaves this service.
type User struct {
	ID              string
	Email           string
	PasswordHash    string
	GoogleSub       *string
	Role            string
	Status          string
	TokenVersion    int
	ActorRef        string
	EmailVerifiedAt *time.Time
	LastLoginAt     *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Pseudonym is an auth.pseudonyms row.
type Pseudonym struct {
	ID        string
	UserID    string
	Handle    string
	Bio       *string
	AvatarURL *string
	IsActive  bool
	CreatedAt time.Time
	RetiredAt *time.Time
}

// PseudonymProfile is the public projection of a pseudonym.
type PseudonymProfile struct {
	ID        string
	Handle    string
	Bio       *string
	AvatarURL *string
	Role      string
	JoinedAt  time.Time
}

// AuthToken is a one-time or refresh token row (hash only).
type AuthToken struct {
	ID         string
	UserID     string
	TokenHash  string
	Purpose    string
	FamilyID   *string
	ExpiresAt  time.Time
	ConsumedAt *time.Time
	CreatedAt  time.Time
}

// Store owns all SQL for the auth schema. It never touches another schema.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore creates the repository.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Pool exposes the pool for health checks.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("auth: not found")

const userColumns = `id, email, password_hash, google_sub, role, status,
	token_version, actor_ref, email_verified_at, last_login_at, created_at, updated_at`

func scanUser(row pgx.Row) (*User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.GoogleSub, &u.Role, &u.Status,
		&u.TokenVersion, &u.ActorRef, &u.EmailVerifiedAt, &u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// GetUserByEmail returns a user by case-insensitive email.
func (s *Store) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM auth.users WHERE email = $1`, email))
}

// GetUserByID returns a user by internal id.
func (s *Store) GetUserByID(ctx context.Context, id string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM auth.users WHERE id = $1`, id))
}

// CreateUser inserts the account inside the caller's transaction.
func (s *Store) CreateUser(ctx context.Context, tx pgx.Tx, u User) error {
	_, err := tx.Exec(ctx, `INSERT INTO auth.users
		(id, email, password_hash, google_sub, role, status, token_version, actor_ref,
		 email_verified_at, last_login_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		u.ID, u.Email, u.PasswordHash, u.GoogleSub, u.Role, u.Status, u.TokenVersion,
		u.ActorRef, u.EmailVerifiedAt, u.LastLoginAt, u.CreatedAt, u.UpdatedAt)
	return err
}

// CreatePseudonym inserts a pseudonym row inside the caller's transaction.
func (s *Store) CreatePseudonym(ctx context.Context, tx pgx.Tx, p Pseudonym) error {
	_, err := tx.Exec(ctx, `INSERT INTO auth.pseudonyms
		(id, user_id, handle, bio, avatar_url, is_active, created_at, retired_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		p.ID, p.UserID, p.Handle, p.Bio, p.AvatarURL, p.IsActive, p.CreatedAt, p.RetiredAt)
	return err
}

// RetirePseudonym deactivates the current pseudonym.
func (s *Store) RetirePseudonym(ctx context.Context, tx pgx.Tx, id string, at time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE auth.pseudonyms
		SET is_active = false, retired_at = $2
		WHERE id = $1 AND is_active`, id, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

const pseudonymColumns = `id, user_id, handle, bio, avatar_url, is_active, created_at, retired_at`

func scanPseudonym(row pgx.Row) (*Pseudonym, error) {
	var p Pseudonym
	err := row.Scan(&p.ID, &p.UserID, &p.Handle, &p.Bio, &p.AvatarURL, &p.IsActive, &p.CreatedAt, &p.RetiredAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// GetActivePseudonym returns the one active pseudonym of a user.
func (s *Store) GetActivePseudonym(ctx context.Context, userID string) (*Pseudonym, error) {
	return scanPseudonym(s.pool.QueryRow(ctx, `SELECT `+pseudonymColumns+`
		FROM auth.pseudonyms WHERE user_id = $1 AND is_active`, userID))
}

// ListPseudonyms returns active and retired pseudonyms, newest first.
func (s *Store) ListPseudonyms(ctx context.Context, userID string) ([]Pseudonym, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+pseudonymColumns+`
		FROM auth.pseudonyms WHERE user_id = $1 ORDER BY created_at DESC, id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Pseudonym
	for rows.Next() {
		var p Pseudonym
		if err := rows.Scan(&p.ID, &p.UserID, &p.Handle, &p.Bio, &p.AvatarURL, &p.IsActive, &p.CreatedAt, &p.RetiredAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// HandleExists reports whether a handle has ever existed. Handles are unique
// forever, including retired rows.
func (s *Store) HandleExists(ctx context.Context, handle string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM auth.pseudonyms WHERE handle = $1)`, handle).Scan(&exists)
	return exists, err
}

// GetPseudonymProfile returns the public profile for a handle.
func (s *Store) GetPseudonymProfile(ctx context.Context, handle string) (*PseudonymProfile, error) {
	var p PseudonymProfile
	err := s.pool.QueryRow(ctx, `SELECT p.id, p.handle, p.bio, p.avatar_url, u.role, p.created_at
		FROM auth.pseudonyms p JOIN auth.users u ON u.id = p.user_id
		WHERE p.handle = $1`, handle).
		Scan(&p.ID, &p.Handle, &p.Bio, &p.AvatarURL, &p.Role, &p.JoinedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// UpdateLastLogin records a successful login.
func (s *Store) UpdateLastLogin(ctx context.Context, userID string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE auth.users SET last_login_at = $2, updated_at = $2 WHERE id = $1`, userID, at)
	return err
}

// SetEmailVerified marks the account email as verified.
func (s *Store) SetEmailVerified(ctx context.Context, tx pgx.Tx, userID string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE auth.users
		SET email_verified_at = COALESCE(email_verified_at, $2), updated_at = $2
		WHERE id = $1`, userID, at)
	return err
}

// UpdatePassword replaces the bcrypt hash and bumps token_version.
func (s *Store) UpdatePassword(ctx context.Context, tx pgx.Tx, userID, hash string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE auth.users
		SET password_hash = $2, token_version = token_version + 1, updated_at = $3
		WHERE id = $1`, userID, hash, at)
	return err
}

// UpdateProfile updates the active pseudonym profile.
func (s *Store) UpdateProfile(ctx context.Context, tx pgx.Tx, pseudonymID string, bio, avatarURL *string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE auth.pseudonyms
		SET bio = $2, avatar_url = $3 WHERE id = $1`, pseudonymID, bio, avatarURL)
	return err
}

// InsertToken stores a one-time or refresh token hash.
func (s *Store) InsertToken(ctx context.Context, tx pgx.Tx, t AuthToken) error {
	_, err := tx.Exec(ctx, `INSERT INTO auth.auth_tokens
		(id, user_id, token_hash, purpose, family_id, expires_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		t.ID, t.UserID, t.TokenHash, t.Purpose, t.FamilyID, t.ExpiresAt, t.CreatedAt)
	return err
}

// ConsumeToken atomically consumes a one-time token.
func (s *Store) ConsumeToken(ctx context.Context, tx pgx.Tx, hash, purpose string) (*AuthToken, error) {
	var t AuthToken
	err := tx.QueryRow(ctx, `UPDATE auth.auth_tokens
		SET consumed_at = now()
		WHERE token_hash = $1 AND purpose = $2 AND consumed_at IS NULL AND expires_at > now()
		RETURNING id, user_id, token_hash, purpose, family_id, expires_at, consumed_at, created_at`,
		hash, purpose).
		Scan(&t.ID, &t.UserID, &t.TokenHash, &t.Purpose, &t.FamilyID, &t.ExpiresAt, &t.ConsumedAt, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// GetTokenByHash returns any token row for reuse detection.
func (s *Store) GetTokenByHash(ctx context.Context, hash string) (*AuthToken, error) {
	var t AuthToken
	err := s.pool.QueryRow(ctx, `SELECT id, user_id, token_hash, purpose, family_id, expires_at, consumed_at, created_at
		FROM auth.auth_tokens WHERE token_hash = $1`, hash).
		Scan(&t.ID, &t.UserID, &t.TokenHash, &t.Purpose, &t.FamilyID, &t.ExpiresAt, &t.ConsumedAt, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ConsumeRefresh atomically consumes a refresh token inside a transaction.
func (s *Store) ConsumeRefresh(ctx context.Context, tx pgx.Tx, hash string) (*AuthToken, error) {
	var t AuthToken
	err := tx.QueryRow(ctx, `UPDATE auth.auth_tokens
		SET consumed_at = now()
		WHERE token_hash = $1 AND purpose = 'REFRESH' AND consumed_at IS NULL AND expires_at > now()
		RETURNING id, user_id, token_hash, purpose, family_id, expires_at, consumed_at, created_at`, hash).
		Scan(&t.ID, &t.UserID, &t.TokenHash, &t.Purpose, &t.FamilyID, &t.ExpiresAt, &t.ConsumedAt, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// DeleteRefreshFamily revokes an entire refresh token family.
func (s *Store) DeleteRefreshFamily(ctx context.Context, familyID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM auth.auth_tokens WHERE family_id = $1`, familyID)
	return err
}

// DeleteRefreshFamilyTx revokes a family inside a transaction.
func (s *Store) DeleteRefreshFamilyTx(ctx context.Context, tx pgx.Tx, familyID string) error {
	_, err := tx.Exec(ctx, `DELETE FROM auth.auth_tokens WHERE family_id = $1`, familyID)
	return err
}

// DeleteAllRefreshTokens revokes every refresh token of a user.
func (s *Store) DeleteAllRefreshTokens(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `DELETE FROM auth.auth_tokens WHERE user_id = $1 AND purpose = 'REFRESH'`, userID)
	return err
}

// WithTx runs fn in a transaction and commits on success.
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

// NewID returns a UUID v7, the operational primary key format.
func NewID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// NewOpaqueToken returns a 256-bit URL-safe token and its SHA-256 hash.
func NewOpaqueToken() (raw, hash string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(b)
	return raw, HashToken(raw), nil
}

// HashToken returns the hex SHA-256 of a raw token.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// IsUniqueViolation reports whether err is a unique constraint violation,
// optionally on a specific constraint name.
func IsUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return false
	}
	return constraint == "" || pgErr.ConstraintName == constraint
}
