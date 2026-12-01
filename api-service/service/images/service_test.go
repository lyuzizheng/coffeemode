package images_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/webp"

	"coffeemode-api/common/errs"
	dalimages "coffeemode-api/dal/images"
	"coffeemode-api/integration/imageservice"
	"coffeemode-api/service/images"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x * 255) / max(1, w)),
				G: uint8((y * 255) / max(1, h)),
				B: 180,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func TestProcessor_PNGToThreeWebPVariantsAndRestamp(t *testing.T) {
	t.Parallel()

	srcPNG := makeTestPNG(t, 800, 600)
	var (
		mu       sync.Mutex
		uploaded = map[string][]byte{}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/staging":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(srcPNG)
		case r.Method == http.MethodGet && r.URL.Path == "/published-original":
			mu.Lock()
			data := uploaded["/put-original"]
			mu.Unlock()
			_, _ = w.Write(data)
		case r.Method == http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			uploaded[r.URL.Path] = body
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	proc := images.NewProcessor(srv.Client(), srv.Client())
	urls := &imageservice.CompleteResponse{
		ImageUUID:   "11111111-1111-1111-1111-111111111111",
		Original:    imageservice.PresignedURL{URL: srv.URL + "/staging"},
		OriginalPut: imageservice.PresignedURL{URL: srv.URL + "/put-original"},
		Card:        imageservice.PresignedURL{URL: srv.URL + "/put-card"},
		Thumbnail:   imageservice.PresignedURL{URL: srv.URL + "/put-thumb"},
		PublicURLs: imageservice.VariantURLs{
			Original:  "https://cdn/original.webp",
			Card:      "https://cdn/card.webp",
			Thumbnail: "https://cdn/thumb.webp",
		},
	}

	processed, err := proc.ProcessImage(context.Background(), urls.ImageUUID, urls)
	require.NoError(t, err)
	assert.Equal(t, 800, processed.Width)
	assert.Equal(t, 600, processed.Height)

	// Verify all 3 uploaded objects are valid WebP with expected dimensions
	origCfg, err := webp.DecodeConfig(bytes.NewReader(uploaded["/put-original"]))
	require.NoError(t, err)
	assert.Equal(t, 800, origCfg.Width)
	assert.Equal(t, 600, origCfg.Height)

	cardCfg, err := webp.DecodeConfig(bytes.NewReader(uploaded["/put-card"]))
	require.NoError(t, err)
	assert.Equal(t, 400, cardCfg.Width)
	assert.Equal(t, 300, cardCfg.Height)

	thumbCfg, err := webp.DecodeConfig(bytes.NewReader(uploaded["/put-thumb"]))
	require.NoError(t, err)
	assert.Equal(t, 200, thumbCfg.Width)
	assert.Equal(t, 200, thumbCfg.Height)

	// Verify RestampOriginal copies exact published bytes
	err = proc.RestampOriginal(context.Background(), &imageservice.CompleteResponse{
		Original:    imageservice.PresignedURL{URL: srv.URL + "/published-original"},
		OriginalPut: imageservice.PresignedURL{URL: srv.URL + "/restamp-put"},
	})
	require.NoError(t, err)
	assert.Equal(t, uploaded["/put-original"], uploaded["/restamp-put"])
}

func TestProcessor_RejectsOversizedDownload(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "999999999")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	proc := images.NewProcessor(srv.Client(), srv.Client())
	_, err := proc.ProcessImage(context.Background(), "id-1", &imageservice.CompleteResponse{
		Original: imageservice.PresignedURL{URL: srv.URL + "/big"},
	})
	assert.ErrorIs(t, err, images.ErrDownloadCapExceeded)
}

type fakeImagesRepo struct {
	mu           sync.Mutex
	recorded     []string
	validIntents []string
	consumeOK    bool
	photoRefs    []string
	liveRefs     []string
}

func (f *fakeImagesRepo) WithTx(_ pgx.Tx) dalimages.Repository { return f }
func (f *fakeImagesRepo) RecordUploadIntent(_ context.Context, _, imageUUID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recorded = append(f.recorded, imageUUID)
	return nil
}
func (f *fakeImagesRepo) CheckUploadIntents(_ context.Context, _ string, _ []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.validIntents...), nil
}
func (f *fakeImagesRepo) ConsumeUploadIntents(_ context.Context, _ string, _ []string) (bool, error) {
	return f.consumeOK, nil
}
func (f *fakeImagesRepo) SelectPhotoReferences(_ context.Context, _ []string) ([]string, error) {
	return append([]string(nil), f.photoRefs...), nil
}
func (f *fakeImagesRepo) SelectLivePhotoReferences(_ context.Context, _ []string) ([]string, error) {
	return append([]string(nil), f.liveRefs...), nil
}

type fakeImageClient struct {
	mu         sync.Mutex
	uploadResp *imageservice.UploadResponse
	uploadErr  error
	processFn  func(req imageservice.CompleteRequest) (*imageservice.CompleteResponse, error)
	deletedIDs []string
}

func (f *fakeImageClient) RequestUploadURL(_ context.Context, _ int64) (*imageservice.UploadResponse, error) {
	return f.uploadResp, f.uploadErr
}
func (f *fakeImageClient) GetProcessURLs(_ context.Context, req imageservice.CompleteRequest) (*imageservice.CompleteResponse, error) {
	return f.processFn(req)
}
func (f *fakeImageClient) DeleteImageVariants(_ context.Context, imageUUID string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedIDs = append(f.deletedIDs, imageUUID)
	return nil
}

type fakeProcessor struct {
	processFn func(imageUUID string) (*images.ProcessedImage, error)
	restampFn func(urls *imageservice.CompleteResponse) error
}

func (f *fakeProcessor) ProcessImage(_ context.Context, imageUUID string, _ *imageservice.CompleteResponse) (*images.ProcessedImage, error) {
	return f.processFn(imageUUID)
}
func (f *fakeProcessor) RestampOriginal(_ context.Context, urls *imageservice.CompleteResponse) error {
	if f.restampFn != nil {
		return f.restampFn(urls)
	}
	return nil
}

func TestService_RequestUploadProvisionAttachDelete(t *testing.T) {
	t.Parallel()

	t.Run("RequestUpload validates size and records intent", func(t *testing.T) {
		repo := &fakeImagesRepo{}
		client := &fakeImageClient{
			uploadResp: &imageservice.UploadResponse{
				ImageUUID: "11111111-1111-1111-1111-111111111111",
				UploadURL: "https://r2/put",
				Size:      1024,
			},
		}
		svc := images.NewService(repo, client, nil)

		_, err := svc.RequestUpload(context.Background(), "u-1", images.MaxUploadBytes+1)
		assert.Equal(t, string(errs.CodeSizeExceeded), errs.APIErrorOf(err).Code)

		resp, err := svc.RequestUpload(context.Background(), "u-1", 1024)
		require.NoError(t, err)
		assert.Equal(t, "11111111-1111-1111-1111-111111111111", resp.ImageUUID)
		assert.Equal(t, []string{"11111111-1111-1111-1111-111111111111"}, repo.recorded)
	})

	t.Run("ProvisionPhotos fails fast on invalid intent", func(t *testing.T) {
		repo := &fakeImagesRepo{validIntents: []string{"p1"}}
		svc := images.NewService(repo, &fakeImageClient{}, nil)
		_, err := svc.ProvisionPhotos(context.Background(), "u-1", []string{"p1", "p2"})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeInvalidPhotos), apiErr.Code)
	})

	t.Run("ProvisionPhotos succeeds, consumes tx, compensates unreferenced only", func(t *testing.T) {
		repo := &fakeImagesRepo{
			validIntents: []string{"p1", "p2"},
			consumeOK:    true,
			photoRefs:    []string{"p1"},
		}
		client := &fakeImageClient{
			processFn: func(req imageservice.CompleteRequest) (*imageservice.CompleteResponse, error) {
				return &imageservice.CompleteResponse{
					ImageUUID: req.ImageUUID,
					Keys: imageservice.VariantURLs{
						Original:  "original/" + req.ImageUUID + ".webp",
						Card:      "card/" + req.ImageUUID + ".webp",
						Thumbnail: "thumbnail/" + req.ImageUUID + ".webp",
					},
				}, nil
			},
		}
		proc := &fakeProcessor{
			processFn: func(id string) (*images.ProcessedImage, error) {
				return &images.ProcessedImage{ImageUUID: id, Width: 1200, Height: 900}, nil
			},
		}

		svc := images.NewService(repo, client, proc)
		res, err := svc.ProvisionPhotos(context.Background(), "u-1", []string{"p1", "p2"})
		require.NoError(t, err)
		require.Len(t, res.Photos, 2)
		assert.Equal(t, "p1", res.Photos[0].ID)
		assert.Equal(t, "p2", res.Photos[1].ID)

		require.NoError(t, res.ConsumeTx(context.Background(), nil))

		// Simulate intents consumed (no longer live), p1 referenced in DB, p2 orphaned
		repo.validIntents = nil
		res.Compensate(context.Background())
		assert.Equal(t, []string{"p2"}, client.deletedIDs)
	})

	t.Run("AttachProvisionedPhotos and DeleteUnreferencedPhotos", func(t *testing.T) {
		repo := &fakeImagesRepo{liveRefs: []string{"live-1"}}
		client := &fakeImageClient{
			processFn: func(req imageservice.CompleteRequest) (*imageservice.CompleteResponse, error) {
				if req.ImageUUID == "bad-1" {
					return nil, &imageservice.Error{Message: "err", Status: 502}
				}
				return &imageservice.CompleteResponse{ImageUUID: req.ImageUUID}, nil
			},
		}
		svc := images.NewService(repo, client, &fakeProcessor{})

		attachRes := svc.AttachProvisionedPhotos(context.Background(), "u-1", []string{"ok-1", "bad-1"}, "checkin", "chk-1")
		require.Len(t, attachRes, 2)
		assert.True(t, attachRes[0].Attached)
		assert.False(t, attachRes[1].Attached)

		svc.DeleteUnreferencedPhotos(context.Background(), []string{"live-1", "orphan-1", "orphan-1"})
		assert.Equal(t, []string{"orphan-1"}, client.deletedIDs)
	})
}
