// Package images provides Postgres data access for image upload intents
// and photo reference checks across cafes.gallery and checkins.photos.
package images

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"coffeemode-api/dal/model"
	"coffeemode-api/util/dbutil"
	"coffeemode-api/util/validation"
)

// ErrInvalidID indicates an invalid UUID was supplied for a required identifier.
var ErrInvalidID = errors.New("invalid user or image ID")

// Repository defines the data-access contract for image upload intents and photo references.
type Repository interface {
	WithTx(tx pgx.Tx) Repository
	RecordUploadIntent(ctx context.Context, userID, imageUUID string) error
	CheckUploadIntents(ctx context.Context, userID string, imageUUIDs []string) ([]string, error)
	ConsumeUploadIntents(ctx context.Context, userID string, imageUUIDs []string) (bool, error)
	SelectPhotoReferences(ctx context.Context, imageUUIDs []string) ([]string, error)
	SelectLivePhotoReferences(ctx context.Context, imageUUIDs []string) ([]string, error)
}

type repo struct {
	q      model.Querier
	withTx func(pgx.Tx) model.Querier
}

// NewRepository constructs an images Repository backed by *model.Queries.
func NewRepository(q *model.Queries) Repository {
	return &repo{
		q: q,
		withTx: func(tx pgx.Tx) model.Querier {
			return q.WithTx(tx)
		},
	}
}

// NewRepositoryWithQuerier constructs an images Repository from any model.Querier (for tests).
func NewRepositoryWithQuerier(q model.Querier) Repository {
	return &repo{q: q}
}

func (r *repo) WithTx(tx pgx.Tx) Repository {
	if tx == nil || r.withTx == nil {
		return r
	}
	return &repo{
		q:      r.withTx(tx),
		withTx: r.withTx,
	}
}

func (r *repo) RecordUploadIntent(ctx context.Context, userID, imageUUID string) error {
	uid, err := parsePgUUID(userID)
	if err != nil {
		return dbutil.Wrap(ctx, "images.RecordUploadIntent", ErrInvalidID)
	}
	iid, err := parsePgUUID(imageUUID)
	if err != nil {
		return dbutil.Wrap(ctx, "images.RecordUploadIntent", ErrInvalidID)
	}
	err = r.q.RecordUploadIntent(ctx, model.RecordUploadIntentParams{
		ImageUuid: iid,
		UserID:    uid,
	})
	return dbutil.Wrap(ctx, "images.RecordUploadIntent", err)
}

func (r *repo) CheckUploadIntents(ctx context.Context, userID string, imageUUIDs []string) ([]string, error) {
	uid, ok := parsePgUUIDOptional(userID)
	if !ok {
		return []string{}, nil
	}
	valid := make([]pgtype.UUID, 0, len(imageUUIDs))
	for _, raw := range imageUUIDs {
		if id, validID := parsePgUUIDOptional(raw); validID {
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return []string{}, nil
	}
	rows, err := r.q.CheckUploadIntents(ctx, model.CheckUploadIntentsParams{
		UserID:  uid,
		Column2: valid,
	})
	rows, err = dbutil.WrapWithResult(ctx, "images.CheckUploadIntents", rows, err)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if s := pgUUIDToString(row); s != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

func (r *repo) ConsumeUploadIntents(ctx context.Context, userID string, imageUUIDs []string) (bool, error) {
	if len(imageUUIDs) == 0 {
		return true, nil
	}
	uid, ok := parsePgUUIDOptional(userID)
	if !ok {
		return false, nil
	}
	uniqueInput := make(map[string]struct{}, len(imageUUIDs))
	parsed := make([]pgtype.UUID, 0, len(imageUUIDs))
	for _, raw := range imageUUIDs {
		id, validID := parsePgUUIDOptional(raw)
		if !validID {
			return false, nil
		}
		uniqueInput[uuid.UUID(id.Bytes).String()] = struct{}{}
		parsed = append(parsed, id)
	}
	rows, err := r.q.ConsumeUploadIntents(ctx, model.ConsumeUploadIntentsParams{
		UserID:  uid,
		Column2: parsed,
	})
	rows, err = dbutil.WrapWithResult(ctx, "images.ConsumeUploadIntents", rows, err)
	if err != nil {
		return false, err
	}
	consumed := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if s := pgUUIDToString(row); s != "" {
			consumed[s] = struct{}{}
		}
	}
	return len(consumed) == len(uniqueInput), nil
}

func (r *repo) SelectPhotoReferences(ctx context.Context, imageUUIDs []string) ([]string, error) {
	valid := filterValidUUIDs(imageUUIDs)
	if len(valid) == 0 {
		return []string{}, nil
	}
	rows, err := r.q.SelectPhotoReferences(ctx, valid)
	return dbutil.WrapWithResult(ctx, "images.SelectPhotoReferences", rows, err)
}

func (r *repo) SelectLivePhotoReferences(ctx context.Context, imageUUIDs []string) ([]string, error) {
	valid := filterValidUUIDs(imageUUIDs)
	if len(valid) == 0 {
		return []string{}, nil
	}
	rows, err := r.q.SelectLivePhotoReferences(ctx, valid)
	return dbutil.WrapWithResult(ctx, "images.SelectLivePhotoReferences", rows, err)
}

func filterValidUUIDs(ids []string) []string {
	valid := make([]string, 0, len(ids))
	for _, id := range ids {
		if validation.IsValidUUID(id) {
			valid = append(valid, id)
		}
	}
	return valid
}

func parsePgUUID(raw string) (pgtype.UUID, error) {
	id, ok := parsePgUUIDOptional(raw)
	if !ok {
		return pgtype.UUID{}, ErrInvalidID
	}
	return id, nil
}

func parsePgUUIDOptional(raw string) (pgtype.UUID, bool) {
	if !validation.IsValidUUID(raw) {
		return pgtype.UUID{}, false
	}
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}, false
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, true
}

func pgUUIDToString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}
