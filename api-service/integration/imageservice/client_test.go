package imageservice_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/meta"
	"coffeemode-api/integration/imageservice"
)

func TestClient_UploadCompleteDelete(t *testing.T) {
	t.Parallel()

	var gotToken, gotReqID string
	var gotDeleteReq imageservice.DeleteRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("x-image-service-token")
		gotReqID = r.Header.Get("x-request-id")
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/v1/images/upload":
			_ = json.NewEncoder(w).Encode(imageservice.UploadResponse{
				ImageUUID:      "11111111-1111-1111-1111-111111111111",
				UploadURL:      "https://r2.example/put",
				UploadHeaders:  map[string]string{"Content-Type": "image/webp"},
				PublicURL:      "https://cdn.example/original/1.webp",
				ExpiresAt:      "2026-01-01T00:10:00Z",
				MaxUploadBytes: 10485760,
				Size:           2048,
			})
		case "/v1/images/complete":
			_ = json.NewEncoder(w).Encode(imageservice.CompleteResponse{
				ImageUUID: "11111111-1111-1111-1111-111111111111",
				Keys: imageservice.VariantURLs{
					Original:  "original/1.webp",
					Card:      "card/1.webp",
					Thumbnail: "thumbnail/1.webp",
				},
			})
		case "/v1/images/delete":
			_ = json.NewDecoder(r.Body).Decode(&gotDeleteReq)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"imageUuid":"11111111-1111-1111-1111-111111111111","deleted":[],"missing":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := imageservice.NewClient(srv.URL, "img-secret", srv.Client())
	ctx := meta.WithRequestID(context.Background(), "req-img-1")

	up, err := c.RequestUploadURL(ctx, 2048)
	require.NoError(t, err)
	assert.Equal(t, "11111111-1111-1111-1111-111111111111", up.ImageUUID)
	assert.Equal(t, "img-secret", gotToken)
	assert.Equal(t, "req-img-1", gotReqID)

	comp, err := c.GetProcessURLs(ctx, imageservice.CompleteRequest{
		ImageUUID:  "11111111-1111-1111-1111-111111111111",
		UserID:     "u-1",
		TargetType: "provision",
		TargetID:   "11111111-1111-1111-1111-111111111111",
	})
	require.NoError(t, err)
	assert.Equal(t, "original/1.webp", comp.Keys.Original)

	err = c.DeleteImageVariants(ctx, "11111111-1111-1111-1111-111111111111", true)
	require.NoError(t, err)
	assert.True(t, gotDeleteReq.KeepOriginal)
}

func TestClient_StatusClampingAndUnconfigured(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		upstreamStatus int
		wantStatus     int
		wantMsg        string
	}{
		{"404 passthrough", http.StatusNotFound, http.StatusNotFound, "Image not found"},
		{"413 passthrough", http.StatusRequestEntityTooLarge, http.StatusRequestEntityTooLarge, "Image rejected by the image service"},
		{"422 passthrough", http.StatusUnprocessableEntity, http.StatusUnprocessableEntity, "Image rejected by the image service"},
		{"429 clamped", http.StatusTooManyRequests, http.StatusBadGateway, "Image service unavailable"},
		{"503 clamped", http.StatusServiceUnavailable, http.StatusBadGateway, "Image service unavailable"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.upstreamStatus)
			}))
			defer srv.Close()

			c := imageservice.NewClient(srv.URL, "tok", srv.Client())
			_, err := c.RequestUploadURL(context.Background(), 1024)
			var imgErr *imageservice.Error
			require.True(t, errors.As(err, &imgErr))
			assert.Equal(t, tc.wantStatus, imgErr.Status)
			assert.Equal(t, tc.wantMsg, imgErr.Message)
		})
	}

	t.Run("unconfigured", func(t *testing.T) {
		t.Parallel()
		c := imageservice.NewClient("", "", nil)
		_, err := c.RequestUploadURL(context.Background(), 1024)
		assert.ErrorIs(t, err, imageservice.ErrNotConfigured)
	})
}
