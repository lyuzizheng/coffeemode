//go:build integration

package integration

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// MustTruncateAll truncates all transactional tables in FK-safe order while
// preserving the seeded CafeMood service account profile row.
func (h *Harness) MustTruncateAll(ctx context.Context) error {
	tables := []string{
		"checkin_likes",
		"checkins",
		"navigations",
		"cafes",
		"image_upload_intents",
		"helpful_ranking_entries",
		"helpful_ranking_runs",
		"profile_city_backfill_audit",
		"beta_allowlist",
		"runtime_config",
		"auth_session",
		"auth_account",
		"auth_verification",
		"auth_user",
	}
	stmt := fmt.Sprintf("TRUNCATE %s RESTART IDENTITY CASCADE", strings.Join(tables, ", "))
	if _, err := h.DB.ExecContext(ctx, stmt); err != nil {
		return fmt.Errorf("truncate transactional tables: %w", err)
	}
	if _, err := h.DB.ExecContext(ctx, "DELETE FROM profiles WHERE id <> $1", ServiceAccountID); err != nil {
		return fmt.Errorf("delete non-service profiles: %w", err)
	}
	if _, err := h.DB.ExecContext(
		ctx,
		`INSERT INTO profiles (id, display_name) VALUES ($1, 'CafeMood') ON CONFLICT (id) DO NOTHING`,
		ServiceAccountID,
	); err != nil {
		return fmt.Errorf("ensure service account profile: %w", err)
	}
	return nil
}

// SeedUserSession inserts real auth_user, auth_session, profiles, and optional
// beta_allowlist rows and returns a ready-to-use SeededUser.
func (h *Harness) SeedUserSession(ctx context.Context, email, displayName string, allowBeta bool) (*SeededUser, error) {
	return h.seedUserWithExpiry(ctx, email, displayName, allowBeta, time.Now().UTC().Add(24*time.Hour))
}

// SeedExpiredSession inserts a user whose auth_session is already expired.
func (h *Harness) SeedExpiredSession(ctx context.Context, email, displayName string) (*SeededUser, error) {
	return h.seedUserWithExpiry(ctx, email, displayName, true, time.Now().UTC().Add(-1*time.Hour))
}

func (h *Harness) seedUserWithExpiry(
	ctx context.Context,
	email, displayName string,
	allowBeta bool,
	expiresAt time.Time,
) (*SeededUser, error) {
	userID := uuid.NewString()
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if displayName == "" {
		displayName = "Test User"
	}
	sessionToken := "tok_" + strings.ReplaceAll(uuid.NewString(), "-", "")

	if _, err := h.DB.ExecContext(
		ctx,
		`INSERT INTO auth_user (id, name, email, email_verified) VALUES ($1, $2, $3, true)`,
		userID, displayName, normEmail,
	); err != nil {
		return nil, fmt.Errorf("insert auth_user: %w", err)
	}
	if _, err := h.DB.ExecContext(
		ctx,
		`INSERT INTO auth_session (expires_at, token, user_id) VALUES ($1, $2, $3)`,
		expiresAt, sessionToken, userID,
	); err != nil {
		return nil, fmt.Errorf("insert auth_session: %w", err)
	}
	if _, err := h.DB.ExecContext(
		ctx,
		`INSERT INTO profiles (id, display_name) VALUES ($1, $2)`,
		userID, displayName,
	); err != nil {
		return nil, fmt.Errorf("insert profiles: %w", err)
	}
	if allowBeta {
		if _, err := h.DB.ExecContext(
			ctx,
			`INSERT INTO beta_allowlist (email) VALUES ($1) ON CONFLICT (email) DO NOTHING`,
			normEmail,
		); err != nil {
			return nil, fmt.Errorf("insert beta_allowlist: %w", err)
		}
	}

	return &SeededUser{
		UserID:       userID,
		Email:        normEmail,
		DisplayName:  displayName,
		SessionToken: sessionToken,
		CookieHeader: "cm_auth.session_token=" + sessionToken,
	}, nil
}
