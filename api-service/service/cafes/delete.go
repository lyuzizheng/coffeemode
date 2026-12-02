package cafes

import (
	"context"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	dalcafes "coffeemode-api/dal/cafes"
	"coffeemode-api/dto"
	"coffeemode-api/util"
	"coffeemode-api/util/validation"
)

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
