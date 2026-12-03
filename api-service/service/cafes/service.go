package cafes

import (
	"context"
	"time"

	"coffeemode-api/common/enums"
	"coffeemode-api/common/errs"
	"coffeemode-api/config"
	dalcafes "coffeemode-api/dal/cafes"
	"coffeemode-api/dto"
	serviceimages "coffeemode-api/service/images"
	serviceplaces "coffeemode-api/service/places"
	servicestats "coffeemode-api/service/stats"
	"coffeemode-api/util/validation"
)

const (
	defaultPlaceProximityMaxKm = 5.0
	defaultRecoveryLimit       = 5
)

// Service defines the Cafes domain business logic contract.
type Service interface {
	ListNearby(ctx context.Context, req ListNearbyRequest) (*dto.ListCafesResponse, error)
	Create(ctx context.Context, userID string, input *CreateCafeInput) (*dto.CreateCafeResponse, error)
	GetDetail(ctx context.Context, cafeID, viewerID string) (*dto.PublicCafeDetail, error)
	Delete(ctx context.Context, cafeID, userID string, confirm bool) (*dto.DeleteCafeResponse, error)
	GetRecovery(ctx context.Context, cafeID, viewerID string) (*dto.ListCafesResponse, error)
	SetVisibility(ctx context.Context, cafeID, userID, visibility string) (*dto.SetCafeVisibilityResponse, error)
	ListSitemap(ctx context.Context) (*dto.CafeSitemapResponse, error)
}

type serviceImpl struct {
	repo      dalcafes.Repository
	statsSvc  servicestats.Service
	placesSvc serviceplaces.Service
	imagesSvc serviceimages.Service
}

var defaultService Service

// Init initializes the package-level Cafes service singleton.
func Init(
	repo dalcafes.Repository,
	statsSvc servicestats.Service,
	placesSvc serviceplaces.Service,
	imagesSvc serviceimages.Service,
) {
	defaultService = NewService(repo, statsSvc, placesSvc, imagesSvc)
}

// GetService returns the initialized Cafes Service singleton.
func GetService() Service {
	return defaultService
}

// SetService replaces the package-level Service (intended for unit tests).
func SetService(s Service) {
	defaultService = s
}

// NewService constructs a Cafes Service with explicit DAL and sibling service dependencies.
func NewService(
	repo dalcafes.Repository,
	statsSvc servicestats.Service,
	placesSvc serviceplaces.Service,
	imagesSvc serviceimages.Service,
) Service {
	return &serviceImpl{
		repo:      repo,
		statsSvc:  statsSvc,
		placesSvc: placesSvc,
		imagesSvc: imagesSvc,
	}
}

func (s *serviceImpl) ListNearby(ctx context.Context, req ListNearbyRequest) (*dto.ListCafesResponse, error) {
	lat, lng, radiusKm, limit, err := ValidateListNearbyParams(req)
	if err != nil {
		return nil, err
	}

	rows, err := s.repo.ListCafesNearby(ctx, dalcafes.NearbyCafesParams{
		Lat:      lat,
		Lng:      lng,
		RadiusKm: radiusKm,
		Limit:    limit,
		ViewerID: req.ViewerID,
	})
	if err != nil {
		return nil, err
	}

	cafes := make([]dto.CafeSummary, 0, len(rows))
	for _, row := range rows {
		cafes = append(cafes, ToCafeSummary(row))
	}
	return &dto.ListCafesResponse{Cafes: cafes}, nil
}

func (s *serviceImpl) GetDetail(ctx context.Context, cafeID, viewerID string) (*dto.PublicCafeDetail, error) {
	if !validation.IsValidUUID(cafeID) {
		return nil, errs.NewValidationError("id must be a UUID")
	}

	row, found, err := s.repo.GetCafe(ctx, cafeID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errs.NewNotFoundError("cafe")
	}
	if row.Visibility == string(enums.CafeVisibilityPrivate) {
		if viewerID == "" || !validation.IsValidUUID(viewerID) || row.CreatedBy == nil || *row.CreatedBy != viewerID {
			return nil, errs.NewNotFoundError("cafe")
		}
	}
	return ToPublicCafeDetail(row, viewerID), nil
}

func (s *serviceImpl) GetRecovery(ctx context.Context, cafeID, viewerID string) (*dto.ListCafesResponse, error) {
	if !validation.IsValidUUID(cafeID) {
		return nil, errs.NewValidationError("id must be a UUID")
	}

	loc, found, err := s.repo.GetCafeLocation(ctx, cafeID, viewerID)
	if err != nil {
		return nil, err
	}
	if !found {
		return &dto.ListCafesResponse{Cafes: []dto.CafeSummary{}}, nil
	}

	limit := recoveryLimit()
	rows, err := s.repo.ListCafesNearby(ctx, dalcafes.NearbyCafesParams{
		Lat:      loc.Lat,
		Lng:      loc.Lng,
		RadiusKm: maxSearchRadiusKm(),
		Limit:    limit + 1,
		ViewerID: viewerID,
	})
	if err != nil {
		return nil, err
	}

	cafes := make([]dto.CafeSummary, 0, min(len(rows), limit))
	for _, row := range rows {
		if row.ID == cafeID {
			continue
		}
		cafes = append(cafes, ToCafeSummary(row))
		if len(cafes) >= limit {
			break
		}
	}
	return &dto.ListCafesResponse{Cafes: cafes}, nil
}

func (s *serviceImpl) SetVisibility(
	ctx context.Context,
	cafeID, userID, visibility string,
) (*dto.SetCafeVisibilityResponse, error) {
	if !validation.IsValidUUID(cafeID) {
		return nil, errs.NewValidationError("id must be a UUID")
	}
	if !validation.IsValidUUID(userID) {
		return nil, errs.ErrUnauthorized
	}
	if !enums.CafeVisibility(visibility).IsValid() {
		return nil, errs.NewValidationError("visibility must be 'public' or 'private'")
	}

	exists, err := s.repo.CafeExists(ctx, cafeID, userID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errs.NewNotFoundError("cafe")
	}

	row, found, err := s.repo.GetCafeVisibilityRow(ctx, cafeID)
	if err != nil {
		return nil, err
	}
	if !found || row.DeletedAt != nil {
		return nil, errs.NewNotFoundError("cafe")
	}
	if row.CreatedBy == nil || *row.CreatedBy != userID {
		return nil, errs.New(errs.CodeForbidden, "only creator can change cafe visibility")
	}

	if row.Visibility != visibility {
		affected, err := s.repo.UpdateCafeVisibility(ctx, cafeID, userID, visibility)
		if err != nil {
			return nil, err
		}
		if affected == 0 {
			return nil, s.visibilityConflictError(ctx, cafeID)
		}
	}
	return &dto.SetCafeVisibilityResponse{
		OK:         true,
		ID:         cafeID,
		Visibility: visibility,
	}, nil
}

func (s *serviceImpl) visibilityConflictError(ctx context.Context, cafeID string) error {
	latest, stillFound, err := s.repo.GetCafeVisibilityRow(ctx, cafeID)
	if err != nil {
		return err
	}
	if !stillFound || latest.DeletedAt != nil {
		return errs.NewNotFoundError("cafe")
	}
	return errs.New(errs.CodeForbidden, "only creator can change cafe visibility")
}

func (s *serviceImpl) ListSitemap(ctx context.Context) (*dto.CafeSitemapResponse, error) {
	rows, err := s.repo.ListCafeSitemapEntries(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]dto.CafeSitemapEntry, 0, len(rows))
	for _, row := range rows {
		ts := row.Lastmod.UTC().Format(time.RFC3339Nano)
		entries = append(entries, dto.CafeSitemapEntry{
			ID:        row.ID,
			UpdatedAt: ts,
			Lastmod:   ts,
		})
	}
	return &dto.CafeSitemapResponse{Entries: entries}, nil
}

func recoveryLimit() int {
	if config.ProductConfig != nil && config.ProductConfig.SEO.RecoveryLimit > 0 {
		return config.ProductConfig.SEO.RecoveryLimit
	}
	return defaultRecoveryLimit
}
