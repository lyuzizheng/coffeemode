package profile

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"coffeemode-api/common/errs"
	dalprofile "coffeemode-api/dal/profile"
	"coffeemode-api/dto"
	servicecafes "coffeemode-api/service/cafes"
	"coffeemode-api/util/dbutil"
	"coffeemode-api/util/validation"
)

// GetExport returns the full GDPR data export bundle for the authenticated user.
func (s *serviceImpl) GetExport(ctx context.Context, userID string) (*dto.ProfileExportBundle, error) {
	if !validation.IsValidUUID(userID) {
		return nil, errs.New(errs.CodeUnauthorized, "")
	}
	data, err := s.repo.GetExportData(ctx, userID)
	if err != nil {
		return nil, err
	}

	checkins := make([]dto.ExportCheckIn, 0, len(data.CheckIns))
	for _, r := range data.CheckIns {
		checkins = append(checkins, dto.ExportCheckIn{
			ID:         pgUUIDStr(r.ID),
			CafeID:     pgUUIDStr(r.CafeID),
			VisitedAt:  pgTSStr(r.VisitedAt),
			Scores:     decodeScores(r.Scores),
			MaxStay:    pgTextPtr(r.MaxStay),
			Note:       pgTextPtr(r.Note),
			Photos:     decodeStoredImages(r.Photos),
			IsCreation: r.IsCreation.Bool,
			LikesCount: int(r.LikesCount),
			CreatedAt:  pgTSStr(r.CreatedAt),
			UpdatedAt:  pgTSStr(r.UpdatedAt),
			DeletedAt:  pgTSPtr(r.DeletedAt),
		})
	}

	cafes := make([]dto.ExportCafeCreated, 0, len(data.CafesCreated))
	for _, r := range data.CafesCreated {
		cafes = append(cafes, dto.ExportCafeCreated{
			ID:         pgUUIDStr(r.ID),
			Name:       r.Name,
			City:       pgTextPtr(r.City),
			Address:    pgTextPtr(r.Address),
			Lat:        r.Lat,
			Lng:        r.Lng,
			Visibility: r.Visibility,
			CreatedAt:  pgTSStr(r.CreatedAt),
		})
	}

	navs := make([]dto.ExportNavigation, 0, len(data.Navigations))
	for _, r := range data.Navigations {
		navs = append(navs, dto.ExportNavigation{
			ID:          pgUUIDStr(r.ID),
			CafeID:      pgUUIDStr(r.CafeID),
			Resolved:    r.Resolved.Bool,
			Outcome:     pgTextPtr(r.Outcome),
			AskCount:    int(r.AskCount),
			LastAskedAt: pgTSPtr(r.LastAskedAt),
			CreatedAt:   pgTSStr(r.CreatedAt),
		})
	}

	likes := make([]dto.ExportCheckInLike, 0, len(data.CheckInLikes))
	for _, r := range data.CheckInLikes {
		likes = append(likes, dto.ExportCheckInLike{
			ID:        pgUUIDStr(r.ID),
			CheckinID: pgUUIDStr(r.CheckinID),
			CreatedAt: pgTSStr(r.CreatedAt),
		})
	}

	intents := make([]dto.ExportImageUploadIntent, 0, len(data.UploadIntents))
	for _, r := range data.UploadIntents {
		intents = append(intents, dto.ExportImageUploadIntent{
			ImageUUID: pgUUIDStr(r.ImageUuid),
			CreatedAt: pgTSStr(r.CreatedAt),
		})
	}

	return &dto.ProfileExportBundle{
		ExportedAt:         s.nowFn().UTC().Format(time.RFC3339Nano),
		Profile:            ToUserProfile(data.Profile),
		Checkins:           checkins,
		CafesCreated:       cafes,
		Navigations:        navs,
		CheckinLikes:       likes,
		ImageUploadIntents: intents,
	}, nil
}

// DeleteAccount executes the atomic account teardown transaction (DG149, BRAWUKA-504/601/676/1082)
// and cleans up unreferenced R2 photos post-commit.
func (s *serviceImpl) DeleteAccount(ctx context.Context, userID string) (*dto.DeleteAccountResponse, error) {
	if !validation.IsValidUUID(userID) {
		return nil, errs.New(errs.CodeInvalidRequest, "invalid user id")
	}

	tx, err := s.repo.BeginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if rbErr := tx.Rollback(ctx); rbErr != nil {
			_ = rbErr
		}
	}()

	txRepo := s.repo.WithTx(tx)
	resp, photoIDs, err := s.applyAccountDeleteTx(ctx, tx, txRepo, userID)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, dbutil.Wrap(ctx, "service.profile.DeleteAccount.Commit", err)
	}

	if len(photoIDs) > 0 && s.images != nil {
		s.images.DeleteUnreferencedPhotos(ctx, photoIDs)
	}
	return resp, nil
}

func (s *serviceImpl) applyAccountDeleteTx(
	ctx context.Context,
	tx pgx.Tx,
	txRepo dalprofile.Repository,
	userID string,
) (*dto.DeleteAccountResponse, []string, error) {
	// 1. Account-scope advisory lock (BRAWUKA-676) before any row lock.
	if err := txRepo.AcquireAccountWriteLock(ctx, userID); err != nil {
		return nil, nil, err
	}

	// 2. Single-snapshot cafe lock (cafe id asc) + live check-ins (BRAWUKA-601).
	scopeRows, err := txRepo.LockAccountScope(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	cafeOrder, byCafe, checkinsRemoved := groupCheckInsByCafe(scopeRows)

	// 3. Soft-delete + detach all user check-ins and collect photo IDs for post-commit R2 sweep.
	photoBlobs, err := txRepo.TombstoneUserCheckIns(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	photoIDs := extractPhotoIDs(photoBlobs)

	// 4. Purge gallery entries and recompute work_stats once per affected cafe.
	for _, cafeID := range cafeOrder {
		if err := txRepo.PurgeCafeGalleryBySourceIDs(ctx, cafeID, byCafe[cafeID]); err != nil {
			return nil, nil, err
		}
		if s.stats != nil {
			if err := s.stats.RecomputeWorkStatsTx(ctx, tx, cafeID, 0); err != nil {
				return nil, nil, err
			}
		}
	}

	// 5. Hand created cafes to the service account (orphan shell semantics).
	transferred, err := txRepo.TransferUserCafesToService(ctx, userID, servicecafes.GetServiceAccountID())
	if err != nil {
		return nil, nil, err
	}

	// 6. Hard-delete likes, navigations, upload intents, profile, and auth_user.
	if err := txRepo.DeleteUserCheckInLikes(ctx, userID); err != nil {
		return nil, nil, err
	}
	if err := txRepo.DeleteUserNavigations(ctx, userID); err != nil {
		return nil, nil, err
	}
	if err := txRepo.DeleteUserImageUploadIntents(ctx, userID); err != nil {
		return nil, nil, err
	}
	if err := txRepo.DeleteUserProfile(ctx, userID); err != nil {
		return nil, nil, err
	}
	if err := txRepo.DeleteAuthUser(ctx, userID); err != nil {
		return nil, nil, err
	}

	return &dto.DeleteAccountResponse{
		OK:               true,
		CheckinsRemoved:  checkinsRemoved,
		CafesTransferred: int(transferred),
	}, photoIDs, nil
}

func groupCheckInsByCafe(rows []dalprofile.AccountScopeRow) ([]string, map[string][]string, int) {
	byCafe := make(map[string][]string)
	var order []string
	removed := 0
	for _, row := range rows {
		if row.CheckinID == nil {
			continue
		}
		if _, exists := byCafe[row.CafeID]; !exists {
			order = append(order, row.CafeID)
		}
		byCafe[row.CafeID] = append(byCafe[row.CafeID], *row.CheckinID)
		removed++
	}
	return order, byCafe, removed
}

func extractPhotoIDs(blobs [][]byte) []string {
	var ids []string
	for _, b := range blobs {
		for _, img := range decodeStoredImages(b) {
			if img.ID != "" {
				ids = append(ids, img.ID)
			}
		}
	}
	return ids
}

func pgUUIDStr(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}

func pgTextPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	v := t.String
	return &v
}

func pgTSStr(t pgtype.Timestamptz) string {
	if !t.Valid {
		return ""
	}
	return t.Time.UTC().Format(time.RFC3339Nano)
}

func pgTSPtr(t pgtype.Timestamptz) *string {
	if !t.Valid {
		return nil
	}
	s := t.Time.UTC().Format(time.RFC3339Nano)
	return &s
}
