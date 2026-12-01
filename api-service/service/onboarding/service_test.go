package onboarding

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	dalprofile "coffeemode-api/dal/profile"
	"coffeemode-api/dto"
	serviceprofile "coffeemode-api/service/profile"
)

type stubProfileSvc struct {
	serviceprofile.Service
	called     bool
	lastFields dalprofile.UpdateFields
	err        error
}

func (s *stubProfileSvc) UpdateRaw(_ context.Context, _ string, fields dalprofile.UpdateFields) (*dto.UserProfile, error) {
	s.called = true
	s.lastFields = fields
	if s.err != nil {
		return nil, s.err
	}
	return &dto.UserProfile{ID: "11111111-1111-4111-8111-111111111111"}, nil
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
		require.NotNil(t, prof.lastFields.Onboarded)
		assert.True(t, *prof.lastFields.Onboarded)
		require.NotNil(t, prof.lastFields.CurrentCity)
		assert.Equal(t, "singapore", *prof.lastFields.CurrentCity)
		assert.True(t, prof.lastFields.CurrentCityNameSet)
		assert.Nil(t, prof.lastFields.CurrentCityName)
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
		assert.Nil(t, prof.lastFields.CurrentCity)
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
