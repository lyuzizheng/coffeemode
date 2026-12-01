package navigations

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	dalnav "coffeemode-api/dal/navigations"
)

const (
	testUserID = "11111111-1111-4111-8111-111111111111"
	testCafeID = "22222222-2222-4222-8222-222222222222"
	testNavID  = "33333333-3333-4333-8333-333333333333"
)

type mockNavRepo struct {
	recordRow     *dalnav.RecordedRow
	recordFound   bool
	recordErr     error
	promptRow     *dalnav.PromptRow
	promptFound   bool
	promptCalls   int
	resolveCount  int64
	deferCount    int64
	storedOutcome *string
	storedFound   bool
}

func (m *mockNavRepo) RecordNavigation(_ context.Context, _, _ string) (*dalnav.RecordedRow, bool, error) {
	return m.recordRow, m.recordFound, m.recordErr
}

func (m *mockNavRepo) NextNavigationPrompt(_ context.Context, _ string, _ dalnav.PromptParams) (*dalnav.PromptRow, bool, error) {
	m.promptCalls++
	return m.promptRow, m.promptFound, nil
}

func (m *mockNavRepo) ResolveNavigationStack(_ context.Context, _, _, _ string) (int64, error) {
	return m.resolveCount, nil
}

func (m *mockNavRepo) DeferNavigationStack(_ context.Context, _, _ string, _ int) (int64, error) {
	return m.deferCount, nil
}

func (m *mockNavRepo) GetNavigationOutcome(_ context.Context, _, _ string) (*string, bool, error) {
	return m.storedOutcome, m.storedFound, nil
}

func TestRecordNavigation(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

	t.Run("success", func(t *testing.T) {
		t.Parallel()
		repo := &mockNavRepo{
			recordRow:   &dalnav.RecordedRow{ID: testNavID, Resolved: false, CreatedAt: now},
			recordFound: true,
		}
		svc := NewService(repo)
		resp, err := svc.Record(context.Background(), testUserID, testCafeID)
		require.NoError(t, err)
		assert.Equal(t, testNavID, resp.ID)
		assert.False(t, resp.Resolved)
	})

	t.Run("cafe not found returns 404", func(t *testing.T) {
		t.Parallel()
		svc := NewService(&mockNavRepo{recordFound: false})
		_, err := svc.Record(context.Background(), testUserID, testCafeID)
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeNotFound), apiErr.Code)
	})

	t.Run("invalid cafe UUID returns 400", func(t *testing.T) {
		t.Parallel()
		svc := NewService(&mockNavRepo{})
		_, err := svc.Record(context.Background(), testUserID, "not-a-uuid")
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeInvalidRequest), apiErr.Code)
	})
}

func TestNextPrompt(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	cover := "https://cdn.example.com/card.webp"

	t.Run("guest skips DB", func(t *testing.T) {
		t.Parallel()
		repo := &mockNavRepo{}
		svc := NewService(repo)
		resp, err := svc.NextPrompt(context.Background(), "")
		require.NoError(t, err)
		assert.Nil(t, resp.Prompt)
		assert.Equal(t, 0, repo.promptCalls)
	})

	t.Run("signed-in gets prompt", func(t *testing.T) {
		t.Parallel()
		repo := &mockNavRepo{
			promptFound: true,
			promptRow: &dalnav.PromptRow{
				ID:        testNavID,
				CreatedAt: now,
				CafeID:    testCafeID,
				CafeName:  "Nylon Coffee",
				CafeCover: &cover,
			},
		}
		svc := NewService(repo)
		resp, err := svc.NextPrompt(context.Background(), testUserID)
		require.NoError(t, err)
		require.NotNil(t, resp.Prompt)
		assert.Equal(t, "Nylon Coffee", resp.Prompt.Cafe.Name)
		assert.Equal(t, 1, repo.promptCalls)
	})
}

func TestResolveNavigation(t *testing.T) {
	t.Parallel()
	auto := "auto"

	cases := []struct {
		name        string
		navID       string
		outcome     string
		repo        *mockNavRepo
		wantOutcome string
		wantErrCode errs.ErrorCode
	}{
		{
			name:        "visited resolves stack",
			navID:       testNavID,
			outcome:     OutcomeVisited,
			repo:        &mockNavRepo{resolveCount: 2},
			wantOutcome: OutcomeVisited,
		},
		{
			name:        "not_yet defers stack",
			navID:       testNavID,
			outcome:     OutcomeNotYet,
			repo:        &mockNavRepo{deferCount: 1},
			wantOutcome: OutcomeNotYet,
		},
		{
			name:        "idempotent re-answer preserves stored auto outcome",
			navID:       testNavID,
			outcome:     OutcomeWontGo,
			repo:        &mockNavRepo{resolveCount: 0, storedFound: true, storedOutcome: &auto},
			wantOutcome: "auto",
		},
		{
			name:        "missing navigation returns 404",
			navID:       testNavID,
			outcome:     OutcomeVisited,
			repo:        &mockNavRepo{resolveCount: 0, storedFound: false},
			wantErrCode: errs.CodeNotFound,
		},
		{
			name:        "invalid outcome returns 400",
			navID:       testNavID,
			outcome:     "maybe",
			repo:        &mockNavRepo{},
			wantErrCode: errs.CodeInvalidRequest,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc := NewService(tc.repo)
			resp, err := svc.Resolve(context.Background(), testUserID, tc.navID, tc.outcome)
			if tc.wantErrCode != "" {
				apiErr := errs.APIErrorOf(err)
				require.NotNil(t, apiErr)
				assert.Equal(t, string(tc.wantErrCode), apiErr.Code)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantOutcome, resp.Outcome)
		})
	}
}
