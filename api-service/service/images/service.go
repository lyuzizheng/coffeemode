package images

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	dalimages "coffeemode-api/dal/images"
	"coffeemode-api/dto"
	"coffeemode-api/integration/imageservice"
	"coffeemode-api/util/async"
)

const (
	provisionConcurrency = 2
	provisionTargetType  = "provision"
)

// StoredImageSource identifies where an attached image originated ("cafe" or "checkin").
type StoredImageSource struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// ProvisionedPhoto matches web/types/images.ts StoredImage (without source until attached).
type ProvisionedPhoto struct {
	ID        string             `json:"id"`
	Original  string             `json:"original"`
	Card      string             `json:"card"`
	Thumbnail string             `json:"thumbnail"`
	W         int                `json:"w"`
	H         int                `json:"h"`
	By        string             `json:"by"`
	At        string             `json:"at"`
	Source    *StoredImageSource `json:"source,omitempty"`
}

// ProvisionResult carries provisioned photo metadata plus transactional intent
// consumption and post-rollback R2 compensation closures.
type ProvisionResult struct {
	Photos     []ProvisionedPhoto
	ConsumeTx  func(ctx context.Context, tx pgx.Tx) error
	Compensate func(ctx context.Context)
}

// AttachPhotoResult reports whether one photo's post-commit attach re-stamp succeeded.
type AttachPhotoResult struct {
	ImageUUID string
	Attached  bool
}

// Service defines the Images domain service contract.
type Service interface {
	RequestUpload(ctx context.Context, userID string, sizeBytes int64) (*dto.ImageUploadResponse, error)
	ProvisionPhotos(ctx context.Context, userID string, photoIDs []string) (*ProvisionResult, error)
	AttachProvisionedPhotos(ctx context.Context, userID string, photoIDs []string, targetType, targetID string) []AttachPhotoResult
	DeleteUnreferencedPhotos(ctx context.Context, photoIDs []string)
}

type serviceImpl struct {
	repo      dalimages.Repository
	imgClient imageservice.Client
	processor Processor
}

var defaultService Service

// Init initializes the package-level Images service singleton.
func Init(repo dalimages.Repository, imgClient imageservice.Client, processor Processor) {
	defaultService = NewService(repo, imgClient, processor)
}

// GetService returns the initialized Images Service singleton.
func GetService() Service {
	return defaultService
}

// SetService replaces the package-level Service (intended for unit tests).
func SetService(s Service) {
	defaultService = s
}

// NewService constructs an Images Service with explicit DAL, integration, and processor deps.
func NewService(repo dalimages.Repository, imgClient imageservice.Client, processor Processor) Service {
	if processor == nil {
		processor = NewProcessor(nil, nil)
	}
	return &serviceImpl{
		repo:      repo,
		imgClient: imgClient,
		processor: processor,
	}
}

// ValidateUploadSize validates a claimed upload size in bytes matching
// web/shared/images/validation.ts 1:1.
func ValidateUploadSize(raw *float64) (int64, error) {
	if raw == nil {
		return 0, errs.New(errs.CodeInvalidRequest, "size (number, bytes) is required")
	}
	v := *raw
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || math.Trunc(v) != v {
		return 0, errs.New(errs.CodeInvalidRequest, "size must be a positive integer (bytes)")
	}
	sizeBytes := int64(v)
	if sizeBytes > MaxUploadBytes {
		return 0, errs.New(errs.CodeSizeExceeded, fmt.Sprintf("size must be at most %d bytes", MaxUploadBytes))
	}
	return sizeBytes, nil
}

func (s *serviceImpl) RequestUpload(
	ctx context.Context,
	userID string,
	sizeBytes int64,
) (*dto.ImageUploadResponse, error) {
	if sizeBytes <= 0 {
		return nil, errs.New(errs.CodeInvalidRequest, "size must be a positive integer (bytes)")
	}
	if sizeBytes > MaxUploadBytes {
		return nil, errs.New(errs.CodeSizeExceeded, fmt.Sprintf("size must be at most %d bytes", MaxUploadBytes))
	}

	uploadResp, err := s.imgClient.RequestUploadURL(ctx, sizeBytes)
	if err != nil {
		return nil, mapImageServiceError(err)
	}

	if err := s.repo.RecordUploadIntent(ctx, userID, uploadResp.ImageUUID); err != nil {
		return nil, err
	}
	return &dto.ImageUploadResponse{
		ImageUUID:      uploadResp.ImageUUID,
		UploadURL:      uploadResp.UploadURL,
		UploadHeaders:  uploadResp.UploadHeaders,
		PublicURL:      uploadResp.PublicURL,
		ExpiresAt:      uploadResp.ExpiresAt,
		MaxUploadBytes: uploadResp.MaxUploadBytes,
		Size:           uploadResp.Size,
	}, nil
}

func (s *serviceImpl) AttachProvisionedPhotos(
	ctx context.Context,
	userID string,
	photoIDs []string,
	targetType, targetID string,
) []AttachPhotoResult {
	if len(photoIDs) == 0 {
		return []AttachPhotoResult{}
	}
	if targetType == "" {
		targetType = "checkin"
	}

	results := make([]AttachPhotoResult, len(photoIDs))
	var wg sync.WaitGroup
	for i, id := range photoIDs {
		wg.Add(1)
		idx := i
		imageUUID := id
		async.Go(ctx, "images.attach.restamp", func(taskCtx context.Context) {
			defer wg.Done()
			attachURLs, err := s.imgClient.GetProcessURLs(taskCtx, imageservice.CompleteRequest{
				ImageUUID:  imageUUID,
				UserID:     userID,
				TargetType: targetType,
				TargetID:   targetID,
			})
			if err != nil {
				logger.CtxError(taskCtx, "photo-cleanup attach presign failed",
					zap.String("image_uuid", imageUUID),
					zap.Error(err),
				)
				results[idx] = AttachPhotoResult{ImageUUID: imageUUID, Attached: false}
				return
			}
			if s.processor != nil {
				if err := s.processor.RestampOriginal(taskCtx, attachURLs); err != nil {
					logger.CtxError(taskCtx, "photo-cleanup attach restamp failed",
						zap.String("image_uuid", imageUUID),
						zap.Error(err),
					)
					results[idx] = AttachPhotoResult{ImageUUID: imageUUID, Attached: false}
					return
				}
			}
			results[idx] = AttachPhotoResult{ImageUUID: imageUUID, Attached: true}
		})
	}
	wg.Wait()
	return results
}

func (s *serviceImpl) DeleteUnreferencedPhotos(ctx context.Context, photoIDs []string) {
	if len(photoIDs) == 0 || s.imgClient == nil {
		return
	}
	orphans := uniqueStrings(photoIDs)
	referenced, err := s.repo.SelectLivePhotoReferences(ctx, orphans)
	if err != nil {
		logger.CtxError(ctx, "photo-cleanup delete gate failed", zap.Error(err))
		return
	}
	orphans = subtractSet(orphans, referenced)
	s.deleteVariantsBestEffort(ctx, "photo-cleanup delete", orphans)
}

func (s *serviceImpl) deleteVariantsBestEffort(ctx context.Context, op string, photoIDs []string) {
	if len(photoIDs) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, id := range photoIDs {
		wg.Add(1)
		imageUUID := id
		async.Go(ctx, "images.delete.variant", func(taskCtx context.Context) {
			defer wg.Done()
			if err := s.imgClient.DeleteImageVariants(taskCtx, imageUUID, false); err != nil {
				logger.CtxError(taskCtx, op+" delete variant failed",
					zap.String("image_uuid", imageUUID),
					zap.Error(err),
				)
			}
		})
	}
	wg.Wait()
}

func mapImageServiceError(err error) error {
	var imgErr *imageservice.Error
	if errors.As(err, &imgErr) {
		return errs.NewWithStatus(errs.CodeImageServiceError, imgErr.Message, imgErr.Status)
	}
	return errs.ErrInternal
}

func subtractSet(source, exclude []string) []string {
	if len(exclude) == 0 {
		return source
	}
	excl := make(map[string]struct{}, len(exclude))
	for _, id := range exclude {
		excl[id] = struct{}{}
	}
	out := make([]string, 0, len(source))
	for _, id := range source {
		if _, skip := excl[id]; !skip {
			out = append(out, id)
		}
	}
	return out
}

func uniqueStrings(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}
