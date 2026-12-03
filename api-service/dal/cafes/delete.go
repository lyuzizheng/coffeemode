package cafes

import (
	"context"

	"coffeemode-api/dal/model"
	"coffeemode-api/util/dbutil"
)

func (r *repo) LockCafeForDelete(ctx context.Context, cafeID string) (*CafeDeleteLockRow, bool, error) {
	cid, ok := dbutil.ParsePgUUIDOptional(cafeID)
	if !ok {
		return nil, false, nil
	}
	row, err := r.q.LockCafeForDelete(ctx, cid)
	row, found, wrapErr := dbutil.WrapNotFound(ctx, "cafes.LockCafeForDelete", row, err)
	if wrapErr != nil || !found {
		return nil, false, wrapErr
	}
	return &CafeDeleteLockRow{
		ID:        dbutil.UUIDString(row.ID),
		CreatedBy: dbutil.UUIDPtr(row.CreatedBy),
		DeletedAt: dbutil.TimestamptzPtr(row.DeletedAt),
	}, true, nil
}

func (r *repo) CountOtherUsersLiveCheckins(ctx context.Context, cafeID, userID string) (int, error) {
	cid, err := parseRequiredUUID(cafeID)
	if err != nil {
		return 0, dbutil.Wrap(ctx, "cafes.CountOtherUsersLiveCheckins", ErrInvalidID)
	}
	uid, err := parseRequiredUUID(userID)
	if err != nil {
		return 0, dbutil.Wrap(ctx, "cafes.CountOtherUsersLiveCheckins", ErrInvalidID)
	}
	n, err := r.q.CountOtherUsersLiveCheckins(ctx, model.CountOtherUsersLiveCheckinsParams{
		CafeID: cid,
		UserID: uid,
	})
	n, err = dbutil.WrapWithResult(ctx, "cafes.CountOtherUsersLiveCheckins", n, err)
	return int(n), err
}

func (r *repo) LockCallerLiveCheckins(ctx context.Context, cafeID, userID string) ([]CallerCheckinRow, error) {
	cid, err := parseRequiredUUID(cafeID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "cafes.LockCallerLiveCheckins", ErrInvalidID)
	}
	uid, err := parseRequiredUUID(userID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "cafes.LockCallerLiveCheckins", ErrInvalidID)
	}
	rows, err := r.q.LockCallerLiveCheckins(ctx, model.LockCallerLiveCheckinsParams{
		CafeID: cid,
		UserID: uid,
	})
	rows, err = dbutil.WrapWithResult(ctx, "cafes.LockCallerLiveCheckins", rows, err)
	if err != nil {
		return nil, err
	}
	out := make([]CallerCheckinRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, CallerCheckinRow{
			ID:     dbutil.UUIDString(row.ID),
			Photos: row.Photos,
		})
	}
	return out, nil
}

func (r *repo) SoftDeleteCallerCheckins(ctx context.Context, cafeID, userID string) error {
	cid, err := parseRequiredUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.SoftDeleteCallerCheckins", ErrInvalidID)
	}
	uid, err := parseRequiredUUID(userID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.SoftDeleteCallerCheckins", ErrInvalidID)
	}
	err = r.q.SoftDeleteCallerCheckins(ctx, model.SoftDeleteCallerCheckinsParams{
		CafeID: cid,
		UserID: uid,
	})
	return dbutil.Wrap(ctx, "cafes.SoftDeleteCallerCheckins", err)
}

func (r *repo) PurgeCafeGalleryBySourceIDs(ctx context.Context, cafeID string, checkinIDs []string) error {
	cid, err := parseRequiredUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.PurgeCafeGalleryBySourceIDs", ErrInvalidID)
	}
	err = r.q.PurgeCafeGalleryBySourceIDs(ctx, model.PurgeCafeGalleryBySourceIDsParams{
		ID:      cid,
		Column2: checkinIDs,
	})
	return dbutil.Wrap(ctx, "cafes.PurgeCafeGalleryBySourceIDs", err)
}

func (r *repo) TransferCafeOwnership(ctx context.Context, cafeID, newOwnerID, prevOwnerID string) error {
	cid, err := parseRequiredUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.TransferCafeOwnership", ErrInvalidID)
	}
	newUID, err := parseRequiredUUID(newOwnerID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.TransferCafeOwnership", ErrInvalidID)
	}
	prevUID, err := parseRequiredUUID(prevOwnerID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.TransferCafeOwnership", ErrInvalidID)
	}
	err = r.q.TransferCafeOwnership(ctx, model.TransferCafeOwnershipParams{
		ID:          cid,
		CreatedBy:   newUID,
		CreatedBy_2: prevUID,
	})
	return dbutil.Wrap(ctx, "cafes.TransferCafeOwnership", err)
}

func (r *repo) GetCafeVisibilityRow(ctx context.Context, cafeID string) (*CafeVisibilityRow, bool, error) {
	cid, ok := dbutil.ParsePgUUIDOptional(cafeID)
	if !ok {
		return nil, false, nil
	}
	row, err := r.q.GetCafeVisibilityRow(ctx, cid)
	row, found, wrapErr := dbutil.WrapNotFound(ctx, "cafes.GetCafeVisibilityRow", row, err)
	if wrapErr != nil || !found {
		return nil, false, wrapErr
	}
	return &CafeVisibilityRow{
		ID:         dbutil.UUIDString(row.ID),
		CreatedBy:  dbutil.UUIDPtr(row.CreatedBy),
		Visibility: row.Visibility,
		DeletedAt:  dbutil.TimestamptzPtr(row.DeletedAt),
	}, true, nil
}

func (r *repo) UpdateCafeVisibility(ctx context.Context, cafeID, userID, visibility string) (int64, error) {
	cid, err := parseRequiredUUID(cafeID)
	if err != nil {
		return 0, dbutil.Wrap(ctx, "cafes.UpdateCafeVisibility", ErrInvalidID)
	}
	uid, err := parseRequiredUUID(userID)
	if err != nil {
		return 0, dbutil.Wrap(ctx, "cafes.UpdateCafeVisibility", ErrInvalidID)
	}
	affected, err := r.q.UpdateCafeVisibility(ctx, model.UpdateCafeVisibilityParams{
		ID:         cid,
		Visibility: visibility,
		CreatedBy:  uid,
	})
	return dbutil.WrapWithResult(ctx, "cafes.UpdateCafeVisibility", affected, err)
}
