package errs_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
)

func TestRegistryCanonicalStatuses(t *testing.T) {
	t.Parallel()

	cases := []struct {
		code       errs.ErrorCode
		wantStatus int
	}{
		{errs.CodeUnauthorized, http.StatusUnauthorized},
		{errs.CodeForbidden, http.StatusForbidden},
		{errs.CodeForbiddenOrigin, http.StatusForbidden},
		{errs.CodeBetaNotAllowed, http.StatusForbidden},
		{errs.CodeInvalidRequest, http.StatusBadRequest},
		{errs.CodeCursorVersionExpired, http.StatusGone},
		{errs.CodeRateLimited, http.StatusTooManyRequests},
		{errs.CodeInternalError, http.StatusInternalServerError},
		{errs.CodeUpstreamError, http.StatusBadGateway},
		{errs.CodeDBUnavailable, http.StatusServiceUnavailable},
		{errs.CodeNotFound, http.StatusNotFound},
		{errs.CodeProfileNotFound, http.StatusNotFound},
		{errs.CodeHandleTaken, http.StatusConflict},
		{errs.CodeHandleChangeTooSoon, http.StatusUnprocessableEntity},
		{errs.CodeCafeExists, http.StatusConflict},
		{errs.CodeDuplicateCheckin, http.StatusConflict},
		{errs.CodeSelfLikeForbidden, http.StatusForbidden},
		{errs.CodeInvalidPhotos, http.StatusUnprocessableEntity},
		{errs.CodeInvalidMapsURL, http.StatusBadRequest},
		{errs.CodePOIService, http.StatusBadGateway},
		{errs.CodeImageServiceError, http.StatusBadGateway},
		{errs.CodeSizeExceeded, http.StatusRequestEntityTooLarge},
		{errs.CodeMapKitNotConfigured, http.StatusServiceUnavailable},
		{errs.CodeUnresolvable, http.StatusUnprocessableEntity},
	}

	for _, tc := range cases {
		t.Run(string(tc.code), func(t *testing.T) {
			t.Parallel()
			assert.True(t, errs.IsRegistered(tc.code))
			assert.Equal(t, tc.wantStatus, errs.DefaultStatus(tc.code))
		})
	}

	assert.False(t, errs.IsRegistered("nonexistent_code"))
	assert.Equal(t, http.StatusInternalServerError, errs.DefaultStatus("nonexistent_code"))
}

func TestSanitizePassthroughStatus(t *testing.T) {
	t.Parallel()

	cases := []struct {
		upstream int
		want     int
	}{
		{404, 404},
		{413, 413},
		{422, 422},
		{400, 502},
		{401, 502},
		{429, 502},
		{500, 502},
		{503, 502},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, errs.SanitizePassthroughStatus(tc.upstream))
	}
}

func TestAPIErrorHelpers(t *testing.T) {
	t.Parallel()

	base := errs.New(errs.CodeCafeExists, "cafe already exists")
	withDetails := base.WithDetails(map[string]any{"cafe_id": "abc"})

	assert.Nil(t, base.Details, "WithDetails must not mutate original")
	assert.Equal(t, "abc", withDetails.Details["cafe_id"])
	assert.Equal(t, "cafe_exists: cafe already exists", withDetails.Error())

	wrapped := fmt.Errorf("create failed: %w", withDetails)
	extracted := errs.APIErrorOf(wrapped)
	require.NotNil(t, extracted)
	assert.Equal(t, string(errs.CodeCafeExists), extracted.Code)
	assert.Nil(t, errs.APIErrorOf(errors.New("plain error")))
	assert.Nil(t, errs.APIErrorOf(nil))

	nf := errs.NewNotFoundError("cafe")
	assert.Equal(t, http.StatusNotFound, nf.HTTPStatus)
	assert.Equal(t, "cafe not found", nf.Message)
}
