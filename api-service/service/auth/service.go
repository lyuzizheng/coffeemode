// Package auth implements Better Auth session verification, sliding 24h expiry
// refresh, session deletion, and closed-beta allowlist checks.
package auth

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"coffeemode-api/common/logger"
	dalauth "coffeemode-api/dal/auth"
	"coffeemode-api/dto"
	"coffeemode-api/util"
	"coffeemode-api/util/async"
)

// ErrSessionNotFound indicates the presented session token is empty, unknown, or expired.
var ErrSessionNotFound = errors.New("session not found")

const (
	// SessionExpiresIn matches web/lib/auth/env.ts AUTH_SESSION_EXPIRES_IN_SECONDS (7 days).
	SessionExpiresIn = 7 * 24 * time.Hour
	// SessionUpdateAge matches web/lib/auth/env.ts AUTH_SESSION_UPDATE_AGE_SECONDS (24 hours).
	SessionUpdateAge = 24 * time.Hour

	refreshTaskTimeout = 3 * time.Second
)

// Clock supplies the current time (injectable in unit tests).
type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// Service defines the domain operations for auth sessions and closed-beta admission.
type Service interface {
	ResolveSession(ctx context.Context, rawCookieToken string) (*util.AuthContext, error)
	IsBetaAllowed(ctx context.Context, email string) (bool, error)
	DeleteSession(ctx context.Context, rawCookieToken string) error
	InspectSession(ctx context.Context, authCtx *util.AuthContext, betaEnabled bool) (*dto.SessionResponse, error)
}

type service struct {
	repo  dalauth.Repository
	clock Clock
}

var defaultService Service

// Init initializes the package-level auth service singleton.
func Init(repo dalauth.Repository) {
	defaultService = NewService(repo, realClock{})
}

// GetService returns the package-level auth service singleton.
func GetService() Service {
	return defaultService
}

// SetService replaces the package-level auth service singleton (intended for tests).
func SetService(svc Service) {
	defaultService = svc
}

// NewService constructs a testable auth Service with explicit repository and clock.
func NewService(repo dalauth.Repository, clk Clock) Service {
	if clk == nil {
		clk = realClock{}
	}
	return &service{
		repo:  repo,
		clock: clk,
	}
}

// StripTokenSignature percent-decodes (matching JS decodeURIComponent) and strips
// the Better Auth `.signature` suffix from a raw session cookie value.
func StripTokenSignature(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	decoded := trimmed
	if unescaped, err := url.PathUnescape(trimmed); err == nil {
		decoded = unescaped
	}
	if dot := strings.LastIndexByte(decoded, '.'); dot > 0 {
		return decoded[:dot]
	}
	return decoded
}

// NormalizeBetaEmail returns the canonical trim + lowercase representation used in beta_allowlist.
func NormalizeBetaEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func (s *service) ResolveSession(ctx context.Context, rawCookieToken string) (*util.AuthContext, error) {
	token := StripTokenSignature(rawCookieToken)
	if token == "" {
		return nil, ErrSessionNotFound
	}

	rec, found, err := s.repo.FindSessionByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrSessionNotFound
	}

	now := s.clock.Now()
	if !rec.ExpiresAt.After(now) {
		if delErr := s.repo.DeleteSessionByID(ctx, rec.ID); delErr != nil {
			logger.CtxWarnf(ctx, "[service.auth] failed deleting expired session id=%s: %v", rec.ID, delErr)
		}
		return nil, ErrSessionNotFound
	}

	refreshed := false
	if now.Sub(rec.UpdatedAt) >= SessionUpdateAge {
		refreshed = true
		newExpiry := now.Add(SessionExpiresIn)
		sessionID := rec.ID
		async.GoWithTimeout(
			context.WithoutCancel(ctx),
			"auth.refresh_session",
			refreshTaskTimeout,
			func(bgCtx context.Context) {
				if _, refreshErr := s.repo.RefreshSessionExpiry(bgCtx, sessionID, newExpiry); refreshErr != nil {
					logger.CtxWarnf(bgCtx, "[service.auth] sliding refresh failed session_id=%s: %v", sessionID, refreshErr)
				}
			},
		)
	}

	return &util.AuthContext{
		UserID:           rec.UserID,
		Email:            rec.Email,
		Name:             rec.Name,
		Image:            rec.Image,
		SessionID:        rec.ID,
		SessionRefreshed: refreshed,
	}, nil
}

func (s *service) IsBetaAllowed(ctx context.Context, email string) (bool, error) {
	normalized := NormalizeBetaEmail(email)
	if normalized == "" {
		return false, nil
	}
	return s.repo.IsBetaEmailAllowed(ctx, normalized)
}

func (s *service) DeleteSession(ctx context.Context, rawCookieToken string) error {
	token := StripTokenSignature(rawCookieToken)
	if token == "" {
		return nil
	}
	return s.repo.DeleteSessionByToken(ctx, token)
}

func (s *service) InspectSession(
	ctx context.Context,
	authCtx *util.AuthContext,
	betaEnabled bool,
) (*dto.SessionResponse, error) {
	if authCtx == nil || authCtx.UserID == "" {
		if !betaEnabled {
			return &dto.SessionResponse{
				User:        nil,
				BetaEnabled: false,
				BetaAllowed: true,
				BetaReason:  dto.BetaReasonOpen,
			}, nil
		}
		return &dto.SessionResponse{
			User:        nil,
			BetaEnabled: true,
			BetaAllowed: false,
			BetaReason:  dto.BetaReasonUnauthenticated,
		}, nil
	}

	user := &dto.SessionUser{
		ID:    authCtx.UserID,
		Email: optionalStringPtr(authCtx.Email),
		Name:  optionalStringPtr(authCtx.Name),
		Image: optionalStringPtr(authCtx.Image),
	}

	if !betaEnabled {
		return &dto.SessionResponse{
			User:        user,
			BetaEnabled: false,
			BetaAllowed: true,
			BetaReason:  dto.BetaReasonOpen,
		}, nil
	}

	allowed, err := s.IsBetaAllowed(ctx, authCtx.Email)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return &dto.SessionResponse{
			User:        user,
			BetaEnabled: true,
			BetaAllowed: false,
			BetaReason:  dto.BetaReasonNotAllowlisted,
		}, nil
	}
	return &dto.SessionResponse{
		User:        user,
		BetaEnabled: true,
		BetaAllowed: true,
		BetaReason:  dto.BetaReasonAllowlisted,
	}, nil
}

func optionalStringPtr(raw string) *string {
	if raw == "" {
		return nil
	}
	v := raw
	return &v
}
