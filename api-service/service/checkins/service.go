// Package checkins implements CoffeeMode's Check-ins domain: idempotent creation,
// revisit-window enforcement, edit/soft-delete with gallery sync and work_stats updates,
// atomic like toggling, and cursor-paginated newest/helpful public feeds.
package checkins

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	dalcheckins "coffeemode-api/dal/checkins"
	"coffeemode-api/dto"
	serviceimages "coffeemode-api/service/images"
	servicestats "coffeemode-api/service/stats"
	"coffeemode-api/util"
	"coffeemode-api/util/validation"
)

// CreateCheckInResult carries the check-in ID and whether it was returned from an
// idempotency-key replay (HTTP 200) rather than a fresh insert (HTTP 201).
type CreateCheckInResult struct {
	CheckinID string
	Deduped   bool
}

// Service defines the Check-ins domain service contract.
type Service interface {
	Create(ctx context.Context, userID string, input *CreateCheckInInput) (*CreateCheckInResult, error)
	GetLastForCafe(ctx context.Context, userID, cafeID string) (*dto.LastCheckInResponse, error)
	Update(ctx context.Context, userID, checkinID string, patch *UpdateCheckInInput) (*dto.CheckInMutationResponse, error)
	SoftDelete(ctx context.Context, userID, checkinID string) (*dto.CheckInMutationResponse, error)
	ToggleLike(ctx context.Context, userID, checkinID string) (*dto.ToggleCheckInLikeResponse, error)
	ListPublicFeed(ctx context.Context, cafeID string, mode dto.CheckInFeedMode, rawCursor, viewerID string) (*dto.CheckInFeedPage, error)
}

type serviceImpl struct {
	repo      dalcheckins.Repository
	statsSvc  servicestats.Service
	imagesSvc serviceimages.Service
}

var defaultService Service

// Init initializes the package-level Check-ins service singleton.
func Init(repo dalcheckins.Repository, statsSvc servicestats.Service, imagesSvc serviceimages.Service) {
	defaultService = NewService(repo, statsSvc, imagesSvc)
}

// GetService returns the initialized Check-ins Service singleton.
func GetService() Service {
	return defaultService
}

// SetService replaces the package-level Service (intended for unit tests).
func SetService(s Service) {
	defaultService = s
}

// NewService constructs a Check-ins Service with explicit DAL and sibling service deps.
func NewService(
	repo dalcheckins.Repository,
	statsSvc servicestats.Service,
	imagesSvc serviceimages.Service,
) Service {
	return &serviceImpl{
		repo:      repo,
		statsSvc:  statsSvc,
		imagesSvc: imagesSvc,
	}
}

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

func (s *serviceImpl) GetLastForCafe(
	ctx context.Context,
	userID, cafeID string,
) (*dto.LastCheckInResponse, error) {
	if !validation.IsValidUUID(cafeID) {
		return nil, errs.NewValidationError("cafe_id (UUID) required")
	}
	row, found, err := s.repo.GetLastCheckInForCafe(ctx, userID, cafeID)
	if err != nil {
		return nil, err
	}
	var last *dto.LastCheckIn
	if found && row != nil {
		last = &dto.LastCheckIn{
			ID:        row.ID,
			Scores:    decodeScores(row.Scores),
			MaxStay:   row.MaxStay,
			Note:      row.Note,
			Photos:    decodePublicPhotos(row.Photos),
			VisitedAt: row.VisitedAt.UTC().Format(time.RFC3339Nano),
		}
	}
	return &dto.LastCheckInResponse{
		Checkin:            last,
		RevisitWindowHours: revisitWindowHours(),
	}, nil
}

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

func (s *serviceImpl) ToggleLike(
	ctx context.Context,
	userID, checkinID string,
) (*dto.ToggleCheckInLikeResponse, error) {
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

	res, err := txRepo.ToggleCheckInLike(ctx, userID, checkinID)
	if err != nil {
		if errors.Is(err, dalcheckins.ErrSelfLike) {
			return nil, errs.New(errs.CodeSelfLikeForbidden, "you cannot like your own check-in")
		}
		return nil, err
	}
	if res == nil || res.CheckinCount == 0 {
		return nil, errs.NewNotFoundError("check-in")
	}
	if res.IsAuthor && res.DeletedCount == 0 {
		return nil, errs.New(errs.CodeSelfLikeForbidden, "you cannot like your own check-in")
	}

	likesCount, err := txRepo.GetCheckInLikesCount(ctx, checkinID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		logger.CtxError(ctx, "[checkins.ToggleLike] commit failed", zap.Error(err))
		return nil, errs.ErrDatabase
	}
	return &dto.ToggleCheckInLikeResponse{
		Liked:      res.InsertedCount > 0,
		LikesCount: likesCount,
	}, nil
}

func (s *serviceImpl) ListPublicFeed(
	ctx context.Context,
	cafeID string,
	mode dto.CheckInFeedMode,
	rawCursor, viewerID string,
) (*dto.CheckInFeedPage, error) {
	if !validation.IsValidUUID(cafeID) {
		return nil, errs.NewValidationError("id must be a UUID")
	}
	if mode == "" {
		mode = dto.CheckInFeedModeNewest
	}
	if mode != dto.CheckInFeedModeNewest && mode != dto.CheckInFeedModeHelpful {
		return nil, errs.NewValidationError("mode must be one of: newest, helpful")
	}

	var cursor *dalcheckins.FeedCursor
	if rawCursor != "" {
		var err error
		cursor, err = DecodeFeedCursor(rawCursor, mode)
		if err != nil {
			return nil, err
		}
	}

	exists, err := s.repo.CafeExists(ctx, cafeID, viewerID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errs.NewNotFoundError("cafe")
	}

	pageSize := feedPageSize()
	rows, runID, err := s.queryFeedRows(ctx, cafeID, mode, viewerID, cursor, pageSize)
	if err != nil {
		return nil, err
	}
	return buildFeedPage(rows, mode, runID, viewerID, pageSize)
}

func (s *serviceImpl) queryFeedRows(
	ctx context.Context,
	cafeID string,
	mode dto.CheckInFeedMode,
	viewerID string,
	cursor *dalcheckins.FeedCursor,
	pageSize int,
) ([]dalcheckins.FeedRow, string, error) {
	if mode == dto.CheckInFeedModeNewest {
		rows, err := s.repo.QueryNewestFeedPage(ctx, cafeID, viewerID, cursor, pageSize)
		return rows, "", err
	}
	res, err := s.repo.QueryHelpfulFeedPage(ctx, cafeID, viewerID, cursor, pageSize)
	if err != nil {
		if errors.Is(err, dalcheckins.ErrCursorVersionExpired) {
			return nil, "", errs.New(errs.CodeCursorVersionExpired, "snapshot version expired; restart from page one")
		}
		return nil, "", err
	}
	if res == nil {
		return []dalcheckins.FeedRow{}, "", nil
	}
	return res.Rows, res.RunID, nil
}

func buildFeedPage(
	rows []dalcheckins.FeedRow,
	mode dto.CheckInFeedMode,
	runID, viewerID string,
	pageSize int,
) (*dto.CheckInFeedPage, error) {
	hasMore := len(rows) > pageSize
	pageRows := rows
	if hasMore {
		pageRows = rows[:pageSize]
	}

	items := make([]dto.PublicCheckIn, 0, len(pageRows))
	for _, row := range pageRows {
		items = append(items, dto.PublicCheckIn{
			ID:            row.ID,
			Scores:        decodeScores(row.Scores),
			MaxStay:       row.MaxStay,
			Note:          row.Note,
			Photos:        decodePublicPhotos(row.Photos),
			LikesCount:    row.LikesCount,
			LikedByViewer: viewerID != "" && row.LikedByViewer,
			OwnedByViewer: viewerID != "" && row.OwnedByViewer,
			VisitedAt:     row.VisitedAt.UTC().Format(time.RFC3339Nano),
			Author:        buildPublicAuthor(row.AuthorHandle, row.AuthorDisplayName, row.AuthorAvatarURL),
		})
	}

	var nextCursor *string
	if hasMore && len(pageRows) > 0 {
		encoded, err := encodeNextFeedCursor(mode, runID, pageRows[len(pageRows)-1])
		if err != nil {
			return nil, err
		}
		nextCursor = &encoded
	}
	return &dto.CheckInFeedPage{
		Checkins:   items,
		NextCursor: nextCursor,
	}, nil
}

func encodeNextFeedCursor(mode dto.CheckInFeedMode, runID string, last dalcheckins.FeedRow) (string, error) {
	if mode == dto.CheckInFeedModeHelpful && runID != "" {
		score := 0.0
		if last.SnapshotScore != nil {
			score = *last.SnapshotScore
		}
		return EncodeFeedCursor(FeedCursorPayload{
			V:         2,
			Mode:      dto.CheckInFeedModeHelpful,
			Run:       runID,
			Score:     &score,
			VisitedAt: last.CursorVisitedAt,
			ID:        last.ID,
		})
	}
	var likesPtr *int
	if mode == dto.CheckInFeedModeHelpful {
		v := last.LikesCount
		likesPtr = &v
	}
	return EncodeFeedCursor(FeedCursorPayload{
		V:         1,
		Mode:      mode,
		Likes:     likesPtr,
		VisitedAt: last.CursorVisitedAt,
		ID:        last.ID,
	})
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

func (s *serviceImpl) provisionPhotos(
	ctx context.Context,
	userID string,
	photoIDs []string,
) (*serviceimages.ProvisionResult, error) {
	if len(photoIDs) == 0 || s.imagesSvc == nil {
		return &serviceimages.ProvisionResult{
			Photos:     []serviceimages.ProvisionedPhoto{},
			ConsumeTx:  func(context.Context, pgx.Tx) error { return nil },
			Compensate: func(context.Context) {},
		}, nil
	}
	return s.imagesSvc.ProvisionPhotos(ctx, userID, photoIDs)
}

func photosWithSource(photos []serviceimages.ProvisionedPhoto, checkinID string) []dto.StoredImage {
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

func decodeScores(raw []byte) dto.CheckInScores {
	var scores dto.CheckInScores
	if len(raw) == 0 {
		return scores
	}
	_ = util.Unmarshal(raw, &scores) //nolint:errcheck // malformed JSON falls back to empty scores
	return scores
}

func decodeStoredPhotos(raw []byte) []dto.StoredImage {
	if len(raw) == 0 {
		return []dto.StoredImage{}
	}
	var photos []dto.StoredImage
	if err := util.Unmarshal(raw, &photos); err != nil || photos == nil {
		return []dto.StoredImage{}
	}
	return photos
}

func decodePublicPhotos(raw []byte) []dto.PublicStoredImage {
	stored := decodeStoredPhotos(raw)
	out := make([]dto.PublicStoredImage, 0, len(stored))
	for _, p := range stored {
		out = append(out, dto.PublicStoredImage{
			ID:        p.ID,
			Original:  p.Original,
			Card:      p.Card,
			Thumbnail: p.Thumbnail,
			W:         p.W,
			H:         p.H,
			At:        p.At,
			Source:    p.Source,
		})
	}
	return out
}

func extractPhotoIDs(raw []byte) []string {
	stored := decodeStoredPhotos(raw)
	ids := make([]string, 0, len(stored))
	for _, p := range stored {
		if p.ID != "" {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

func buildPublicAuthor(handle, displayName, avatarURL *string) *dto.PublicAuthor {
	if handle == nil || *handle == "" || displayName == nil || *displayName == "" {
		return nil
	}
	return &dto.PublicAuthor{
		Handle:      *handle,
		DisplayName: *displayName,
		AvatarURL:   avatarURL,
	}
}
