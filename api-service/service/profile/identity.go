package profile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/config"
	dalprofile "coffeemode-api/dal/profile"
	"coffeemode-api/dto"
	"coffeemode-api/util/validation"
)

const (
	identityUpdateMaxAttempts = 5
	handleRandomSuffixBytes   = 2
)

var (
	nonAlnumRunRe = regexp.MustCompile(`[^a-z0-9]+`)
	startsAlnumRe = regexp.MustCompile(`^[a-z0-9]`)
)

// ValidatePublicHandle reports whether handle matches CoffeeMode's public handle regex.
func ValidatePublicHandle(handle string) bool {
	rules := config.ProductConfig.Profile.Handle
	minLen := rules.MinChars
	maxLen := rules.MaxChars
	if len(handle) < minLen || len(handle) > maxLen {
		return false
	}
	for i := 0; i < len(handle); i++ {
		c := handle[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlnum {
			return false
		}
		if !isAlnum && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// SlugifyDisplayName derives a clean base slug from display_name, falling back to "nomad".
func SlugifyDisplayName(displayName string) string {
	slug := strings.ToLower(displayName)
	slug = nonAlnumRunRe.ReplaceAllString(slug, "-")
	slug = strings.Trim(slug, "-")

	maxSlug := config.ProductConfig.Profile.Handle.SlugMaxChars
	if len(slug) > maxSlug {
		slug = strings.TrimRight(slug[:maxSlug], "-")
	}
	if slug == "" || !startsAlnumRe.MatchString(slug) {
		return "nomad"
	}
	return slug
}

// CanChangeHandle reports whether the user is past the handle change cooldown window.
// A nil changedAt (server-generated or never set) permits an immediate edit.
func CanChangeHandle(changedAt *time.Time, now time.Time) bool {
	if changedAt == nil {
		return true
	}
	cooldown := time.Duration(config.ProductConfig.Profile.Handle.ChangeCooldownDays) * 24 * time.Hour
	return now.Sub(*changedAt) >= cooldown
}

// GeneratePublicHandle generates a collision-safe handle `slug(displayName)-xxxx`.
func GeneratePublicHandle(
	ctx context.Context,
	displayName string,
	isTaken func(ctx context.Context, candidate string) (bool, error),
) (string, error) {
	base := SlugifyDisplayName(displayName)
	maxAttempts := config.ProductConfig.Profile.Handle.GenerateMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 10
	}

	buf := make([]byte, handleRandomSuffixBytes)
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("generate handle entropy: %w", err)
		}
		candidate := base + "-" + hex.EncodeToString(buf)
		if isTaken == nil {
			return candidate, nil
		}
		taken, err := isTaken(ctx, candidate)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
	}
	return "", errs.ErrInternal
}

// UpdateIdentity implements PATCH /api/profile/identity (opt-in/out, regex, uniqueness, cooldown).
func (s *serviceImpl) UpdateIdentity(
	ctx context.Context,
	userID string,
	input IdentityInput,
) (*dto.ProfileIdentityResponse, error) {
	if !validation.IsValidUUID(userID) {
		return nil, errs.New(errs.CodeProfileNotFound, "")
	}

	for attempt := 0; attempt < identityUpdateMaxAttempts; attempt++ {
		updated, retry, err := s.updateIdentityAttempt(ctx, userID, input)
		if err != nil {
			return nil, err
		}
		if retry {
			continue
		}
		return toIdentityResponse(updated), nil
	}

	return nil, errs.ErrInternal
}

func (s *serviceImpl) updateIdentityAttempt(
	ctx context.Context,
	userID string,
	input IdentityInput,
) (*dalprofile.IdentityRow, bool, error) {
	tx, err := s.repo.BeginTx(ctx)
	if err != nil {
		return nil, false, err
	}
	defer func() {
		_ = tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	}()
	txRepo := s.repo.WithTx(tx)

	current, found, err := txRepo.GetProfileIdentity(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	if !found || current == nil {
		return nil, false, errs.New(errs.CodeProfileNotFound, "")
	}

	userHandle, hasUserHandle, err := s.validateIdentityHandleEdit(ctx, txRepo, userID, current, input.PublicHandle)
	if err != nil {
		return nil, false, err
	}
	var userProvided *string
	if hasUserHandle {
		userProvided = &userHandle
	}

	params, prepErr := s.prepareIdentityUpdate(ctx, txRepo, userID, current, input.ShowPublicIdentity, userProvided)
	if prepErr != nil {
		return nil, false, prepErr
	}
	updated, updErr := txRepo.UpdateProfileIdentity(ctx, params)
	if updErr != nil {
		if errors.Is(updErr, dalprofile.ErrUniqueViolation) {
			if userProvided != nil {
				return nil, false, errs.New(errs.CodeHandleTaken, "")
			}
			return nil, true, nil
		}
		return nil, false, updErr
	}
	if err := tx.Commit(ctx); err != nil {
		logger.CtxErrorf(ctx, "[profile.UpdateIdentity] commit failed: %v", err)
		return nil, false, errs.ErrDatabase
	}
	return updated, false, nil
}

func (s *serviceImpl) validateIdentityHandleEdit(
	ctx context.Context,
	repo dalprofile.Repository,
	userID string,
	current *dalprofile.IdentityRow,
	rawHandle *string,
) (string, bool, error) {
	if rawHandle == nil {
		return "", false, nil
	}
	trimmed := strings.ToLower(strings.TrimSpace(*rawHandle))
	if !ValidatePublicHandle(trimmed) {
		return "", false, errs.New(errs.CodeInvalidHandle, "")
	}
	isSame := current.PublicHandle != nil && *current.PublicHandle == trimmed
	if !isSame {
		if !CanChangeHandle(current.PublicHandleChangedAt, s.nowFn()) {
			return "", false, errs.New(errs.CodeHandleChangeTooSoon, "")
		}
		taken, err := repo.IsPublicHandleTakenByOther(ctx, trimmed, userID)
		if err != nil {
			return "", false, err
		}
		if taken {
			return "", false, errs.New(errs.CodeHandleTaken, "")
		}
	}
	return trimmed, true, nil
}

func (s *serviceImpl) prepareIdentityUpdate(
	ctx context.Context,
	repo dalprofile.Repository,
	userID string,
	current *dalprofile.IdentityRow,
	showPublic bool,
	userProvided *string,
) (dalprofile.UpdateIdentityParams, error) {
	now := s.nowFn().UTC()
	newHandle := current.PublicHandle
	newChangedAt := current.PublicHandleChangedAt
	newConsentedAt := current.IdentityConsentedAt

	if showPublic {
		if userProvided != nil {
			if current.PublicHandle == nil || *userProvided != *current.PublicHandle {
				h := *userProvided
				newHandle = &h
				newChangedAt = &now
			}
		} else if newHandle == nil {
			generated, err := GeneratePublicHandle(ctx, current.DisplayName, repo.IsPublicHandleTaken)
			if err != nil {
				return dalprofile.UpdateIdentityParams{}, err
			}
			newHandle = &generated
			newChangedAt = nil
		}
		if newConsentedAt == nil {
			newConsentedAt = &now
		}
	} else {
		if userProvided != nil && (current.PublicHandle == nil || *userProvided != *current.PublicHandle) {
			h := *userProvided
			newHandle = &h
			newChangedAt = &now
		}
		newConsentedAt = nil
	}

	return dalprofile.UpdateIdentityParams{
		UserID:                userID,
		ShowPublicIdentity:    showPublic,
		PublicHandle:          newHandle,
		IdentityConsentedAt:   newConsentedAt,
		PublicHandleChangedAt: newChangedAt,
	}, nil
}

func toIdentityResponse(row *dalprofile.IdentityRow) *dto.ProfileIdentityResponse {
	if row == nil {
		return &dto.ProfileIdentityResponse{OK: true}
	}
	var consentedAt, changedAt *string
	if row.IdentityConsentedAt != nil {
		s := row.IdentityConsentedAt.UTC().Format(time.RFC3339Nano)
		consentedAt = &s
	}
	if row.PublicHandleChangedAt != nil {
		s := row.PublicHandleChangedAt.UTC().Format(time.RFC3339Nano)
		changedAt = &s
	}
	return &dto.ProfileIdentityResponse{
		OK:                    true,
		ShowPublicIdentity:    row.ShowPublicIdentity,
		PublicHandle:          row.PublicHandle,
		IdentityConsentedAt:   consentedAt,
		PublicHandleChangedAt: changedAt,
	}
}
