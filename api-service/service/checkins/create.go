package checkins

import (
	"context"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	dalcheckins "coffeemode-api/dal/checkins"
	serviceimages "coffeemode-api/service/images"
	"coffeemode-api/util"
	"coffeemode-api/util/validation"
)

func (s *serviceImpl) Create(
	ctx context.Context,
	userID string,
	input *CreateCheckInInput,
) (*CreateCheckInResult, error) {
	if !validation.IsValidUUID(userID) || input == nil || !validation.IsValidUUID(input.CafeID) {
		return nil, errs.NewValidationError("invalid user or cafe ID")
	}

	// DG61 fast path: replayed idempotency key returns original id BEFORE photo provisioning.
	if replay, found, err := lookupIdempotentReplay(ctx, s.repo, userID, input.IdempotencyKey); err != nil || found {
		return replay, err
	}

	// Fail fast on missing/inaccessible cafe BEFORE image processing.
	exists, err := s.repo.CafeExists(ctx, input.CafeID, userID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errs.NewNotFoundError("cafe")
	}

	provisioned, err := s.provisionPhotos(ctx, userID, input.PhotoIDs)
	if err != nil {
		return nil, err
	}

	created, err := s.createCheckInInTx(ctx, userID, input, provisioned)
	if err != nil {
		compensateIfProvisioned(ctx, provisioned)
		return nil, err
	}

	s.finalizeCreatedPhotos(ctx, userID, input.PhotoIDs, created, provisioned)
	return created, nil
}

func (s *serviceImpl) finalizeCreatedPhotos(
	ctx context.Context,
	userID string,
	photoIDs []string,
	created *CreateCheckInResult,
	provisioned *serviceimages.ProvisionResult,
) {
	if len(provisioned.Photos) == 0 {
		return
	}
	if created.Deduped {
		compensateIfProvisioned(ctx, provisioned)
		return
	}
	if s.imagesSvc != nil {
		s.imagesSvc.AttachProvisionedPhotos(ctx, userID, photoIDs, "checkin", created.CheckinID)
	}
}

func compensateIfProvisioned(ctx context.Context, provisioned *serviceimages.ProvisionResult) {
	if provisioned != nil && len(provisioned.Photos) > 0 && provisioned.Compensate != nil {
		provisioned.Compensate(ctx)
	}
}

func lookupIdempotentReplay(
	ctx context.Context,
	repo dalcheckins.Repository,
	userID string,
	key *string,
) (*CreateCheckInResult, bool, error) {
	if key == nil || *key == "" {
		return nil, false, nil
	}
	replayID, found, err := repo.SelectIdempotentCheckIn(ctx, userID, *key)
	if err != nil || !found {
		return nil, false, err
	}
	return &CreateCheckInResult{CheckinID: replayID, Deduped: true}, true, nil
}

func (s *serviceImpl) createCheckInInTx(
	ctx context.Context,
	userID string,
	input *CreateCheckInInput,
	provisioned *serviceimages.ProvisionResult,
) (*CreateCheckInResult, error) {
	scoresJSON, err := util.MarshalToBytes(input.Scores)
	if err != nil {
		return nil, errs.ErrInternal
	}

	tx, err := s.repo.BeginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	}()
	txRepo := s.repo.WithTx(tx)

	if err := acquireCreateLocksAndVerifyCafe(ctx, txRepo, userID, input.CafeID); err != nil {
		return nil, err
	}

	// Check raced idempotency replay after lock before revisit-window duplicate error.
	if replay, found, err := lookupIdempotentReplay(ctx, txRepo, userID, input.IdempotencyKey); err != nil || found {
		return replay, err
	}

	if err := checkRevisitWindow(ctx, txRepo, input.CafeID, userID); err != nil {
		return nil, err
	}

	checkinID, deduped, err := insertCheckInWithDedupe(ctx, txRepo, userID, input, scoresJSON)
	if err != nil {
		return nil, err
	}

	if err := s.finalizeCreateInTx(ctx, tx, txRepo, userID, input.CafeID, checkinID, deduped, provisioned); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		logger.CtxError(ctx, "[checkins.Create] commit failed", zap.Error(err))
		return nil, errs.ErrDatabase
	}
	return &CreateCheckInResult{CheckinID: checkinID, Deduped: deduped}, nil
}

func (s *serviceImpl) finalizeCreateInTx(
	ctx context.Context,
	tx pgx.Tx,
	txRepo dalcheckins.Repository,
	userID, cafeID, checkinID string,
	deduped bool,
	provisioned *serviceimages.ProvisionResult,
) error {
	if !deduped && len(provisioned.Photos) > 0 {
		if err := attachPhotosInTx(ctx, tx, txRepo, cafeID, checkinID, provisioned); err != nil {
			return err
		}
	}
	if err := txRepo.AutoResolveNavigations(ctx, userID, cafeID); err != nil {
		return err
	}
	if !deduped && s.statsSvc != nil {
		return s.statsSvc.IncrementalUpdateWorkStatsTx(ctx, tx, cafeID, userID, checkinID, 0)
	}
	return nil
}

func acquireCreateLocksAndVerifyCafe(
	ctx context.Context,
	txRepo dalcheckins.Repository,
	userID, cafeID string,
) error {
	if err := txRepo.AcquireAccountWriteLock(ctx, userID); err != nil {
		return err
	}
	if err := txRepo.AcquireCreateCheckInLock(ctx, userID, cafeID); err != nil {
		return err
	}
	// Lock the parent cafe row FOR UPDATE before inserting into checkins so
	// concurrent check-ins from distinct users cannot deadlock upgrading
	// Postgres's implicit FK FOR KEY SHARE lock to FOR UPDATE in work_stats.
	if err := txRepo.LockCafeForUpdate(ctx, cafeID); err != nil {
		return err
	}
	exists, err := txRepo.CafeExists(ctx, cafeID, userID)
	if err != nil {
		return err
	}
	if !exists {
		return errs.NewNotFoundError("cafe")
	}
	return nil
}

func checkRevisitWindow(ctx context.Context, txRepo dalcheckins.Repository, cafeID, userID string) error {
	existingID, found, err := txRepo.SelectRecentCheckIn(ctx, cafeID, userID, revisitWindowHours())
	if err != nil {
		return err
	}
	if found {
		return errs.New(errs.CodeDuplicateCheckin, "check-in already exists for this visit").
			WithDetails(map[string]any{"existing_checkin_id": existingID})
	}
	return nil
}

func insertCheckInWithDedupe(
	ctx context.Context,
	txRepo dalcheckins.Repository,
	userID string,
	input *CreateCheckInInput,
	scoresJSON []byte,
) (string, bool, error) {
	checkinID, inserted, err := txRepo.InsertRegularCheckIn(ctx, dalcheckins.InsertRegularCheckInParams{
		CafeID:         input.CafeID,
		UserID:         userID,
		ScoresJSON:     scoresJSON,
		MaxStay:        input.MaxStay,
		Note:           input.Note,
		PhotosJSON:     []byte("[]"),
		VisitedAt:      input.VisitedAt,
		IdempotencyKey: input.IdempotencyKey,
	})
	if err != nil {
		return "", false, err
	}
	if inserted {
		return checkinID, false, nil
	}
	if input.IdempotencyKey != nil && *input.IdempotencyKey != "" {
		racedID, found, err := txRepo.SelectIdempotentCheckIn(ctx, userID, *input.IdempotencyKey)
		if err != nil {
			return "", false, err
		}
		if found {
			return racedID, true, nil
		}
	}
	return "", false, errs.ErrDatabase
}

func attachPhotosInTx(
	ctx context.Context,
	tx pgx.Tx,
	txRepo dalcheckins.Repository,
	cafeID, checkinID string,
	provisioned *serviceimages.ProvisionResult,
) error {
	if provisioned.ConsumeTx != nil {
		if err := provisioned.ConsumeTx(ctx, tx); err != nil {
			return err
		}
	}
	photosJSON, err := util.MarshalToBytes(photosWithSource(provisioned.Photos, checkinID))
	if err != nil {
		return errs.ErrInternal
	}
	if err := txRepo.SetCheckinPhotos(ctx, checkinID, photosJSON); err != nil {
		return err
	}
	return txRepo.MergeCafeGallery(ctx, cafeID, photosJSON)
}
