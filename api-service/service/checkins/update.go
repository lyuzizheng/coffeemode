package checkins

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	dalcheckins "coffeemode-api/dal/checkins"
	"coffeemode-api/dto"
	serviceimages "coffeemode-api/service/images"
	"coffeemode-api/util"
	"coffeemode-api/util/validation"
)

func (s *serviceImpl) Update(
	ctx context.Context,
	userID, checkinID string,
	patch *UpdateCheckInInput,
) (*dto.CheckInMutationResponse, error) {
	if !validation.IsValidUUID(checkinID) {
		return nil, errs.NewValidationError("id must be a UUID")
	}
	if !validation.IsValidUUID(userID) || patch == nil {
		return nil, errs.NewValidationError("invalid request")
	}

	if len(patch.AddPhotoIDs) > 0 {
		if err := s.verifyCheckInAuthor(ctx, userID, checkinID); err != nil {
			return nil, err
		}
	}

	provisioned, err := s.provisionPhotos(ctx, userID, patch.AddPhotoIDs)
	if err != nil {
		return nil, err
	}

	cafeID, detachedPhotoIDs, err := s.updateCheckInInTx(ctx, userID, checkinID, patch, provisioned)
	if err != nil {
		if len(provisioned.Photos) > 0 && provisioned.Compensate != nil {
			provisioned.Compensate(ctx)
		}
		return nil, err
	}

	if len(provisioned.Photos) > 0 && s.imagesSvc != nil {
		s.imagesSvc.AttachProvisionedPhotos(ctx, userID, patch.AddPhotoIDs, "checkin", checkinID)
	}
	if len(detachedPhotoIDs) > 0 && s.imagesSvc != nil {
		s.imagesSvc.DeleteUnreferencedPhotos(ctx, detachedPhotoIDs)
	}
	return &dto.CheckInMutationResponse{CafeID: cafeID}, nil
}

func (s *serviceImpl) verifyCheckInAuthor(ctx context.Context, userID, checkinID string) error {
	owner, found, err := s.repo.GetCheckInOwner(ctx, checkinID)
	if err != nil {
		return err
	}
	if !found || owner == nil || owner.DeletedAt != nil {
		return errs.NewNotFoundError("check-in")
	}
	if owner.UserID != userID {
		return errs.New(errs.CodeForbidden, "not your check-in")
	}
	return nil
}

func (s *serviceImpl) updateCheckInInTx(
	ctx context.Context,
	userID, checkinID string,
	patch *UpdateCheckInInput,
	provisioned *serviceimages.ProvisionResult,
) (string, []string, error) {
	tx, err := s.repo.BeginTx(ctx)
	if err != nil {
		return "", nil, err
	}
	defer func() {
		_ = tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	}()
	txRepo := s.repo.WithTx(tx)

	row, err := lockAuthorCheckIn(ctx, txRepo, userID, checkinID)
	if err != nil {
		return "", nil, err
	}

	newPhotos, detachedIDs, err := applyPhotoDelta(ctx, tx, row, checkinID, patch.RemovePhotoIDs, provisioned)
	if err != nil {
		return "", nil, err
	}

	fields, hasChanges, err := buildUpdateFields(patch, newPhotos)
	if err != nil {
		return "", nil, err
	}
	if !hasChanges {
		return row.CafeID, nil, nil
	}

	if err := txRepo.UpdateCheckInFields(ctx, checkinID, fields); err != nil {
		return "", nil, err
	}
	if len(provisioned.Photos) > 0 {
		addedJSON, marshalErr := util.MarshalToBytes(photosWithSource(provisioned.Photos, checkinID))
		if marshalErr != nil {
			return "", nil, errs.ErrInternal
		}
		if err := txRepo.MergeCafeGallery(ctx, row.CafeID, addedJSON); err != nil {
			return "", nil, err
		}
	}
	if len(detachedIDs) > 0 {
		if err := txRepo.RemoveGalleryPhotos(ctx, row.CafeID, checkinID, detachedIDs); err != nil {
			return "", nil, err
		}
	}
	if s.statsSvc != nil {
		if err := s.statsSvc.RecomputeWorkStatsTx(ctx, tx, row.CafeID, 0); err != nil {
			return "", nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		logger.CtxError(ctx, "[checkins.Update] commit failed", zap.Error(err))
		return "", nil, errs.ErrDatabase
	}
	return row.CafeID, detachedIDs, nil
}

func (s *serviceImpl) SoftDelete(
	ctx context.Context,
	userID, checkinID string,
) (*dto.CheckInMutationResponse, error) {
	if !validation.IsValidUUID(checkinID) {
		return nil, errs.NewValidationError("id must be a UUID")
	}
	if !validation.IsValidUUID(userID) {
		return nil, errs.ErrUnauthorized
	}

	tx, err := s.repo.BeginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	}()
	txRepo := s.repo.WithTx(tx)

	row, err := lockAuthorCheckIn(ctx, txRepo, userID, checkinID)
	if err != nil {
		return nil, err
	}

	if err := txRepo.SoftDeleteCheckIn(ctx, checkinID); err != nil {
		return nil, err
	}
	if err := txRepo.PurgeCafeGalleryBySourceIDs(ctx, row.CafeID, []string{checkinID}); err != nil {
		return nil, err
	}
	if s.statsSvc != nil {
		if err := s.statsSvc.RecomputeWorkStatsTx(ctx, tx, row.CafeID, 0); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		logger.CtxError(ctx, "[checkins.SoftDelete] commit failed", zap.Error(err))
		return nil, errs.ErrDatabase
	}

	photoIDs := extractPhotoIDs(row.Photos)
	if len(photoIDs) > 0 && s.imagesSvc != nil {
		s.imagesSvc.DeleteUnreferencedPhotos(ctx, photoIDs)
	}
	return &dto.CheckInMutationResponse{CafeID: row.CafeID}, nil
}

func lockAuthorCheckIn(
	ctx context.Context,
	txRepo dalcheckins.Repository,
	userID, checkinID string,
) (*dalcheckins.LockedCheckInRow, error) {
	// Take parent cafe lock before check-in lock (cafe -> checkin order prevents 40P01 deadlock).
	cafeID, foundCafe, err := txRepo.GetCheckInCafeID(ctx, checkinID)
	if err != nil {
		return nil, err
	}
	if foundCafe && cafeID != "" {
		if err := txRepo.LockCafeForUpdate(ctx, cafeID); err != nil {
			return nil, err
		}
	}

	row, found, err := txRepo.LockCheckInForUpdate(ctx, checkinID)
	if err != nil {
		return nil, err
	}
	if !found || row == nil || row.DeletedAt != nil {
		return nil, errs.NewNotFoundError("check-in")
	}
	if row.UserID != userID {
		return nil, errs.New(errs.CodeForbidden, "not your check-in")
	}
	return row, nil
}

func applyPhotoDelta(
	ctx context.Context,
	tx pgx.Tx,
	row *dalcheckins.LockedCheckInRow,
	checkinID string,
	removePhotoIDs []string,
	provisioned *serviceimages.ProvisionResult,
) ([]dto.StoredImage, []string, error) {
	existing := decodeStoredPhotos(row.Photos)
	removeSet := make(map[string]struct{}, len(removePhotoIDs))
	for _, id := range removePhotoIDs {
		removeSet[id] = struct{}{}
	}

	kept := make([]dto.StoredImage, 0, len(existing))
	detached := make([]string, 0)
	for _, p := range existing {
		if _, rm := removeSet[p.ID]; rm {
			if p.ID != "" {
				detached = append(detached, p.ID)
			}
			continue
		}
		kept = append(kept, p)
	}

	photoCap := checkinPhotoCap()
	if len(kept)+len(provisioned.Photos) > photoCap {
		return nil, nil, errs.New(errs.CodeInvalidPhotos, fmt.Sprintf("a check-in is limited to %d photos", photoCap))
	}
	if len(provisioned.Photos) == 0 && len(kept) == len(existing) {
		return nil, nil, nil
	}
	if len(provisioned.Photos) > 0 && provisioned.ConsumeTx != nil {
		if err := provisioned.ConsumeTx(ctx, tx); err != nil {
			return nil, nil, err
		}
	}
	merged := append(kept, photosWithSource(provisioned.Photos, checkinID)...)
	return merged, detached, nil
}

func buildUpdateFields(
	patch *UpdateCheckInInput,
	newPhotos []dto.StoredImage,
) (dalcheckins.UpdateCheckInFieldsParams, bool, error) {
	var fields dalcheckins.UpdateCheckInFieldsParams
	hasChanges := false

	if patch.HasScores {
		scoresJSON, err := util.MarshalToBytes(patch.Scores)
		if err != nil {
			return fields, false, errs.ErrInternal
		}
		fields.SetScores = true
		fields.ScoresJSON = scoresJSON
		hasChanges = true
	}
	if patch.HasMaxStay {
		fields.SetMaxStay = true
		fields.MaxStay = patch.MaxStay
		hasChanges = true
	}
	if patch.HasNote {
		fields.SetNote = true
		fields.Note = patch.Note
		hasChanges = true
	}
	if patch.HasVisitedAt {
		fields.SetVisitedAt = true
		fields.VisitedAt = patch.VisitedAt
		hasChanges = true
	}
	if newPhotos != nil {
		photosJSON, err := util.MarshalToBytes(newPhotos)
		if err != nil {
			return fields, false, errs.ErrInternal
		}
		fields.SetPhotos = true
		fields.PhotosJSON = photosJSON
		hasChanges = true
	}
	return fields, hasChanges, nil
}
