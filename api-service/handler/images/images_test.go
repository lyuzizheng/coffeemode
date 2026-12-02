package images_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	handlerimages "coffeemode-api/handler/images"
	serviceimages "coffeemode-api/service/images"
	"coffeemode-api/util"
)

type fakeImagesService struct {
	uploadFn func(ctx context.Context, userID string, sizeBytes int64) (*dto.ImageUploadResponse, error)
}

func (f *fakeImagesService) RequestUpload(ctx context.Context, userID string, sizeBytes int64) (*dto.ImageUploadResponse, error) {
	return f.uploadFn(ctx, userID, sizeBytes)
}
func (f *fakeImagesService) ProvisionPhotos(_ context.Context, _ string, _ []string) (*serviceimages.ProvisionResult, error) {
	return nil, nil
}
func (f *fakeImagesService) AttachProvisionedPhotos(_ context.Context, _ string, _ []string, _, _ string) []serviceimages.AttachPhotoResult {
	return nil
}
func (f *fakeImagesService) DeleteUnreferencedPhotos(_ context.Context, _ []string) {}

func TestUploadHandler(t *testing.T) {
	t.Run("requires auth context", func(t *testing.T) {
		handlerimages.SetService(&fakeImagesService{})
		t.Cleanup(func() { handlerimages.SetService(nil) })

		c := app.NewContext(0)
		c.Request.SetBodyString(`{"size":1024}`)
		handlercore.WrapCustomHandler(handlerimages.Upload)(context.Background(), c)
		assert.Equal(t, http.StatusUnauthorized, c.Response.StatusCode())
	})

	t.Run("validates JSON body and size cap", func(t *testing.T) {
		handlerimages.SetService(&fakeImagesService{})
		t.Cleanup(func() { handlerimages.SetService(nil) })

		cases := []struct {
			name       string
			body       string
			wantStatus int
			wantCode   errs.ErrorCode
		}{
			{"invalid json", "{bad", http.StatusBadRequest, errs.CodeInvalidBody},
			{"missing size", `{}`, http.StatusBadRequest, errs.CodeInvalidRequest},
			{"non-integer size", `{"size":12.5}`, http.StatusBadRequest, errs.CodeInvalidRequest},
			{"oversized", `{"size":99999999}`, http.StatusRequestEntityTooLarge, errs.CodeSizeExceeded},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c := app.NewContext(0)
				util.CtxSetAuthContext(c, &util.AuthContext{UserID: "user-1"})
				c.Request.SetBodyString(tc.body)
				handlercore.WrapCustomHandler(handlerimages.Upload)(context.Background(), c)

				assert.Equal(t, tc.wantStatus, c.Response.StatusCode())
				respBody, err := util.UnmarshalToMap(c.Response.Body())
				require.NoError(t, err)
				assert.Equal(t, string(tc.wantCode), respBody["error"])
			})
		}
	})

	t.Run("returns 200 with upload payload", func(t *testing.T) {
		var gotUserID string
		var gotSize int64
		handlerimages.SetService(&fakeImagesService{
			uploadFn: func(_ context.Context, userID string, sizeBytes int64) (*dto.ImageUploadResponse, error) {
				gotUserID = userID
				gotSize = sizeBytes
				return &dto.ImageUploadResponse{
					ImageUUID:      "11111111-1111-1111-1111-111111111111",
					UploadURL:      "https://r2.example/put",
					UploadHeaders:  map[string]string{"Content-Type": "image/webp"},
					PublicURL:      "https://cdn.example/original/1.webp",
					ExpiresAt:      "2026-01-01T00:10:00Z",
					MaxUploadBytes: 10485760,
					Size:           sizeBytes,
				}, nil
			},
		})
		t.Cleanup(func() { handlerimages.SetService(nil) })

		c := app.NewContext(0)
		util.CtxSetAuthContext(c, &util.AuthContext{UserID: "user-1"})
		c.Request.SetBodyString(`{"size":4096}`)
		handlercore.WrapCustomHandler(handlerimages.Upload)(context.Background(), c)

		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		assert.Equal(t, "user-1", gotUserID)
		assert.Equal(t, int64(4096), gotSize)
		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, "11111111-1111-1111-1111-111111111111", body["imageUuid"])
	})
}
