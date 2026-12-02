package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/zerocool979/olion/pkg/httpx"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/outbox"
	"golang.org/x/crypto/bcrypt"
)

// Service implements the Auth Service business rules.
type Service struct {
	cfg      Config
	store    *Store
	signer   *Signer
	mailer   Mailer
	outbox   *outbox.Writer
	logger   *logx.Logger
	reserved []string
}

// NewService wires the service.
func NewService(cfg Config, store *Store, signer *Signer, mailer Mailer, writer *outbox.Writer, logger *logx.Logger) *Service {
	reserved := []string{"admin", "administrator", "moderator", "olion", "system", "support", "root", "official", "staff", "help"}
	return &Service{cfg: cfg, store: store, signer: signer, mailer: mailer, outbox: writer, logger: logger, reserved: reserved}
}

// LoginResult is returned by login and refresh.
type LoginResult struct {
	User         *User
	Pseudonym    *Pseudonym
	AccessToken  string
	ExpiresIn    int
	RefreshToken string
}

// Register creates an account, a server-generated pseudonym and the
// user.registered event. A verification email is sent after commit.
func (s *Service) Register(ctx context.Context, email, password, traceID string) (*User, *Pseudonym, *httpx.Error) {
	email = NormalizeEmail(email)
	if !ValidateEmail(email) {
		return nil, nil, httpx.ValidationFailed(httpx.FieldError{Field: "email", Issue: "INVALID", Message: "Format email tidak valid."})
	}
	if msg := PasswordError(password); msg != "" {
		return nil, nil, httpx.ValidationFailed(httpx.FieldError{Field: "password", Issue: "INVALID", Message: msg})
	}

	handle, err := s.uniqueHandle(ctx)
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}
	userID, err := NewID()
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}
	pseudonymID, err := NewID()
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.cfg.BcryptCost)
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}
	now := time.Now().UTC()
	user := &User{
		ID: userID, Email: email, PasswordHash: string(hash), Role: "USER", Status: "ACTIVE",
		TokenVersion: 0, ActorRef: ActorRef(s.cfg.ActorRefSecret, userID),
		CreatedAt: now, UpdatedAt: now,
	}
	pseudonym := &Pseudonym{ID: pseudonymID, UserID: userID, Handle: handle, IsActive: true, CreatedAt: now}

	verifyRaw, verifyHash, err := NewOpaqueToken()
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}
	verifyID, err := NewID()
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}
	verifyToken := AuthToken{
		ID: verifyID, UserID: userID, TokenHash: verifyHash, Purpose: "EMAIL_VERIFY",
		ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now,
	}
	event, err := outbox.Build("user.registered", outbox.ProducerAuth, "user", user.ActorRef,
		user.ActorRef, traceID, map[string]any{
			"registration_method": "PASSWORD",
			"role":                "USER",
			"pseudonym_id":        pseudonymID,
		}, now)
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}

	err = s.store.WithTx(ctx, func(tx pgx.Tx) error {
		if err := s.store.CreateUser(ctx, tx, *user); err != nil {
			return err
		}
		if err := s.store.CreatePseudonym(ctx, tx, *pseudonym); err != nil {
			return err
		}
		if err := s.store.InsertToken(ctx, tx, verifyToken); err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	})
	if err != nil {
		if IsUniqueViolation(err, "") {
			return nil, nil, httpx.Conflict(httpx.CodeConflict, "Email sudah terdaftar.")
		}
		return nil, nil, httpx.Internal(err)
	}

	s.sendVerification(email, handle, verifyRaw)
	return user, pseudonym, nil
}

// Login validates credentials and creates a new refresh token family.
func (s *Service) Login(ctx context.Context, email, password, traceID string) (*LoginResult, *httpx.Error) {
	email = NormalizeEmail(email)
	user, err := s.store.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// Equalize the expensive path to reduce account enumeration.
			_ = bcrypt.CompareHashAndPassword([]byte("$2a$12$C6UzMDM.H6dfI/f/IKcEeO5h5n5r5M5v5R5r5M5v5R5r5M5v5R5r5"), []byte(password))
			return nil, httpx.InvalidCredentials()
		}
		return nil, httpx.Internal(err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return nil, httpx.InvalidCredentials()
	}
	if user.Status != "ACTIVE" {
		return nil, httpx.NewError(http.StatusForbidden, httpx.CodeAccountDisabled, "Akun Anda sedang dinonaktifkan.")
	}
	if user.EmailVerifiedAt == nil {
		return nil, httpx.NewError(http.StatusForbidden, httpx.CodeEmailNotVerified, "Verifikasi email Anda terlebih dahulu.")
	}
	pseudonym, err := s.store.GetActivePseudonym(ctx, user.ID)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	now := time.Now().UTC()
	refreshRaw, refreshHash, err := NewOpaqueToken()
	if err != nil {
		return nil, httpx.Internal(err)
	}
	familyID, err := NewID()
	if err != nil {
		return nil, httpx.Internal(err)
	}
	tokenID, err := NewID()
	if err != nil {
		return nil, httpx.Internal(err)
	}
	token := AuthToken{
		ID: tokenID, UserID: user.ID, TokenHash: refreshHash, Purpose: "REFRESH",
		FamilyID: &familyID, ExpiresAt: now.Add(s.cfg.RefreshTTL), CreatedAt: now,
	}
	if err := s.store.WithTx(ctx, func(tx pgx.Tx) error {
		if err := s.store.InsertToken(ctx, tx, token); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE auth.users SET last_login_at = $2, updated_at = $2 WHERE id = $1`, user.ID, now)
		return err
	}); err != nil {
		return nil, httpx.Internal(err)
	}
	access, expiresIn, err := s.signer.Sign(*user, *pseudonym)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	// The login event is intentionally written after the session is usable;
	// a failed outbox write must not block authentication.
	event, buildErr := outbox.Build("user.login_succeeded", outbox.ProducerAuth, "user", user.ActorRef,
		user.ActorRef, traceID, map[string]any{"auth_method": "PASSWORD"}, now)
	if buildErr == nil {
		_ = s.store.WithTx(ctx, func(tx pgx.Tx) error { return s.outbox.Write(ctx, tx, event) })
	}
	return &LoginResult{User: user, Pseudonym: pseudonym, AccessToken: access, ExpiresIn: expiresIn, RefreshToken: refreshRaw}, nil
}

// Refresh rotates a refresh token and issues a new access token.
func (s *Service) Refresh(ctx context.Context, raw string) (*LoginResult, *httpx.Error) {
	if strings.TrimSpace(raw) == "" {
		return nil, httpx.Unauthenticated("Sesi tidak ditemukan. Silakan masuk kembali.")
	}
	hash := HashToken(raw)
	current, err := s.store.GetTokenByHash(ctx, hash)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.Unauthenticated("Sesi tidak valid. Silakan masuk kembali.")
		}
		return nil, httpx.Internal(err)
	}
	if current.Purpose != "REFRESH" || current.FamilyID == nil {
		return nil, httpx.Unauthenticated("Sesi tidak valid. Silakan masuk kembali.")
	}
	if current.ConsumedAt != nil {
		// Reuse of a rotated token revokes the whole family.
		_ = s.store.DeleteRefreshFamily(ctx, *current.FamilyID)
		return nil, httpx.Unauthenticated("Sesi sudah digunakan. Silakan masuk kembali.")
	}
	if time.Now().UTC().After(current.ExpiresAt) {
		return nil, httpx.Unauthenticated("Sesi telah berakhir. Silakan masuk kembali.")
	}

	now := time.Now().UTC()
	newRaw, newHash, err := NewOpaqueToken()
	if err != nil {
		return nil, httpx.Internal(err)
	}
	newID, err := NewID()
	if err != nil {
		return nil, httpx.Internal(err)
	}
	newToken := AuthToken{
		ID: newID, UserID: current.UserID, TokenHash: newHash, Purpose: "REFRESH",
		FamilyID: current.FamilyID, ExpiresAt: now.Add(s.cfg.RefreshTTL), CreatedAt: now,
	}
	var user *User
	var pseudonym *Pseudonym
	err = s.store.WithTx(ctx, func(tx pgx.Tx) error {
		if _, err := s.store.ConsumeRefresh(ctx, tx, hash); err != nil {
			return err
		}
		if err := s.store.InsertToken(ctx, tx, newToken); err != nil {
			return err
		}
		var e error
		user, e = s.store.GetUserByID(ctx, current.UserID)
		if e != nil {
			return e
		}
		pseudonym, e = s.store.GetActivePseudonym(ctx, current.UserID)
		return e
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.Unauthenticated("Sesi tidak valid. Silakan masuk kembali.")
		}
		return nil, httpx.Internal(err)
	}
	if user.Status != "ACTIVE" {
		return nil, httpx.NewError(http.StatusForbidden, httpx.CodeAccountDisabled, "Akun Anda sedang dinonaktifkan.")
	}
	if user.EmailVerifiedAt == nil {
		return nil, httpx.NewError(http.StatusForbidden, httpx.CodeEmailNotVerified, "Verifikasi email Anda terlebih dahulu.")
	}
	access, expiresIn, err := s.signer.Sign(*user, *pseudonym)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	return &LoginResult{User: user, Pseudonym: pseudonym, AccessToken: access, ExpiresIn: expiresIn, RefreshToken: newRaw}, nil
}

// Logout revokes the presented refresh token family. It always succeeds.
func (s *Service) Logout(ctx context.Context, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	t, err := s.store.GetTokenByHash(ctx, HashToken(raw))
	if err != nil {
		return
	}
	if t.FamilyID != nil {
		_ = s.store.DeleteRefreshFamily(ctx, *t.FamilyID)
	}
}

// RequestEmailVerification always reports acceptance without revealing whether
// the account exists or is already verified.
func (s *Service) RequestEmailVerification(ctx context.Context, email string) {
	email = NormalizeEmail(email)
	if !ValidateEmail(email) {
		return
	}
	user, err := s.store.GetUserByEmail(ctx, email)
	if err != nil || user.EmailVerifiedAt != nil {
		return
	}
	raw, hash, err := NewOpaqueToken()
	if err != nil {
		return
	}
	id, err := NewID()
	if err != nil {
		return
	}
	now := time.Now().UTC()
	token := AuthToken{ID: id, UserID: user.ID, TokenHash: hash, Purpose: "EMAIL_VERIFY", ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now}
	if err := s.store.WithTx(ctx, func(tx pgx.Tx) error { return s.store.InsertToken(ctx, tx, token) }); err != nil {
		s.logger.Error(ctx, "gagal menyimpan token verifikasi", err, nil)
		return
	}
	s.sendVerification(user.Email, "", raw)
}

// ConfirmEmail consumes a verification token and marks the email verified.
func (s *Service) ConfirmEmail(ctx context.Context, raw string) *httpx.Error {
	if strings.TrimSpace(raw) == "" {
		return httpx.BadRequest("Token verifikasi wajib diisi.")
	}
	err := s.store.WithTx(ctx, func(tx pgx.Tx) error {
		t, err := s.store.ConsumeToken(ctx, tx, HashToken(raw), "EMAIL_VERIFY")
		if err != nil {
			return err
		}
		return s.store.SetEmailVerified(ctx, tx, t.UserID, time.Now().UTC())
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return httpx.BadRequest("Token verifikasi tidak valid atau sudah kedaluwarsa.")
		}
		return httpx.Internal(err)
	}
	return nil
}

// ForgotPassword always reports acceptance.
func (s *Service) ForgotPassword(ctx context.Context, email string) {
	email = NormalizeEmail(email)
	if !ValidateEmail(email) {
		return
	}
	user, err := s.store.GetUserByEmail(ctx, email)
	if err != nil {
		return
	}
	raw, hash, err := NewOpaqueToken()
	if err != nil {
		return
	}
	id, err := NewID()
	if err != nil {
		return
	}
	now := time.Now().UTC()
	token := AuthToken{ID: id, UserID: user.ID, TokenHash: hash, Purpose: "PASSWORD_RESET", ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	if err := s.store.WithTx(ctx, func(tx pgx.Tx) error { return s.store.InsertToken(ctx, tx, token) }); err != nil {
		s.logger.Error(ctx, "gagal menyimpan token reset", err, nil)
		return
	}
	s.mailer.Send(ctx, user.Email, "Reset password OLION",
		"Kami menerima permintaan untuk mengatur ulang password akun OLION Anda.\n\n"+
			s.cfg.AppBaseURL+"/reset-password?token="+raw+"\n\nJika Anda tidak meminta ini, abaikan email ini.")
}

// ResetPassword consumes a reset token, changes the password and revokes all
// refresh tokens.
func (s *Service) ResetPassword(ctx context.Context, raw, newPassword string) *httpx.Error {
	if strings.TrimSpace(raw) == "" {
		return httpx.BadRequest("Token reset wajib diisi.")
	}
	if msg := PasswordError(newPassword); msg != "" {
		return httpx.ValidationFailed(httpx.FieldError{Field: "new_password", Issue: "INVALID", Message: msg})
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), s.cfg.BcryptCost)
	if err != nil {
		return httpx.Internal(err)
	}
	err = s.store.WithTx(ctx, func(tx pgx.Tx) error {
		t, err := s.store.ConsumeToken(ctx, tx, HashToken(raw), "PASSWORD_RESET")
		if err != nil {
			return err
		}
		if err := s.store.UpdatePassword(ctx, tx, t.UserID, string(hash), time.Now().UTC()); err != nil {
			return err
		}
		return s.store.DeleteAllRefreshTokens(ctx, tx, t.UserID)
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return httpx.BadRequest("Token reset tidak valid atau sudah kedaluwarsa.")
		}
		return httpx.Internal(err)
	}
	return nil
}

// ChangePassword verifies the current password, updates it and revokes all
// refresh tokens.
func (s *Service) ChangePassword(ctx context.Context, userID, current, newPassword string) *httpx.Error {
	if current == "" {
		return httpx.ValidationFailed(httpx.FieldError{Field: "current_password", Issue: "REQUIRED", Message: "Password saat ini wajib diisi."})
	}
	if msg := PasswordError(newPassword); msg != "" {
		return httpx.ValidationFailed(httpx.FieldError{Field: "new_password", Issue: "INVALID", Message: msg})
	}
	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return httpx.Unauthenticated("Sesi tidak valid. Silakan masuk kembali.")
	}
	if user.Status != "ACTIVE" {
		return httpx.NewError(http.StatusForbidden, httpx.CodeAccountDisabled, "Akun Anda sedang dinonaktifkan.")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(current)); err != nil {
		return httpx.InvalidCredentials()
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), s.cfg.BcryptCost)
	if err != nil {
		return httpx.Internal(err)
	}
	if err := s.store.WithTx(ctx, func(tx pgx.Tx) error {
		if err := s.store.UpdatePassword(ctx, tx, userID, string(hash), time.Now().UTC()); err != nil {
			return err
		}
		return s.store.DeleteAllRefreshTokens(ctx, tx, userID)
	}); err != nil {
		return httpx.Internal(err)
	}
	return nil
}

// Me returns the private account view and active pseudonym.
func (s *Service) Me(ctx context.Context, userID string) (*User, *Pseudonym, *httpx.Error) {
	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return nil, nil, httpx.Unauthenticated("Sesi tidak valid. Silakan masuk kembali.")
	}
	if user.Status != "ACTIVE" {
		return nil, nil, httpx.NewError(http.StatusForbidden, httpx.CodeAccountDisabled, "Akun Anda sedang dinonaktifkan.")
	}
	pseudonym, err := s.store.GetActivePseudonym(ctx, userID)
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}
	return user, pseudonym, nil
}

// UpdateProfile updates bio and/or avatar_url. Nil pointers with set=true clear
// the column; set=false leaves it unchanged.
func (s *Service) UpdateProfile(ctx context.Context, userID string, bioSet bool, bio *string, avatarSet bool, avatar *string) (*Pseudonym, *httpx.Error) {
	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return nil, httpx.Unauthenticated("Sesi tidak valid. Silakan masuk kembali.")
	}
	if user.Status != "ACTIVE" {
		return nil, httpx.NewError(http.StatusForbidden, httpx.CodeAccountDisabled, "Akun Anda sedang dinonaktifkan.")
	}
	if bioSet && bio != nil && len([]rune(*bio)) > 300 {
		return nil, httpx.ValidationFailed(httpx.FieldError{Field: "bio", Issue: "TOO_LONG", Message: "Bio maksimal 300 karakter."})
	}
	if avatarSet && avatar != nil {
		if len(*avatar) > 2048 {
			return nil, httpx.ValidationFailed(httpx.FieldError{Field: "avatar_url", Issue: "TOO_LONG", Message: "URL avatar maksimal 2048 karakter."})
		}
		if *avatar != "" && !strings.HasPrefix(*avatar, "https://") && !strings.HasPrefix(*avatar, "http://") {
			return nil, httpx.ValidationFailed(httpx.FieldError{Field: "avatar_url", Issue: "INVALID", Message: "URL avatar harus http atau https."})
		}
	}
	active, err := s.store.GetActivePseudonym(ctx, userID)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	newBio := active.Bio
	newAvatar := active.AvatarURL
	if bioSet {
		newBio = bio
	}
	if avatarSet {
		newAvatar = avatar
	}
	if err := s.store.WithTx(ctx, func(tx pgx.Tx) error {
		return s.store.UpdateProfile(ctx, tx, active.ID, newBio, newAvatar, time.Now().UTC())
	}); err != nil {
		return nil, httpx.Internal(err)
	}
	active.Bio = newBio
	active.AvatarURL = newAvatar
	return active, nil
}

// PublicProfile returns the public projection for a handle.
func (s *Service) PublicProfile(ctx context.Context, handle string) (*PseudonymProfile, *httpx.Error) {
	p, err := s.store.GetPseudonymProfile(ctx, strings.TrimSpace(handle))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, httpx.NotFound("Pseudonim tidak ditemukan.")
		}
		return nil, httpx.Internal(err)
	}
	return p, nil
}

// ListPseudonyms returns active and retired pseudonyms.
func (s *Service) ListPseudonyms(ctx context.Context, userID string) ([]Pseudonym, *httpx.Error) {
	list, err := s.store.ListPseudonyms(ctx, userID)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	return list, nil
}

// ChangePseudonym enforces the 30-day cooldown, retires the old handle forever
// and emits pseudonym.changed.
func (s *Service) ChangePseudonym(ctx context.Context, userID, handle, traceID string) (*Pseudonym, *httpx.Error) {
	clean, ok := ValidateHandle(handle, s.reserved)
	if !ok {
		return nil, httpx.ValidationFailed(httpx.FieldError{
			Field: "handle", Issue: "INVALID",
			Message: "Handle harus 3-30 karakter [A-Za-z0-9_] dan bukan kata terlarang.",
		})
	}
	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return nil, httpx.Unauthenticated("Sesi tidak valid. Silakan masuk kembali.")
	}
	if user.Status != "ACTIVE" {
		return nil, httpx.NewError(http.StatusForbidden, httpx.CodeAccountDisabled, "Akun Anda sedang dinonaktifkan.")
	}
	exists, err := s.store.HandleExists(ctx, clean)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	if exists {
		return nil, httpx.Conflict(httpx.CodePseudonymTaken, "Handle sudah digunakan.")
	}
	active, err := s.store.GetActivePseudonym(ctx, userID)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	availableAt := active.CreatedAt.Add(s.cfg.PseudonymCooldown)
	if time.Now().UTC().Before(availableAt) {
		e := httpx.Conflict(httpx.CodePseudonymCooldown, "Anda belum dapat mengganti pseudonim.")
		e.Details = append(e.Details, httpx.FieldError{
			Field: "handle", Issue: "COOLDOWN",
			Message:     "Pseudonim dapat diganti setelah " + httpx.FormatTime(availableAt) + ".",
			AvailableAt: httpx.FormatTime(availableAt),
		})
		return nil, e
	}
	newID, err := NewID()
	if err != nil {
		return nil, httpx.Internal(err)
	}
	now := time.Now().UTC()
	next := &Pseudonym{ID: newID, UserID: userID, Handle: clean, IsActive: true, CreatedAt: now}
	event, err := outbox.Build("pseudonym.changed", outbox.ProducerAuth, "pseudonym", newID,
		user.ActorRef, traceID, map[string]any{
			"pseudonym_id":          newID,
			"previous_pseudonym_id": active.ID,
			"reason":                "USER_REQUEST",
		}, now)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	err = s.store.WithTx(ctx, func(tx pgx.Tx) error {
		if err := s.store.RetirePseudonym(ctx, tx, active.ID, now); err != nil {
			return err
		}
		if err := s.store.CreatePseudonym(ctx, tx, *next); err != nil {
			return err
		}
		return s.outbox.Write(ctx, tx, event)
	})
	if err != nil {
		if IsUniqueViolation(err, "") {
			return nil, httpx.Conflict(httpx.CodePseudonymTaken, "Handle sudah digunakan.")
		}
		return nil, httpx.Internal(err)
	}
	return next, nil
}

// Availability reports whether a handle is syntactically valid and unused.
func (s *Service) Availability(ctx context.Context, handle string) (string, bool, *httpx.Error) {
	clean, ok := ValidateHandle(handle, s.reserved)
	if !ok {
		return clean, false, httpx.ValidationFailed(httpx.FieldError{
			Field: "handle", Issue: "INVALID",
			Message: "Handle harus 3-30 karakter [A-Za-z0-9_] dan bukan kata terlarang.",
		})
	}
	exists, err := s.store.HandleExists(ctx, clean)
	if err != nil {
		return clean, false, httpx.Internal(err)
	}
	return clean, !exists, nil
}

func (s *Service) uniqueHandle(ctx context.Context) (string, error) {
	for i := 0; i < 12; i++ {
		handle := GenerateHandle()
		exists, err := s.store.HandleExists(ctx, handle)
		if err != nil {
			return "", err
		}
		if !exists {
			return handle, nil
		}
	}
	return "", fmt.Errorf("tidak dapat membuat handle unik")
}

func (s *Service) sendVerification(email, _ string, raw string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = s.mailer.Send(ctx, email, "Verifikasi email OLION",
		"Selamat datang di OLION.\n\nVerifikasi email Anda melalui tautan berikut:\n\n"+
			s.cfg.AppBaseURL+"/verify-email?token="+raw+"\n\nTautan berlaku 24 jam.")
}
