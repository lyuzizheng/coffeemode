package cafes

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"coffeemode-api/common/enums"
	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/metrics"
	"coffeemode-api/config"
	dalcafes "coffeemode-api/dal/cafes"
	"coffeemode-api/dto"
	serviceimages "coffeemode-api/service/images"
	serviceplaces "coffeemode-api/service/places"
	servicestats "coffeemode-api/service/stats"
	"coffeemode-api/util"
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

func (s *serviceImpl) Create(
	ctx context.Context,
	userID string,
	input *CreateCafeInput,
) (*dto.CreateCafeResponse, error) {
	if !validation.IsValidUUID(userID) {
		return nil, errs.ErrUnauthorized
	}

	if err := s.verifyExternalPlaceRefs(ctx, input); err != nil {
		return nil, err
	}

	if err := s.checkExternalDedupe(ctx, s.repo, input); err != nil {
		return nil, err
	}

	provision, err := s.imagesSvc.ProvisionPhotos(ctx, userID, input.Checkin.PhotoIDs)
	if err != nil {
		return nil, err
	}

	created, err := s.createInTx(ctx, userID, input, provision)
	if err != nil {
		if len(provision.Photos) > 0 && provision.Compensate != nil {
			provision.Compensate(ctx)
		}
		if errors.Is(err, dalcafes.ErrUniqueViolation) {
			return nil, s.lookupWinnerConflictError(ctx, input)
		}
		return nil, err
	}

	if len(provision.Photos) > 0 {
		s.imagesSvc.AttachProvisionedPhotos(ctx, userID, input.Checkin.PhotoIDs, "checkin", created.CheckinID)
	}
	metrics.RecordCafeCreated(cafeCreationSource(input))
	return created, nil
}

func (s *serviceImpl) verifyExternalPlaceRefs(ctx context.Context, input *CreateCafeInput) error {
	type placeRef struct {
		source  string
		field   string
		placeID string
	}
	var refs []placeRef
	if input.GooglePlaceID != nil && *input.GooglePlaceID != "" {
		refs = append(refs, placeRef{source: "google", field: "google_place_id", placeID: *input.GooglePlaceID})
	}
	if input.ApplePOIID != nil && *input.ApplePOIID != "" {
		refs = append(refs, placeRef{source: "apple", field: "apple_poi_id", placeID: *input.ApplePOIID})
	}
	if len(refs) == 0 {
		return nil
	}

	maxKm := placeProximityMaxKm()
	for _, ref := range refs {
		poi, err := s.placesSvc.VerifyPlaceReference(ctx, ref.source, ref.placeID)
		if err != nil {
			return err
		}
		if poi == nil {
			logger.CtxWarn(ctx, "cafes.create unverified place reference",
				zap.String("source", ref.source),
				zap.String("code", string(errs.CodeInvalidRequest)),
			)
			return errs.NewValidationError(ref.field + " could not be verified against the POI service")
		}
		ok, distKm := serviceplaces.CheckPlaceProximity(input.Lat, input.Lng, poi, maxKm)
		if !ok {
			logger.CtxWarn(ctx, "cafes.create coordinates too far from verified poi",
				zap.String("source", ref.source),
				zap.Float64("distance_km", distKm),
			)
			return errs.NewValidationError(
				fmt.Sprintf("submitted coordinates are too far from the verified %s location", ref.field),
			)
		}
	}
	return nil
}

func (s *serviceImpl) checkExternalDedupe(ctx context.Context, r dalcafes.Repository, input *CreateCafeInput) error {
	if input.GooglePlaceID == nil && input.ApplePOIID == nil {
		return nil
	}
	existingID, found, err := r.FindByExternalID(ctx, input.GooglePlaceID, input.ApplePOIID)
	if err != nil {
		return err
	}
	if found {
		return newCafeExistsError(existingID)
	}
	return nil
}

func (s *serviceImpl) lookupWinnerConflictError(ctx context.Context, input *CreateCafeInput) error {
	existingID, found, err := s.repo.FindByExternalID(ctx, input.GooglePlaceID, input.ApplePOIID)
	if err == nil && !found {
		existingID, found, err = s.repo.FindByExternalID(ctx, input.GooglePlaceID, input.ApplePOIID)
	}
	if err != nil || !found {
		return newCafeExistsError("")
	}
	return newCafeExistsError(existingID)
}

func (s *serviceImpl) createInTx(
	ctx context.Context,
	userID string,
	input *CreateCafeInput,
	provision *serviceimages.ProvisionResult,
) (*dto.CreateCafeResponse, error) {
	tz := ResolveCafeTimezone(input.Lat, input.Lng, input.City)

	openingHoursJSON, scoresJSON, err := marshalCreatePayloads(input)
	if err != nil {
		return nil, err
	}

	tx, err := s.repo.BeginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	}()

	txRepo := s.repo.WithTx(tx)
	if err := txRepo.AcquireAccountWriteLock(ctx, userID); err != nil {
		return nil, err
	}
	if err := s.checkExternalDedupe(ctx, txRepo, input); err != nil {
		return nil, err
	}

	cafeID, err := txRepo.InsertCafe(ctx, dalcafes.InsertCafeParams{
		Name:          input.Name,
		Lat:           input.Lat,
		Lng:           input.Lng,
		Address:       input.Address,
		City:          input.City,
		TZ:            tz,
		OpeningHours:  openingHoursJSON,
		PriceRange:    input.PriceRange,
		GooglePlaceID: input.GooglePlaceID,
		ApplePOIID:    input.ApplePOIID,
		CreatedBy:     userID,
	})
	if err != nil {
		return nil, err
	}

	checkinID, err := s.persistFirstCheckinTx(ctx, tx, txRepo, cafeID, userID, input, scoresJSON, provision)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		logger.CtxError(ctx, "[cafes.Create] commit failed", zap.Error(err))
		return nil, errs.ErrDatabase
	}
	return &dto.CreateCafeResponse{
		CafeID:    cafeID,
		CheckinID: checkinID,
		TZ:        tz,
	}, nil
}

func marshalCreatePayloads(input *CreateCafeInput) (openingHoursJSON, scoresJSON []byte, err error) {
	if input.OpeningHours != nil {
		openingHoursJSON, err = util.MarshalToBytes(input.OpeningHours)
		if err != nil {
			return nil, nil, errs.ErrInternal
		}
	}
	scoresJSON, err = util.MarshalToBytes(input.Checkin.Scores)
	if err != nil {
		return nil, nil, errs.ErrInternal
	}
	return openingHoursJSON, scoresJSON, nil
}

func (s *serviceImpl) persistFirstCheckinTx(
	ctx context.Context,
	tx pgx.Tx,
	txRepo dalcafes.Repository,
	cafeID, userID string,
	input *CreateCafeInput,
	scoresJSON []byte,
	provision *serviceimages.ProvisionResult,
) (string, error) {
	checkinID, err := txRepo.InsertFirstCheckin(ctx, dalcafes.InsertFirstCheckinParams{
		CafeID:     cafeID,
		UserID:     userID,
		ScoresJSON: scoresJSON,
		MaxStay:    input.Checkin.MaxStay,
		Note:       input.Checkin.Note,
		PhotosJSON: []byte("[]"),
		VisitedAt:  input.Checkin.VisitedAt,
	})
	if err != nil {
		return "", err
	}
	if provision.ConsumeTx != nil {
		if err := provision.ConsumeTx(ctx, tx); err != nil {
			return "", err
		}
	}
	photosJSON, err := util.MarshalToBytes(attachCheckinSource(provision.Photos, checkinID))
	if err != nil {
		return "", errs.ErrInternal
	}
	if err := txRepo.SetCheckinPhotos(ctx, checkinID, photosJSON); err != nil {
		return "", err
	}
	if err := txRepo.MergeCafeGallery(ctx, cafeID, photosJSON); err != nil {
		return "", err
	}
	if err := txRepo.AutoResolveNavigations(ctx, userID, cafeID); err != nil {
		return "", err
	}
	if err := s.statsSvc.IncrementalUpdateWorkStatsTx(ctx, tx, cafeID, userID, checkinID, 0); err != nil {
		return "", err
	}
	return checkinID, nil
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

func (s *serviceImpl) Delete(
	ctx context.Context,
	cafeID, userID string,
	confirm bool,
) (*dto.DeleteCafeResponse, error) {
	if !validation.IsValidUUID(cafeID) {
		return nil, errs.NewValidationError("id must be a UUID")
	}
	if !validation.IsValidUUID(userID) {
		return nil, errs.ErrUnauthorized
	}

	exists, err := s.repo.CafeExists(ctx, cafeID, userID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errs.NewNotFoundError("cafe")
	}

	result, photoIDs, err := s.deleteInTx(ctx, cafeID, userID, confirm)
	if err != nil {
		return nil, err
	}

	if len(photoIDs) > 0 && s.imagesSvc != nil {
		s.imagesSvc.DeleteUnreferencedPhotos(ctx, photoIDs)
	}
	return result, nil
}

func (s *serviceImpl) deleteInTx(
	ctx context.Context,
	cafeID, userID string,
	confirm bool,
) (*dto.DeleteCafeResponse, []string, error) {
	tx, err := s.repo.BeginTx(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		_ = tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	}()

	txRepo := s.repo.WithTx(tx)
	others, callerCheckins, err := lockAndCheckDeletePreconditionsTx(ctx, txRepo, cafeID, userID, confirm)
	if err != nil {
		return nil, nil, err
	}

	photoIDs := extractPhotoIDs(callerCheckins)
	if len(callerCheckins) > 0 {
		if err := s.purgeCallerCheckinsTx(ctx, tx, txRepo, cafeID, userID, callerCheckins); err != nil {
			return nil, nil, err
		}
	}

	ownerTransferred := others >= 1
	if ownerTransferred {
		if err := txRepo.TransferCafeOwnership(ctx, cafeID, GetServiceAccountID(), userID); err != nil {
			return nil, nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		logger.CtxError(ctx, "[cafes.Delete] commit failed", zap.Error(err))
		return nil, nil, errs.ErrDatabase
	}

	return &dto.DeleteCafeResponse{
		OK:               true,
		ID:               cafeID,
		RemovedCheckins:  len(callerCheckins),
		OwnerTransferred: ownerTransferred,
		Shell:            others == 0,
	}, photoIDs, nil
}

func lockAndCheckDeletePreconditionsTx(
	ctx context.Context,
	txRepo dalcafes.Repository,
	cafeID, userID string,
	confirm bool,
) (int, []dalcafes.CallerCheckinRow, error) {
	cafeRow, found, err := txRepo.LockCafeForDelete(ctx, cafeID)
	if err != nil {
		return 0, nil, err
	}
	if !found || cafeRow.DeletedAt != nil {
		return 0, nil, errs.NewNotFoundError("cafe")
	}
	if cafeRow.CreatedBy == nil || *cafeRow.CreatedBy != userID {
		return 0, nil, errs.New(errs.CodeForbidden, "only creator can delete cafe")
	}

	others, err := txRepo.CountOtherUsersLiveCheckins(ctx, cafeID, userID)
	if err != nil {
		return 0, nil, err
	}
	callerCheckins, err := txRepo.LockCallerLiveCheckins(ctx, cafeID, userID)
	if err != nil {
		return 0, nil, err
	}

	if others >= 1 && !confirm {
		return 0, nil, errs.New(errs.CodeCafeHasOtherCheckins, "cafe has other checkins").WithDetails(map[string]any{
			"n": others,
		})
	}
	if len(callerCheckins) == 0 && others == 0 {
		return 0, nil, errs.NewNotFoundError("cafe")
	}
	return others, callerCheckins, nil
}

func (s *serviceImpl) purgeCallerCheckinsTx(
	ctx context.Context,
	tx pgx.Tx,
	txRepo dalcafes.Repository,
	cafeID, userID string,
	callerCheckins []dalcafes.CallerCheckinRow,
) error {
	checkinIDs := make([]string, 0, len(callerCheckins))
	for _, ck := range callerCheckins {
		checkinIDs = append(checkinIDs, ck.ID)
	}
	if err := txRepo.SoftDeleteCallerCheckins(ctx, cafeID, userID); err != nil {
		return err
	}
	if err := txRepo.PurgeCafeGalleryBySourceIDs(ctx, cafeID, checkinIDs); err != nil {
		return err
	}
	return s.statsSvc.RecomputeWorkStatsTx(ctx, tx, cafeID, 0)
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
		if err := s.repo.UpdateCafeVisibility(ctx, cafeID, visibility); err != nil {
			return nil, err
		}
	}
	return &dto.SetCafeVisibilityResponse{
		OK:         true,
		ID:         cafeID,
		Visibility: visibility,
	}, nil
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

func newCafeExistsError(existingCafeID string) *errs.APIError {
	apiErr := errs.New(errs.CodeCafeExists, "cafe already exists")
	if existingCafeID != "" {
		apiErr = apiErr.WithDetails(map[string]any{"cafe_id": existingCafeID})
	}
	return apiErr
}

func cafeCreationSource(input *CreateCafeInput) string {
	if input.GooglePlaceID != nil && *input.GooglePlaceID != "" {
		return "google"
	}
	if input.ApplePOIID != nil && *input.ApplePOIID != "" {
		return "apple"
	}
	return "manual"
}

func attachCheckinSource(photos []serviceimages.ProvisionedPhoto, checkinID string) []dto.StoredImage {
	out := make([]dto.StoredImage, 0, len(photos))
	for _, p := range photos {
		out = append(out, dto.StoredImage{
			ID:        p.ID,
			Original:  p.Original,
			Card:      p.Card,
			Thumbnail: p.Thumbnail,
			W:         p.W,
			H:         p.H,
			By:        p.By,
			At:        p.At,
			Source: &dto.StoredImageSource{
				Type: "checkin",
				ID:   checkinID,
			},
		})
	}
	return out
}

func extractPhotoIDs(checkins []dalcafes.CallerCheckinRow) []string {
	var ids []string
	for _, ck := range checkins {
		if len(ck.Photos) == 0 {
			continue
		}
		var photos []dto.StoredImage
		if err := util.Unmarshal(ck.Photos, &photos); err != nil {
			continue
		}
		for _, p := range photos {
			if p.ID != "" {
				ids = append(ids, p.ID)
			}
		}
	}
	return ids
}

func placeProximityMaxKm() float64 {
	if config.ProductConfig != nil && config.ProductConfig.Cafes.PlaceProximityMaxKm > 0 {
		return config.ProductConfig.Cafes.PlaceProximityMaxKm
	}
	return defaultPlaceProximityMaxKm
}

func recoveryLimit() int {
	if config.ProductConfig != nil && config.ProductConfig.SEO.RecoveryLimit > 0 {
		return config.ProductConfig.SEO.RecoveryLimit
	}
	return defaultRecoveryLimit
}
