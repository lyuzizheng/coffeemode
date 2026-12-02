// Package checkins implements CoffeeMode's Check-ins domain: idempotent creation,
// revisit-window enforcement, edit/soft-delete with gallery sync and work_stats updates,
// atomic like toggling, and cursor-paginated newest/helpful public feeds.
package checkins

import (
	"context"
	"errors"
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
