package cafes

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/metrics"
	"coffeemode-api/config"
	dalcafes "coffeemode-api/dal/cafes"
	"coffeemode-api/dto"
	serviceimages "coffeemode-api/service/images"
	serviceplaces "coffeemode-api/service/places"
	"coffeemode-api/util"
	"coffeemode-api/util/validation"
)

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

func placeProximityMaxKm() float64 {
	if config.ProductConfig != nil && config.ProductConfig.Cafes.PlaceProximityMaxKm > 0 {
		return config.ProductConfig.Cafes.PlaceProximityMaxKm
	}
	return defaultPlaceProximityMaxKm
}
