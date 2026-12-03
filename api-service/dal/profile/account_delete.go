package profile

import (
	"context"
	"errors"
	"fmt"

	"coffeemode-api/dal/model"
	"coffeemode-api/util/dbutil"
)

// ErrInvalidServiceAccountID indicates a non-UUID service account ID was provided.
var ErrInvalidServiceAccountID = errors.New("invalid service_account_id")

func (r *repo) AcquireAccountWriteLock(ctx context.Context, userID string) error {
	return dbutil.Wrap(ctx, "dal.profile.AcquireAccountWriteLock", r.q.AcquireAccountWriteLock(ctx, userID))
}

func (r *repo) LockAccountScope(ctx context.Context, userID string) ([]AccountScopeRow, error) {
	uID, ok := dbutil.ParsePgUUID(userID)
	if !ok {
		return nil, nil
	}
	rows, err := r.q.LockAccountScope(ctx, uID)
	wrapped, wrapErr := dbutil.WrapWithResult(ctx, "dal.profile.LockAccountScope", rows, err)
	if wrapErr != nil {
		return nil, wrapErr
	}
	out := make([]AccountScopeRow, 0, len(wrapped))
	for _, row := range wrapped {
		out = append(out, AccountScopeRow{
			CafeID:    dbutil.UUIDString(row.CafeID),
			CheckinID: dbutil.UUIDPtr(row.CheckinID),
		})
	}
	return out, nil
}

func (r *repo) TombstoneUserCheckIns(ctx context.Context, userID string) ([][]byte, error) {
	uID, ok := dbutil.ParsePgUUID(userID)
	if !ok {
		return nil, nil
	}
	rows, err := r.q.TombstoneUserCheckIns(ctx, uID)
	return dbutil.WrapWithResult(ctx, "dal.profile.TombstoneUserCheckIns", rows, err)
}

func (r *repo) PurgeCafeGalleryBySourceIDs(ctx context.Context, cafeID string, checkinIDs []string) error {
	cID, ok := dbutil.ParsePgUUID(cafeID)
	if !ok || len(checkinIDs) == 0 {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.PurgeCafeGalleryBySourceIDs", r.q.PurgeCafeGalleryBySourceIDs(ctx, model.PurgeCafeGalleryBySourceIDsParams{
		ID:      cID,
		Column2: checkinIDs,
	}))
}

func (r *repo) TransferUserCafesToService(ctx context.Context, userID, serviceAccountID string) (int64, error) {
	uID, ok := dbutil.ParsePgUUID(userID)
	if !ok {
		return 0, nil
	}
	sID, ok := dbutil.ParsePgUUID(serviceAccountID)
	if !ok {
		return 0, fmt.Errorf("dal.profile.TransferUserCafesToService: %w %q", ErrInvalidServiceAccountID, serviceAccountID)
	}
	n, err := r.q.TransferUserCafesToService(ctx, model.TransferUserCafesToServiceParams{
		ServiceAccountID: sID,
		UserID:           uID,
	})
	return dbutil.WrapWithResult(ctx, "dal.profile.TransferUserCafesToService", n, err)
}

func (r *repo) DeleteUserCheckInLikes(ctx context.Context, userID string) error {
	uID, ok := dbutil.ParsePgUUID(userID)
	if !ok {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.DeleteUserCheckInLikes", r.q.DeleteUserCheckInLikes(ctx, uID))
}

func (r *repo) DeleteUserNavigations(ctx context.Context, userID string) error {
	uID, ok := dbutil.ParsePgUUID(userID)
	if !ok {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.DeleteUserNavigations", r.q.DeleteUserNavigations(ctx, uID))
}

func (r *repo) DeleteUserImageUploadIntents(ctx context.Context, userID string) error {
	uID, ok := dbutil.ParsePgUUID(userID)
	if !ok {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.DeleteUserImageUploadIntents", r.q.DeleteUserImageUploadIntents(ctx, uID))
}

func (r *repo) DeleteUserProfile(ctx context.Context, userID string) error {
	uID, ok := dbutil.ParsePgUUID(userID)
	if !ok {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.DeleteUserProfile", r.q.DeleteUserProfile(ctx, uID))
}

func (r *repo) DeleteAuthUser(ctx context.Context, userID string) error {
	uID, ok := dbutil.ParsePgUUID(userID)
	if !ok {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.DeleteAuthUser", r.q.DeleteAuthUser(ctx, uID))
}
