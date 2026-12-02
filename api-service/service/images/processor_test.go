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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/webp"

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

	// Verify all 3 uploaded objects are valid WebP with expected dimensions.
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

	// Verify RestampOriginal copies exact published bytes.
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
