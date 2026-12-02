// Package profile implements user profile reads/updates, paginated lists,
// public identity opt-in/handle management, GDPR export, and atomic account deletion.
package profile

import (
	"context"
	"time"

	"coffeemode-api/common/errs"
	"coffeemode-api/config"
	dalprofile "coffeemode-api/dal/profile"
	"coffeemode-api/dto"
	serviceimages "coffeemode-api/service/images"
	servicestats "coffeemode-api/service/stats"
	"coffeemode-api/util"
	"coffeemode-api/util/validation"
)

// PatchInput is the parsed input for PATCH /api/profile.
type PatchInput struct {
	DisplayName        *string
	CurrentCity        *string
	CurrentCityNameSet bool
	CurrentCityName    *string
	Onboarded          *bool
	LastLocation       *dto.Coordinates
}

// IdentityInput is the input for PATCH /api/profile/identity.
type IdentityInput struct {
	ShowPublicIdentity bool
	PublicHandle       *string
}

// Service defines the profile domain operations.
type Service interface {
	GetProfile(ctx context.Context, userID string) (*dto.GetProfileResponse, error)
	UpdateProfile(ctx context.Context, userID string, patch PatchInput) (*dto.UpdateProfileResponse, error)
	MarkOnboarded(ctx context.Context, userID string, lat, lng float64, cityID *string) error
	ListCafes(ctx context.Context, userID string, limit int, cursor string) (*dto.UserCafesPage, error)
	ListCheckIns(ctx context.Context, userID string, limit int, cursor string) (*dto.UserCheckInsPage, error)
	GetExport(ctx context.Context, userID string) (*dto.ProfileExportBundle, error)
	DeleteAccount(ctx context.Context, userID string) (*dto.DeleteAccountResponse, error)
	UpdateIdentity(ctx context.Context, userID string, input IdentityInput) (*dto.ProfileIdentityResponse, error)
}

type serviceImpl struct {
	repo   dalprofile.Repository
	stats  servicestats.Service
	images serviceimages.Service
	nowFn  func() time.Time
}

var defaultService Service

// Init initializes the package-level profile Service singleton.
func Init(repo dalprofile.Repository, stats servicestats.Service, images serviceimages.Service) {
	defaultService = NewService(repo, stats, images)
}

// GetService returns the initialized profile Service singleton.
func GetService() Service {
	return defaultService
}

// SetService overrides the package-level profile Service (intended for unit tests).
func SetService(s Service) {
	defaultService = s
}

// NewService constructs a profile Service.
func NewService(repo dalprofile.Repository, stats servicestats.Service, images serviceimages.Service) Service {
	return &serviceImpl{
		repo:   repo,
		stats:  stats,
		images: images,
		nowFn:  time.Now,
	}
}

// GetProfile returns the user's profile and aggregate visit/check-in stats.
func (s *serviceImpl) GetProfile(ctx context.Context, userID string) (*dto.GetProfileResponse, error) {
	if !validation.IsValidUUID(userID) {
		return nil, errs.New(errs.CodeProfileNotFound, "")
	}
	prof, found, err := s.repo.GetProfile(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !found || prof == nil {
		return nil, errs.New(errs.CodeProfileNotFound, "")
	}
	stats, err := s.repo.GetUserStats(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &dto.GetProfileResponse{
		Profile: ToUserProfile(prof),
		Stats: dto.UserProfileStats{
			CafesCount:    stats.CafesCount,
			CheckinsCount: stats.CheckinsCount,
		},
	}, nil
}

// UpdateProfile applies a validated PATCH /api/profile after server-side city re-derivation.
func (s *serviceImpl) UpdateProfile(
	ctx context.Context,
	userID string,
	patch PatchInput,
) (*dto.UpdateProfileResponse, error) {
	if !validation.IsValidUUID(userID) {
		return nil, errs.New(errs.CodeProfileNotFound, "")
	}
	if err := s.resolveCityPatch(ctx, userID, &patch); err != nil {
		return nil, err
	}

	fields := dalprofile.UpdateFields{
		DisplayName:        patch.DisplayName,
		CurrentCity:        patch.CurrentCity,
		CurrentCityNameSet: patch.CurrentCityNameSet,
		CurrentCityName:    patch.CurrentCityName,
		Onboarded:          patch.Onboarded,
	}
	if patch.LastLocation != nil {
		lat, lng := patch.LastLocation.Lat, patch.LastLocation.Lng
		fields.LastLat = &lat
		fields.LastLng = &lng
	}

	updated, found, err := s.repo.UpdateProfile(ctx, userID, fields)
	if err != nil {
		return nil, err
	}
	if !found || updated == nil {
		return nil, errs.New(errs.CodeProfileNotFound, "")
	}
	return &dto.UpdateProfileResponse{Profile: ToUserProfile(updated)}, nil
}

// MarkOnboarded persists onboarding location, onboarded=true, and optional resolved city
// (clearing any stale reverse-geocoded display name when city updates).
func (s *serviceImpl) MarkOnboarded(
	ctx context.Context,
	userID string,
	lat, lng float64,
	cityID *string,
) error {
	if !validation.IsValidUUID(userID) {
		return errs.New(errs.CodeProfileNotFound, "")
	}
	onboarded := true
	latVal, lngVal := lat, lng
	fields := dalprofile.UpdateFields{
		Onboarded: &onboarded,
		LastLat:   &latVal,
		LastLng:   &lngVal,
	}
	if cityID != nil && *cityID != "" {
		cid := *cityID
		fields.CurrentCity = &cid
		// BRAWUKA-696: clear any stale reverse-geocoded display name when city updates.
		fields.CurrentCityNameSet = true
		fields.CurrentCityName = nil
	}
	updated, found, err := s.repo.UpdateProfile(ctx, userID, fields)
	if err != nil {
		return err
	}
	if !found || updated == nil {
		return errs.New(errs.CodeProfileNotFound, "")
	}
	return nil
}

// ListCafes returns cursor-paginated distinct cafes visited by the user.
func (s *serviceImpl) ListCafes(
	ctx context.Context,
	userID string,
	limit int,
	cursor string,
) (*dto.UserCafesPage, error) {
	if !validation.IsValidUUID(userID) {
		return &dto.UserCafesPage{Items: []dto.UserCafeItem{}, NextCursor: nil}, nil
	}
	effLimit := clampProfileLimit(limit)
	var decoded *dalprofile.Cursor
	if cursor != "" {
		c, err := ParseProfileCursor(cursor)
		if err != nil {
			return nil, err
		}
		decoded = c
	}

	rows, err := s.repo.ListUserCafes(ctx, userID, userID, effLimit, decoded)
	if err != nil {
		return nil, err
	}

	hasMore := len(rows) > effLimit
	if hasMore {
		rows = rows[:effLimit]
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		c := last.CursorVisitedAt + "_" + last.ID
		nextCursor = &c
	}

	items := make([]dto.UserCafeItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, dto.UserCafeItem{
			ID:            r.ID,
			Name:          r.Name,
			City:          r.City,
			Cover:         r.Cover,
			LastVisitedAt: r.LastVisitedAt.UTC().Format(time.RFC3339Nano),
			CheckinsCount: r.CheckinsCount,
			IsCreation:    r.IsCreation,
			Visibility:    r.Visibility,
		})
	}
	return &dto.UserCafesPage{Items: items, NextCursor: nextCursor}, nil
}

// ListCheckIns returns cursor-paginated live check-ins authored by the user.
func (s *serviceImpl) ListCheckIns(
	ctx context.Context,
	userID string,
	limit int,
	cursor string,
) (*dto.UserCheckInsPage, error) {
	if !validation.IsValidUUID(userID) {
		return &dto.UserCheckInsPage{Items: []dto.UserCheckInItem{}, NextCursor: nil}, nil
	}
	effLimit := clampProfileLimit(limit)
	var decoded *dalprofile.Cursor
	if cursor != "" {
		c, err := ParseProfileCursor(cursor)
		if err != nil {
			return nil, err
		}
		decoded = c
	}

	rows, err := s.repo.ListUserCheckIns(ctx, userID, effLimit, decoded)
	if err != nil {
		return nil, err
	}

	hasMore := len(rows) > effLimit
	if hasMore {
		rows = rows[:effLimit]
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		c := last.CursorVisitedAt + "_" + last.ID
		nextCursor = &c
	}

	items := make([]dto.UserCheckInItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, dto.UserCheckInItem{
			ID:            r.ID,
			CafeID:        r.CafeID,
			CafeName:      r.CafeName,
			CafeCity:      r.CafeCity,
			CafeIsDeleted: r.CafeIsDeleted,
			VisitedAt:     r.VisitedAt.UTC().Format(time.RFC3339Nano),
			Scores:        decodeScores(r.ScoresJSON),
			MaxStay:       r.MaxStay,
			LikesCount:    r.LikesCount,
			Notes:         r.Note,
			Photos:        decodeStoredImages(r.PhotosJSON),
			IsCreation:    r.IsCreation,
		})
	}
	return &dto.UserCheckInsPage{Items: items, NextCursor: nextCursor}, nil
}

func clampProfileLimit(limit int) int {
	maxLimit := config.ProductConfig.Profile.ListLimitMax
	defaultLimit := config.ProductConfig.Profile.ListPageSize
	if limit <= 0 {
		return defaultLimit
	}
	if limit > maxLimit {
		return maxLimit
	}
	return limit
}

// ToUserProfile projects a DAL ProfileRow onto dto.UserProfile.
func ToUserProfile(r *dalprofile.ProfileRow) *dto.UserProfile {
	if r == nil {
		return nil
	}
	var loc *dto.Coordinates
	if r.HasLastLocation {
		loc = &dto.Coordinates{Lat: r.LastLat, Lng: r.LastLng}
	}
	var consentedAt, changedAt *string
	if r.IdentityConsentedAt != nil {
		s := r.IdentityConsentedAt.UTC().Format(time.RFC3339Nano)
		consentedAt = &s
	}
	if r.PublicHandleChangedAt != nil {
		s := r.PublicHandleChangedAt.UTC().Format(time.RFC3339Nano)
		changedAt = &s
	}
	return &dto.UserProfile{
		ID:                    r.ID,
		DisplayName:           r.DisplayName,
		AvatarURL:             r.AvatarURL,
		CurrentCity:           r.CurrentCity,
		CurrentCityName:       r.CurrentCityName,
		LastLocation:          loc,
		Onboarded:             r.Onboarded,
		CreatedAt:             r.CreatedAt.UTC().Format(time.RFC3339Nano),
		ShowPublicIdentity:    r.ShowPublicIdentity,
		PublicHandle:          r.PublicHandle,
		IdentityConsentedAt:   consentedAt,
		PublicHandleChangedAt: changedAt,
	}
}

func decodeScores(raw []byte) dto.CheckInScores {
	var scores dto.CheckInScores
	if len(raw) == 0 {
		return scores
	}
	_ = util.Unmarshal(raw, &scores) //nolint:errcheck // best-effort decode of jsonb
	return scores
}

func decodeStoredImages(raw []byte) []dto.StoredImage {
	if len(raw) == 0 {
		return []dto.StoredImage{}
	}
	var imgs []dto.StoredImage
	if err := util.Unmarshal(raw, &imgs); err != nil || imgs == nil {
		return []dto.StoredImage{}
	}
	return imgs
}
