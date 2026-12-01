package stats

import (
	"context"
	"sync"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	dalstats "coffeemode-api/dal/stats"
	"coffeemode-api/util"
	"coffeemode-api/util/async"
)

const recomputeConcurrency = 4

// Service defines the work_stats persistence and recompute contract.
type Service interface {
	IncrementalUpdateWorkStatsTx(
		ctx context.Context,
		tx pgx.Tx,
		cafeID, userID, insertedCheckinID string,
		socialWeight float64,
	) error
	IncrementalUpdateWorkStats(
		ctx context.Context,
		cafeID, userID, insertedCheckinID string,
		socialWeight float64,
	) error
	RecomputeWorkStatsTx(ctx context.Context, tx pgx.Tx, cafeID string, socialWeight float64) error
	RecomputeWorkStats(ctx context.Context, cafeID string, socialWeight float64) error
	RecomputeAllWorkStats(ctx context.Context, socialWeight float64) error
}

type serviceImpl struct {
	repo dalstats.Repository
}

var defaultService Service

// Init initializes the package-level Stats service singleton.
func Init(repo dalstats.Repository) {
	defaultService = NewService(repo)
}

// GetService returns the initialized Stats Service singleton.
func GetService() Service {
	return defaultService
}

// SetService replaces the package-level Service (intended for unit tests).
func SetService(s Service) {
	defaultService = s
}

// NewService constructs a Stats Service backed by dalstats.Repository.
func NewService(repo dalstats.Repository) Service {
	return &serviceImpl{repo: repo}
}

func (s *serviceImpl) IncrementalUpdateWorkStatsTx(
	ctx context.Context,
	tx pgx.Tx,
	cafeID, userID, insertedCheckinID string,
	socialWeight float64,
) error {
	return s.incrementalUpdateWithRepo(ctx, s.repo.WithTx(tx), cafeID, userID, insertedCheckinID, socialWeight)
}

func (s *serviceImpl) IncrementalUpdateWorkStats(
	ctx context.Context,
	cafeID, userID, insertedCheckinID string,
	socialWeight float64,
) error {
	tx, err := s.repo.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	}()

	if err := s.IncrementalUpdateWorkStatsTx(ctx, tx, cafeID, userID, insertedCheckinID, socialWeight); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		logger.CtxError(ctx, "[stats.IncrementalUpdateWorkStats] commit failed", zap.Error(err))
		return errs.ErrDatabase
	}
	return nil
}

func (s *serviceImpl) incrementalUpdateWithRepo(
	ctx context.Context,
	r dalstats.Repository,
	cafeID, userID, insertedCheckinID string,
	socialWeight float64,
) error {
	weights := DimWeightsFromConfig()
	decay := RecencyDecayFromConfig()

	rawStats, err := r.LockCafeWorkStatsForUpdate(ctx, cafeID)
	if err != nil {
		return err
	}
	currentStats := CoerceWorkStats(rawStats, weights)

	userRows, err := r.ListLiveCheckInsByCafeAndUser(ctx, cafeID, userID)
	if err != nil {
		return err
	}
	inputs := toCheckInInputs(userRows)

	priorRows, newRows, changedInDB := resolveChangedRowSets(inputs, insertedCheckinID)
	oldContrib := ComputeUserContribution(priorRows, socialWeight, decay)
	newContrib := ComputeUserContribution(newRows, socialWeight, decay)

	count, err := r.CountLiveCheckInsByCafe(ctx, cafeID)
	if err != nil {
		return err
	}
	nCheckins := count
	if !changedInDB {
		nCheckins++
	}

	nextStats := ApplyUserContributionDiff(currentStats, &oldContrib, &newContrib, nCheckins, weights)
	encoded, err := util.MarshalToBytes(nextStats)
	if err != nil {
		logger.CtxError(ctx, "[stats.incrementalUpdate] marshal work_stats failed", zap.Error(err))
		return errs.ErrInternal
	}
	return r.UpdateCafeWorkStats(ctx, cafeID, encoded)
}

func (s *serviceImpl) RecomputeWorkStatsTx(
	ctx context.Context,
	tx pgx.Tx,
	cafeID string,
	socialWeight float64,
) error {
	return s.recomputeWithRepo(ctx, s.repo.WithTx(tx), cafeID, socialWeight)
}

func (s *serviceImpl) RecomputeWorkStats(ctx context.Context, cafeID string, socialWeight float64) error {
	tx, err := s.repo.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	}()

	if err := s.RecomputeWorkStatsTx(ctx, tx, cafeID, socialWeight); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		logger.CtxError(ctx, "[stats.RecomputeWorkStats] commit failed", zap.Error(err))
		return errs.ErrDatabase
	}
	return nil
}

func (s *serviceImpl) recomputeWithRepo(
	ctx context.Context,
	r dalstats.Repository,
	cafeID string,
	socialWeight float64,
) error {
	if err := r.LockCafeForUpdate(ctx, cafeID); err != nil {
		return err
	}

	rows, err := r.ListLiveCheckInsByCafe(ctx, cafeID)
	if err != nil {
		return err
	}
	nextStats := ComputeCafeStats(toCheckInInputs(rows), socialWeight, RecencyDecayFromConfig(), DimWeightsFromConfig())
	encoded, err := util.MarshalToBytes(nextStats)
	if err != nil {
		logger.CtxError(ctx, "[stats.recompute] marshal work_stats failed", zap.Error(err))
		return errs.ErrInternal
	}
	return r.UpdateCafeWorkStats(ctx, cafeID, encoded)
}

type recomputePoolState struct {
	mu       sync.Mutex
	nextIdx  int
	firstErr error
}

func (st *recomputePoolState) claimNext(total int) (int, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.firstErr != nil || st.nextIdx >= total {
		return 0, false
	}
	idx := st.nextIdx
	st.nextIdx++
	return idx, true
}

func (st *recomputePoolState) recordError(err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.firstErr == nil {
		st.firstErr = err
	}
}

func (s *serviceImpl) RecomputeAllWorkStats(ctx context.Context, socialWeight float64) error {
	cafeIDs, err := s.repo.ListLiveCafeIDs(ctx)
	if err != nil {
		return err
	}
	if len(cafeIDs) == 0 {
		return nil
	}

	st := &recomputePoolState{}
	var wg sync.WaitGroup
	workers := min(recomputeConcurrency, len(cafeIDs))
	for range workers {
		wg.Add(1)
		async.Go(ctx, "stats.recompute_all.worker", func(taskCtx context.Context) {
			defer wg.Done()
			for {
				idx, ok := st.claimNext(len(cafeIDs))
				if !ok {
					return
				}
				if err := s.RecomputeWorkStats(taskCtx, cafeIDs[idx], socialWeight); err != nil {
					st.recordError(err)
					return
				}
			}
		})
	}
	wg.Wait()
	return st.firstErr
}

func resolveChangedRowSets(userRows []CheckInInput, insertedID string) (prior, next []CheckInInput, changedInDB bool) {
	prior = make([]CheckInInput, 0, len(userRows))
	for _, r := range userRows {
		if r.ID == insertedID {
			changedInDB = true
			continue
		}
		prior = append(prior, r)
	}
	return prior, userRows, changedInDB
}

func toCheckInInputs(rows []dalstats.CheckInRow) []CheckInInput {
	out := make([]CheckInInput, 0, len(rows))
	for _, row := range rows {
		out = append(out, CheckInInput{
			ID:         row.ID,
			CafeID:     row.CafeID,
			UserID:     row.UserID,
			Scores:     row.Scores,
			MaxStay:    row.MaxStay,
			LikesCount: row.LikesCount,
			VisitedAt:  row.VisitedAt,
			CreatedAt:  row.CreatedAt,
		})
	}
	return out
}
