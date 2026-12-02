package stats

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dalstats "coffeemode-api/dal/stats"
	"coffeemode-api/dto"
	"coffeemode-api/util"
)

func fptr(v float64) *float64 { return &v }
func sptr(s string) *string   { return &s }

func TestCoerceWorkStats(t *testing.T) {
	t.Parallel()
	weights := DefaultDimWeights()

	tests := []struct {
		name     string
		raw      string
		validate func(t *testing.T, got dto.WorkStats)
	}{
		{
			name: "empty bytes yields zeroed stats",
			raw:  "",
			validate: func(t *testing.T, got dto.WorkStats) {
				assert.Equal(t, 0, got.NUsers)
				assert.Equal(t, 0, got.NCheckins)
				assert.Nil(t, got.ExperienceScore)
				assert.Nil(t, got.CompositeScore)
				assert.NotNil(t, got.Policies.MaxStay)
				assert.NotEmpty(t, got.UpdatedAt)
			},
		},
		{
			name: "invalid json yields zeroed stats",
			raw:  "{not-json",
			validate: func(t *testing.T, got dto.WorkStats) {
				assert.Equal(t, 0, got.NUsers)
				assert.Nil(t, got.ExperienceScore)
			},
		},
		{
			name: "legacy row derives missing scores from dims",
			raw:  `{"n_users":2,"n_checkins":3,"dims":{"wifi":{"sum":160,"n":2},"overall":{"sum":180,"n":2}}}`,
			validate: func(t *testing.T, got dto.WorkStats) {
				assert.Equal(t, 2, got.NUsers)
				assert.Equal(t, 3, got.NCheckins)
				require.NotNil(t, got.ExperienceScore)
				assert.InDelta(t, 90.0, *got.ExperienceScore, 1e-9)
				require.NotNil(t, got.CompositeScore)
				assert.InDelta(t, 80.0, *got.CompositeScore, 1e-9)
			},
		},
		{
			name: "explicitly persisted null scores stay null",
			raw:  `{"dims":{"wifi":{"sum":80,"n":1},"overall":{"sum":90,"n":1}},"experience_score":null,"composite_score":null}`,
			validate: func(t *testing.T, got dto.WorkStats) {
				assert.Nil(t, got.ExperienceScore)
				assert.Nil(t, got.CompositeScore)
			},
		},
		{
			name: "non-numeric persisted scores recompute from dims",
			raw:  `{"dims":{"wifi":{"sum":70,"n":1},"overall":{"sum":85,"n":1}},"experience_score":"bad","composite_score":"bad"}`,
			validate: func(t *testing.T, got dto.WorkStats) {
				require.NotNil(t, got.ExperienceScore)
				assert.InDelta(t, 85.0, *got.ExperienceScore, 1e-9)
				require.NotNil(t, got.CompositeScore)
				assert.InDelta(t, 70.0, *got.CompositeScore, 1e-9)
			},
		},
		{
			name: "preserves valid updated_at and max_stay map",
			raw:  `{"policies":{"max_stay":{"unlimited":3,"2h":1}},"updated_at":"2026-01-15T10:00:00Z"}`,
			validate: func(t *testing.T, got dto.WorkStats) {
				assert.Equal(t, "2026-01-15T10:00:00Z", got.UpdatedAt)
				assert.Equal(t, map[string]int{"unlimited": 3, "2h": 1}, got.Policies.MaxStay)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := CoerceWorkStats([]byte(tc.raw), weights)
			tc.validate(t, got)
		})
	}
}

func TestComputeUserContribution_RecencyDecayAndTieBreaking(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 3, 3, 10, 0, 0, 0, time.UTC)

	t.Run("geometric decay 0.6 across 3 visits", func(t *testing.T) {
		t.Parallel()
		checkins := []CheckInInput{
			// Deliberately unsorted
			{ID: "c1", UserID: "u1", Scores: dto.CheckInScores{Wifi: fptr(50), Overall: fptr(60)}, MaxStay: sptr("1h"), VisitedAt: t1, CreatedAt: t1},
			{ID: "c3", UserID: "u1", Scores: dto.CheckInScores{Wifi: fptr(100), Overall: fptr(90)}, MaxStay: sptr("unlimited"), VisitedAt: t3, CreatedAt: t3},
			{ID: "c2", UserID: "u1", Scores: dto.CheckInScores{Wifi: fptr(80)}, MaxStay: sptr("2h"), VisitedAt: t2, CreatedAt: t2},
		}

		got := ComputeUserContribution(checkins, 0, 0.6)
		// Weights: rank 0 (c3) = 1.0, rank 1 (c2) = 0.6, rank 2 (c1) = 0.36
		wantWifi := (100*1.0 + 80*0.6 + 50*0.36) / (1.0 + 0.6 + 0.36)
		wantOverall := (90*1.0 + 60*0.36) / (1.0 + 0.36) // c2 omitted overall

		require.NotNil(t, got.Dims[dto.WorkDimWifi])
		assert.InDelta(t, wantWifi, *got.Dims[dto.WorkDimWifi], 1e-9)
		require.NotNil(t, got.Dims[dto.WorkDimOverall])
		assert.InDelta(t, wantOverall, *got.Dims[dto.WorkDimOverall], 1e-9)
		assert.Nil(t, got.Dims[dto.WorkDimOutlets])
		require.NotNil(t, got.MaxStay)
		assert.Equal(t, "unlimited", *got.MaxStay)
	})

	t.Run("tie-breaking by visited_at desc, created_at desc, id desc", func(t *testing.T) {
		t.Parallel()
		// Same visited_at and created_at -> higher ID wins rank 0
		a := CheckInInput{ID: "aaaa", UserID: "u1", Scores: dto.CheckInScores{Wifi: fptr(40)}, MaxStay: sptr("1h"), VisitedAt: t1, CreatedAt: t1}
		b := CheckInInput{ID: "zzzz", UserID: "u1", Scores: dto.CheckInScores{Wifi: fptr(100)}, MaxStay: sptr("3h"), VisitedAt: t1, CreatedAt: t1}

		gotAB := ComputeUserContribution([]CheckInInput{a, b}, 0, 0.6)
		gotBA := ComputeUserContribution([]CheckInInput{b, a}, 0, 0.6)

		want := (100*1.0 + 40*0.6) / 1.6
		assert.InDelta(t, want, *gotAB.Dims[dto.WorkDimWifi], 1e-9)
		assert.InDelta(t, want, *gotBA.Dims[dto.WorkDimWifi], 1e-9)
		assert.Equal(t, "3h", *gotAB.MaxStay)
		assert.Equal(t, "3h", *gotBA.MaxStay)

		// Same visited_at, newer created_at wins even with smaller ID
		cNewer := CheckInInput{ID: "0001", UserID: "u1", Scores: dto.CheckInScores{Wifi: fptr(90)}, MaxStay: sptr("2h"), VisitedAt: t1, CreatedAt: t2}
		gotCreated := ComputeUserContribution([]CheckInInput{b, cNewer}, 0, 0.6)
		wantCreated := (90*1.0 + 100*0.6) / 1.6
		assert.InDelta(t, wantCreated, *gotCreated.Dims[dto.WorkDimWifi], 1e-9)
		assert.Equal(t, "2h", *gotCreated.MaxStay)
	})

	t.Run("social weight boosts liked check-ins", func(t *testing.T) {
		t.Parallel()
		c1 := CheckInInput{ID: "c1", UserID: "u1", Scores: dto.CheckInScores{Wifi: fptr(50)}, LikesCount: 10, VisitedAt: t1, CreatedAt: t1}
		c2 := CheckInInput{ID: "c2", UserID: "u1", Scores: dto.CheckInScores{Wifi: fptr(100)}, LikesCount: 0, VisitedAt: t2, CreatedAt: t2}

		got := ComputeUserContribution([]CheckInInput{c1, c2}, 0.5, 0.6)
		// c2 rank 0: 1.0 * (1 + 0) = 1.0
		// c1 rank 1: 0.6 * (1 + 0.5 * 1.0) = 0.9
		want := (100*1.0 + 50*0.9) / (1.0 + 0.9)
		assert.InDelta(t, want, *got.Dims[dto.WorkDimWifi], 1e-9)
	})
}

func TestIncrementalVsFullRecomputeEquivalence(t *testing.T) {
	t.Parallel()
	weights := DefaultDimWeights()
	decay := 0.6

	base := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	events := []CheckInInput{
		{
			ID: "01", UserID: "u1",
			Scores:    dto.CheckInScores{Wifi: fptr(80), Outlets: fptr(70), Overall: fptr(85)},
			MaxStay:   sptr("unlimited"),
			VisitedAt: base, CreatedAt: base,
		},
		{
			ID: "02", UserID: "u2",
			Scores:    dto.CheckInScores{Wifi: fptr(60), Seats: fptr(90), Temp: fptr(75), Coffee: fptr(85), Overall: fptr(75)},
			MaxStay:   sptr("2h"),
			VisitedAt: base.Add(time.Hour), CreatedAt: base.Add(time.Hour),
		},
		{
			// Backdated check-in for u1 (older than "01")
			ID: "03", UserID: "u1",
			Scores:    dto.CheckInScores{Wifi: fptr(40), Coffee: fptr(95), Overall: fptr(50)},
			MaxStay:   sptr("1h"),
			VisitedAt: base.Add(-24 * time.Hour), CreatedAt: base.Add(2 * time.Hour),
		},
		{
			// Newer check-in for u1 overriding max_stay
			ID: "04", UserID: "u1",
			Scores:    dto.CheckInScores{Wifi: fptr(95), Outlets: fptr(90), Overall: fptr(92)},
			MaxStay:   sptr("2h"),
			VisitedAt: base.Add(48 * time.Hour), CreatedAt: base.Add(48 * time.Hour),
		},
	}

	incremental := EmptyWorkStats()
	var persisted []CheckInInput
	byUser := map[string][]CheckInInput{}

	for _, ev := range events {
		prior := byUser[ev.UserID]
		oldContrib := ComputeUserContribution(prior, 0, decay)
		nextUserRows := append(append([]CheckInInput(nil), prior...), ev)
		byUser[ev.UserID] = nextUserRows
		persisted = append(persisted, ev)
		newContrib := ComputeUserContribution(nextUserRows, 0, decay)

		incremental = ApplyUserContributionDiff(incremental, &oldContrib, &newContrib, len(persisted), weights)
		full := ComputeCafeStats(persisted, 0, decay, weights)

		assert.Equal(t, full.NUsers, incremental.NUsers)
		assert.Equal(t, full.NCheckins, incremental.NCheckins)
		assert.Equal(t, full.Policies.MaxStay, incremental.Policies.MaxStay)
		for _, dim := range dto.WorkDims() {
			assert.Equal(t, full.Dims.Get(dim).N, incremental.Dims.Get(dim).N, "dim=%s", dim)
			assert.InDelta(t, full.Dims.Get(dim).Sum, incremental.Dims.Get(dim).Sum, 1e-9, "dim=%s", dim)
		}
		require.NotNil(t, full.ExperienceScore)
		require.NotNil(t, incremental.ExperienceScore)
		assert.InDelta(t, *full.ExperienceScore, *incremental.ExperienceScore, 1e-9)
		require.NotNil(t, full.CompositeScore)
		require.NotNil(t, incremental.CompositeScore)
		assert.InDelta(t, *full.CompositeScore, *incremental.CompositeScore, 1e-9)
	}

	// Verify final max_stay consensus is "2h" (both u1 and u2 latest = "2h")
	consensus := PolicyMaxStayConsensus(incremental)
	require.NotNil(t, consensus)
	assert.Equal(t, "2h", *consensus)
}

func TestApplyUserContributionDiff_ZeroClampingAndEdgeCases(t *testing.T) {
	t.Parallel()
	weights := DefaultDimWeights()

	// Snapshot disagrees with before-image (e.g., duplicate delete) -> clamp cleanly at 0
	empty := EmptyWorkStats()
	oldContrib := UserContribution{
		Dims:    map[dto.WorkDim]*float64{dto.WorkDimWifi: fptr(80), dto.WorkDimOverall: fptr(90)},
		MaxStay: sptr("2h"),
	}
	next := ApplyUserContributionDiff(empty, &oldContrib, nil, 0, weights)
	assert.Equal(t, 0, next.NUsers)
	assert.Equal(t, 0, next.NCheckins)
	assert.Equal(t, 0, next.Dims.Wifi.N)
	assert.Equal(t, 0.0, next.Dims.Wifi.Sum)
	assert.Empty(t, next.Policies.MaxStay)
	assert.Nil(t, next.ExperienceScore)
	assert.Nil(t, next.CompositeScore)

	// DimMean rounding
	s := EmptyWorkStats()
	s.Dims.Wifi = dto.DimStat{Sum: 151, N: 2} // 75.5 -> rounds to 76
	mean := DimMean(s, dto.WorkDimWifi)
	require.NotNil(t, mean)
	assert.Equal(t, int(math.Round(75.5)), *mean)
	assert.Nil(t, DimMean(s, dto.WorkDimCoffee))
}

func TestGetConsensusOption(t *testing.T) {
	t.Parallel()
	assert.Nil(t, GetConsensusOption(nil))
	assert.Nil(t, GetConsensusOption(map[string]int{}))
	assert.Nil(t, GetConsensusOption(map[string]int{"2h": 0}))

	winner := GetConsensusOption(map[string]int{"1h": 2, "unlimited": 5, "2h": 3})
	require.NotNil(t, winner)
	assert.Equal(t, "unlimited", *winner)

	// Deterministic lexicographical tie-break
	tie := GetConsensusOption(map[string]int{"unlimited": 2, "2h": 2})
	require.NotNil(t, tie)
	assert.Equal(t, "2h", *tie)
}

// --- Aggregate Service Tests with mock DAL ---

type mockStatsRepo struct {
	mu           sync.Mutex
	cafeStats    map[string][]byte
	checkins     map[string][]dalstats.CheckInRow
	liveCafeIDs  []string
	failOnCafeID string
}

func (m *mockStatsRepo) BeginTx(_ context.Context) (pgx.Tx, error) {
	return &noopTx{}, nil
}

func (m *mockStatsRepo) WithTx(_ pgx.Tx) dalstats.Repository {
	return m
}

func (m *mockStatsRepo) LockCafeForUpdate(_ context.Context, cafeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failOnCafeID == cafeID {
		return errors.New("lock failed")
	}
	return nil
}

func (m *mockStatsRepo) LockCafeWorkStatsForUpdate(_ context.Context, cafeID string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cafeStats[cafeID], nil
}

func (m *mockStatsRepo) ListLiveCheckInsByCafe(_ context.Context, cafeID string) ([]dalstats.CheckInRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]dalstats.CheckInRow(nil), m.checkins[cafeID]...), nil
}

func (m *mockStatsRepo) ListLiveCheckInsByCafeAndUser(_ context.Context, cafeID, userID string) ([]dalstats.CheckInRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []dalstats.CheckInRow
	for _, r := range m.checkins[cafeID] {
		if r.UserID == userID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *mockStatsRepo) CountLiveCheckInsByCafe(_ context.Context, cafeID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.checkins[cafeID]), nil
}

func (m *mockStatsRepo) UpdateCafeWorkStats(_ context.Context, cafeID string, statsJSON []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cafeStats == nil {
		m.cafeStats = map[string][]byte{}
	}
	m.cafeStats[cafeID] = append([]byte(nil), statsJSON...)
	return nil
}

func (m *mockStatsRepo) ListLiveCafeIDs(_ context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.liveCafeIDs...), nil
}

type noopTx struct {
	pgx.Tx
}

func (n *noopTx) Commit(_ context.Context) error   { return nil }
func (n *noopTx) Rollback(_ context.Context) error { return nil }

func TestStatsService_IncrementalAndRecomputeAll(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now().UTC()

	repo := &mockStatsRepo{
		cafeStats:   map[string][]byte{},
		liveCafeIDs: []string{"cafe-1", "cafe-2", "cafe-3", "cafe-4", "cafe-5"},
		checkins: map[string][]dalstats.CheckInRow{
			"cafe-1": {
				{ID: "ck-1", CafeID: "cafe-1", UserID: "u-1", Scores: dto.CheckInScores{Wifi: fptr(88), Overall: fptr(92)}, MaxStay: sptr("unlimited"), VisitedAt: now, CreatedAt: now},
			},
			"cafe-2": {
				{ID: "ck-2", CafeID: "cafe-2", UserID: "u-2", Scores: dto.CheckInScores{Overall: fptr(70)}, MaxStay: sptr("2h"), VisitedAt: now, CreatedAt: now},
			},
		},
	}

	svc := NewService(repo)

	// Incremental update for cafe-1
	err := svc.IncrementalUpdateWorkStatsTx(ctx, &noopTx{}, "cafe-1", "u-1", "ck-1", 0)
	require.NoError(t, err)

	var decoded dto.WorkStats
	require.NoError(t, util.Unmarshal(repo.cafeStats["cafe-1"], &decoded))
	assert.Equal(t, 1, decoded.NUsers)
	assert.Equal(t, 1, decoded.NCheckins)
	require.NotNil(t, decoded.ExperienceScore)
	assert.InDelta(t, 92.0, *decoded.ExperienceScore, 1e-9)

	// Concurrent recompute all
	err = svc.RecomputeAllWorkStats(ctx, 0)
	require.NoError(t, err)
	assert.Len(t, repo.cafeStats, 5)

	// Error propagation in RecomputeAllWorkStats
	repo.failOnCafeID = "cafe-3"
	err = svc.RecomputeAllWorkStats(ctx, 0)
	require.Error(t, err)
}
