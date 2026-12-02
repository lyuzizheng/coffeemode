package onboarding

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	serviceprofile "coffeemode-api/service/profile"
)

type stubProfileSvc struct {
	serviceprofile.Service
	called     bool
	lastUserID string
	lastLat    float64
	lastLng    float64
	lastCityID *string
	err        error
}

func (s *stubProfileSvc) MarkOnboarded(_ context.Context, userID string, lat, lng float64, cityID *string) error {
	s.called = true
	s.lastUserID = userID
	s.lastLat = lat
	s.lastLng = lng
	s.lastCityID = cityID
	return s.err
}

func TestLocate(t *testing.T) {
	t.Parallel()
	uid := "11111111-1111-4111-8111-111111111111"

	t.Run("launch city in coverage persists for signed-in user", func(t *testing.T) {
		t.Parallel()
		prof := &stubProfileSvc{}
		svc := NewService(prof)
		resp, err := svc.Locate(context.Background(), uid, 1.3521, 103.8198)
		require.NoError(t, err)
		assert.True(t, resp.InCoverage)
		require.NotNil(t, resp.City)
		assert.Equal(t, "singapore", resp.City.ID)
		assert.False(t, resp.City.Runtime)
		assert.True(t, prof.called)
		assert.Equal(t, uid, prof.lastUserID)
		assert.InDelta(t, 1.3521, prof.lastLat, 1e-6)
		assert.InDelta(t, 103.8198, prof.lastLng, 1e-6)
		require.NotNil(t, prof.lastCityID)
		assert.Equal(t, "singapore", *prof.lastCityID)
	})

	t.Run("runtime city out of coverage for anonymous caller skips DB", func(t *testing.T) {
		t.Parallel()
		prof := &stubProfileSvc{}
		svc := NewService(prof)
		resp, err := svc.Locate(context.Background(), "", 38.7223, -9.1393)
		require.NoError(t, err)
		assert.False(t, resp.InCoverage)
		require.NotNil(t, resp.City)
		assert.Equal(t, "rt-europe-lisbon", resp.City.ID)
		assert.True(t, resp.City.Runtime)
		assert.False(t, prof.called)
	})

	t.Run("ocean coordinates return city nil", func(t *testing.T) {
		t.Parallel()
		prof := &stubProfileSvc{}
		svc := NewService(prof)
		resp, err := svc.Locate(context.Background(), uid, 0, 0)
		require.NoError(t, err)
		assert.False(t, resp.InCoverage)
		assert.Nil(t, resp.City)
		assert.True(t, prof.called)
		assert.Nil(t, prof.lastCityID)
	})

	t.Run("invalid coordinates return 400 invalid_location", func(t *testing.T) {
		t.Parallel()
		svc := NewService(&stubProfileSvc{})
		_, err := svc.Locate(context.Background(), uid, 95, 10)
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeInvalidLocation), apiErr.Code)
	})
}
