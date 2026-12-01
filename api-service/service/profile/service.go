// Package profile implements user profile reads/updates, paginated lists,
// public identity opt-in/handle management, GDPR export, and atomic account deletion.
package profile

import (
	"context"
	"math"
	"strings"
	"time"
	"unicode"

	"coffeemode-api/common/errs"
	"coffeemode-api/config"
	dalprofile "coffeemode-api/dal/profile"
	"coffeemode-api/dto"
	serviceimages "coffeemode-api/service/images"
	servicestats "coffeemode-api/service/stats"
	"coffeemode-api/util"
	"coffeemode-api/util/cities"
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
	UpdateRaw(ctx context.Context, userID string, fields dalprofile.UpdateFields) (*dto.UserProfile, error)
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

// UpdateRaw writes pre-validated profile fields directly (used by onboarding locate).
func (s *serviceImpl) UpdateRaw(
	ctx context.Context,
	userID string,
	fields dalprofile.UpdateFields,
) (*dto.UserProfile, error) {
	if !validation.IsValidUUID(userID) {
		return nil, errs.New(errs.CodeProfileNotFound, "")
	}
	updated, found, err := s.repo.UpdateProfile(ctx, userID, fields)
	if err != nil {
		return nil, err
	}
	if !found || updated == nil {
		return nil, errs.New(errs.CodeProfileNotFound, "")
	}
	return ToUserProfile(updated), nil
}

func isLaunchCityID(id string) bool {
	for _, c := range cities.Launch {
		if c.ID == id {
			return true
		}
	}
	return false
}

func rederiveCurrentCity(currentCity string, loc *dto.Coordinates) string {
	if isLaunchCityID(currentCity) {
		return currentCity
	}
	if loc == nil {
		return ""
	}
	res := cities.ResolveLocatedCity(loc.Lat, loc.Lng, config.ProductConfig.Onboarding.CityCoverageKm)
	if res.City == nil {
		return ""
	}
	return res.City.ID
}

func (s *serviceImpl) resolveCityPatch(ctx context.Context, userID string, patch *PatchInput) error {
	needsProfile := patch.CurrentCityNameSet || (patch.CurrentCity != nil && patch.LastLocation == nil)
	existing, err := s.loadProfileIfNeeded(ctx, userID, needsProfile)
	if err != nil {
		return err
	}
	applyDerivedCity(patch, existing)
	normalizeCityName(patch, existing)
	return nil
}

func (s *serviceImpl) loadProfileIfNeeded(
	ctx context.Context,
	userID string,
	needed bool,
) (*dalprofile.ProfileRow, error) {
	if !needed {
		return nil, nil //nolint:nilnil // caller only inspects existing when needed is true
	}
	existing, found, err := s.repo.GetProfile(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !found || existing == nil {
		return nil, errs.New(errs.CodeProfileNotFound, "")
	}
	return existing, nil
}

func applyDerivedCity(patch *PatchInput, existing *dalprofile.ProfileRow) {
	if patch.CurrentCity == nil {
		return
	}
	loc := patch.LastLocation
	if loc == nil && existing != nil && existing.HasLastLocation {
		loc = &dto.Coordinates{Lat: existing.LastLat, Lng: existing.LastLng}
	}
	derived := rederiveCurrentCity(*patch.CurrentCity, loc)
	if derived == "" {
		patch.CurrentCity = nil
		patch.CurrentCityNameSet = false
		patch.CurrentCityName = nil
		return
	}
	patch.CurrentCity = &derived
	patch.CurrentCityNameSet = true
	if isLaunchCityID(derived) {
		patch.CurrentCityName = nil
	}
}

func normalizeCityName(patch *PatchInput, existing *dalprofile.ProfileRow) {
	if !patch.CurrentCityNameSet {
		return
	}
	finalCity := ""
	if patch.CurrentCity != nil {
		finalCity = *patch.CurrentCity
	} else if existing != nil {
		finalCity = existing.CurrentCity
	}
	if finalCity == "" || isLaunchCityID(finalCity) {
		patch.CurrentCityName = nil
	}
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

// ParseProfileCursor decodes "<timestamp>_<uuid>" or returns 400 invalid_cursor.
func ParseProfileCursor(cursor string) (*dalprofile.Cursor, error) {
	parts := strings.Split(cursor, "_")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, errs.New(errs.CodeInvalidCursor, "invalid cursor")
	}
	if !validation.IsValidUUID(parts[1]) {
		return nil, errs.New(errs.CodeInvalidCursor, "invalid cursor")
	}
	if _, err := time.Parse(time.RFC3339Nano, parts[0]); err != nil {
		return nil, errs.New(errs.CodeInvalidCursor, "invalid cursor")
	}
	return &dalprofile.Cursor{VisitedAt: parts[0], ID: parts[1]}, nil
}

// ParseProfilePatch validates raw JSON map for PATCH /api/profile matching web/lib/validation/profile.ts.
func ParseProfilePatch(raw map[string]any) (PatchInput, error) {
	var patch PatchInput
	count := 0

	if v, ok := raw["displayName"]; ok {
		s, err := parseDisplayName(v)
		if err != nil {
			return PatchInput{}, err
		}
		patch.DisplayName = &s
		count++
	}
	if v, ok := raw["currentCity"]; ok {
		s, err := parseCurrentCity(v)
		if err != nil {
			return PatchInput{}, err
		}
		patch.CurrentCity = &s
		count++
	}
	if v, ok := raw["currentCityName"]; ok {
		s, hasValue, err := parseCurrentCityName(v)
		if err != nil {
			return PatchInput{}, err
		}
		patch.CurrentCityNameSet = true
		if hasValue {
			patch.CurrentCityName = &s
		}
		count++
	}
	if v, ok := raw["onboarded"]; ok {
		b, okBool := v.(bool)
		if !okBool {
			return PatchInput{}, errs.New(errs.CodeInvalidOnboarded, "")
		}
		patch.Onboarded = &b
		count++
	}
	if v, ok := raw["lastLocation"]; ok {
		loc, err := parseLastLocation(v)
		if err != nil {
			return PatchInput{}, err
		}
		patch.LastLocation = loc
		count++
	}

	if count == 0 {
		return PatchInput{}, errs.New(errs.CodeEmptyPatch, "")
	}
	return patch, nil
}

func parseDisplayName(v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", errs.New(errs.CodeInvalidDisplayName, "")
	}
	trimmed := strings.TrimSpace(s)
	n := len([]rune(trimmed))
	if n == 0 || n > config.ProductConfig.Profile.DisplayNameMaxChars {
		return "", errs.New(errs.CodeDisplayNameLength, "")
	}
	return trimmed, nil
}

func parseCurrentCity(v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", errs.New(errs.CodeInvalidCurrentCity, "")
	}
	trimmed := strings.ToLower(strings.TrimSpace(s))
	n := len([]rune(trimmed))
	if n == 0 || n > config.ProductConfig.Validation.ProfileCityMaxChars {
		return "", errs.New(errs.CodeInvalidCurrentCity, "")
	}
	return trimmed, nil
}

func stripCityNameControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) ||
			unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return -1
		}
		return r
	}, s)
}

func parseCurrentCityName(v any) (string, bool, error) {
	if v == nil {
		return "", false, nil
	}
	s, ok := v.(string)
	if !ok {
		return "", false, errs.New(errs.CodeInvalidCurrentCityName, "")
	}
	cleaned := strings.TrimSpace(stripCityNameControl(s))
	n := len([]rune(cleaned))
	if n == 0 || n > config.ProductConfig.Validation.ProfileCityNameMaxChars {
		return "", false, errs.New(errs.CodeInvalidCurrentCityName, "")
	}
	return cleaned, true, nil
}

func parseLastLocation(v any) (*dto.Coordinates, error) {
	obj, ok := v.(map[string]any)
	if !ok || obj == nil {
		return nil, errs.New(errs.CodeInvalidLastLocation, "")
	}
	lat, latOK := obj["lat"].(float64)
	lng, lngOK := obj["lng"].(float64)
	if !latOK || !lngOK || math.IsNaN(lat) || math.IsInf(lat, 0) ||
		math.IsNaN(lng) || math.IsInf(lng, 0) ||
		math.Abs(lat) > 90 || math.Abs(lng) > 180 {
		return nil, errs.New(errs.CodeInvalidLastLocation, "")
	}
	return &dto.Coordinates{Lat: lat, Lng: lng}, nil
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
