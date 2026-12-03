package images

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/integration/imageservice"
	"coffeemode-api/util/async"
)

func (s *serviceImpl) ProvisionPhotos(
	ctx context.Context,
	userID string,
	photoIDs []string,
) (*ProvisionResult, error) {
	if len(photoIDs) == 0 {
		return &ProvisionResult{
			Photos:     []ProvisionedPhoto{},
			ConsumeTx:  func(context.Context, pgx.Tx) error { return nil },
			Compensate: func(context.Context) {},
		}, nil
	}

	validIDs, err := s.repo.CheckUploadIntents(ctx, userID, photoIDs)
	if err != nil {
		return nil, err
	}
	if len(validIDs) != len(photoIDs) {
		return nil, errs.New(errs.CodeInvalidPhotos, "one or more photos are invalid")
	}

	results, startedIDs, firstErr := s.runProvisionWorkers(ctx, userID, photoIDs)
	if firstErr != nil {
		s.compensateProvisionedPhotos(ctx, userID, startedIDs)
		return nil, firstErr
	}

	idsCopy := append([]string(nil), photoIDs...)
	return &ProvisionResult{
		Photos: results,
		ConsumeTx: func(txCtx context.Context, tx pgx.Tx) error {
			consumed, consumeErr := s.repo.WithTx(tx).ConsumeUploadIntents(txCtx, userID, idsCopy)
			if consumeErr != nil {
				return consumeErr
			}
			if !consumed {
				return errs.New(errs.CodeInvalidPhotos, "one or more photos are invalid")
			}
			return nil
		},
		Compensate: func(compCtx context.Context) {
			s.compensateProvisionedPhotos(compCtx, userID, idsCopy)
		},
	}, nil
}

type provisionState struct {
	mu       sync.Mutex
	nextIdx  int
	firstErr error
	started  []bool
	results  []ProvisionedPhoto
}

func (st *provisionState) claimNext(total int) (int, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.firstErr != nil || st.nextIdx >= total {
		return 0, false
	}
	idx := st.nextIdx
	st.nextIdx++
	st.started[idx] = true
	return idx, true
}

func (st *provisionState) recordError(err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.firstErr == nil {
		st.firstErr = err
	}
}

func (s *serviceImpl) runProvisionWorkers(
	ctx context.Context,
	userID string,
	photoIDs []string,
) ([]ProvisionedPhoto, []string, error) {
	st := &provisionState{
		started: make([]bool, len(photoIDs)),
		results: make([]ProvisionedPhoto, len(photoIDs)),
	}

	var wg sync.WaitGroup
	for range min(provisionConcurrency, len(photoIDs)) {
		wg.Add(1)
		async.Go(ctx, "images.provision.worker", func(taskCtx context.Context) {
			defer wg.Done()
			for {
				idx, ok := st.claimNext(len(photoIDs))
				if !ok {
					return
				}
				photo, err := s.provisionOne(taskCtx, userID, photoIDs[idx])
				if err != nil {
					st.recordError(err)
					return
				}
				st.results[idx] = photo
			}
		})
	}
	wg.Wait()

	if st.firstErr != nil {
		startedIDs := make([]string, 0, len(photoIDs))
		for i, wasStarted := range st.started {
			if wasStarted {
				startedIDs = append(startedIDs, photoIDs[i])
			}
		}
		return nil, startedIDs, st.firstErr
	}
	return st.results, nil, nil
}

func (s *serviceImpl) provisionOne(
	ctx context.Context,
	userID, imageUUID string,
) (ProvisionedPhoto, error) {
	processURLs, err := s.imgClient.GetProcessURLs(ctx, imageservice.CompleteRequest{
		ImageUUID:  imageUUID,
		UserID:     userID,
		TargetType: provisionTargetType,
		TargetID:   imageUUID,
	})
	if err != nil {
		var imgErr *imageservice.Error
		if errors.As(err, &imgErr) && imgErr.Status == http.StatusNotFound {
			return ProvisionedPhoto{}, errs.New(errs.CodeInvalidPhotos, "one or more photos are invalid")
		}
		return ProvisionedPhoto{}, mapImageServiceError(err)
	}

	processed, err := s.processor.ProcessImage(ctx, imageUUID, processURLs)
	if err != nil {
		return ProvisionedPhoto{}, mapProcessorError(err)
	}

	return ProvisionedPhoto{
		ID:        imageUUID,
		Original:  processURLs.Keys.Original,
		Card:      processURLs.Keys.Card,
		Thumbnail: processURLs.Keys.Thumbnail,
		W:         processed.Width,
		H:         processed.Height,
		By:        userID,
		At:        time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func (s *serviceImpl) compensateProvisionedPhotos(ctx context.Context, userID string, photoIDs []string) {
	if len(photoIDs) == 0 || s.imgClient == nil {
		return
	}

	orphans := photoIDs
	// Order is load-bearing (BRAWUKA-502): live-intent gate MUST run before DB reference gate.
	liveIntents, err := s.repo.CheckUploadIntents(ctx, userID, orphans)
	if err != nil {
		logger.CtxError(ctx, "provision-photos compensate live-intent gate failed", zap.Error(err))
		return
	}
	orphans = subtractSet(orphans, liveIntents)
	if len(orphans) == 0 {
		return
	}

	referenced, err := s.repo.SelectPhotoReferences(ctx, orphans)
	if err != nil {
		logger.CtxError(ctx, "provision-photos compensate reference gate failed", zap.Error(err))
		return
	}
	orphans = subtractSet(orphans, referenced)
	s.deleteVariantsBestEffort(ctx, "provision-photos compensate", orphans)
}

func mapProcessorError(err error) error {
	if errs.APIErrorOf(err) != nil {
		return err
	}
	switch {
	case errors.Is(err, ErrDecodeFailed):
		return errs.New(errs.CodeInvalidPhotos, "one or more photos are invalid")
	case errors.Is(err, ErrDownloadCapExceeded):
		return errs.New(errs.CodeSizeExceeded, "photo exceeds maximum allowed size")
	case errors.Is(err, ErrDownloadFailed), errors.Is(err, ErrUploadFailed), errors.Is(err, ErrEncodeFailed):
		return errs.New(errs.CodeImageServiceError, "image processing failed")
	default:
		return errs.ErrInternal
	}
}
