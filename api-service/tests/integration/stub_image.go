//go:build integration

package integration

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"coffeemode-api/integration/imageservice"
	"coffeemode-api/util"
)

// ImageStub is an in-memory HTTP stand-in for CoffeeMode's image-service Worker.
type ImageStub struct {
	server *httptest.Server
	token  string

	mu                   sync.Mutex
	UploadCalls          int
	DeletedUUIDs         []string
	NextImageUUID        string
	FailCompleteForUUIDs map[string]bool
	OnComplete           func(imageUUID string)
}

// NewImageStub starts a local httptest.Server emulating image-service.
func NewImageStub(token string) *ImageStub {
	s := &ImageStub{
		token:                token,
		FailCompleteForUUIDs: make(map[string]bool),
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	return s
}

// URL returns the stub server's base URL.
func (s *ImageStub) URL() string { return s.server.URL }

// Close shuts down the stub server.
func (s *ImageStub) Close() { s.server.Close() }

// Reset clears stub counters and overrides.
func (s *ImageStub) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.UploadCalls = 0
	s.DeletedUUIDs = nil
	s.NextImageUUID = ""
	s.FailCompleteForUUIDs = make(map[string]bool)
	s.OnComplete = nil
}

// SetOnComplete registers an optional callback invoked on /v1/images/complete.
func (s *ImageStub) SetOnComplete(fn func(imageUUID string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.OnComplete = fn
}

// SetFailCompleteUUID configures /v1/images/complete to fail with 502 for imageUUID.
func (s *ImageStub) SetFailCompleteUUID(imageUUID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.FailCompleteForUUIDs[imageUUID] = true
}

// GetDeletedUUIDs returns a copy of image UUIDs sent to /v1/images/delete.
func (s *ImageStub) GetDeletedUUIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.DeletedUUIDs))
	copy(out, s.DeletedUUIDs)
	return out
}

func (s *ImageStub) serveHTTP(w http.ResponseWriter, r *http.Request) {
	// Presigned R2 object GET/PUT endpoints do not carry x-image-service-token.
	if strings.HasPrefix(r.URL.Path, "/r2/") {
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "image/png")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(tinyTestPNG())
		case http.MethodPut:
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	if s.token != "" && r.Header.Get("x-image-service-token") != s.token {
		writeStubJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/images/upload":
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Size int64 `json:"size"`
		}
		_ = util.Unmarshal(raw, &req)

		s.mu.Lock()
		s.UploadCalls++
		imgID := s.NextImageUUID
		if imgID == "" {
			imgID = uuid.NewString()
		}
		s.mu.Unlock()

		writeStubJSON(w, http.StatusOK, imageservice.UploadResponse{
			ImageUUID:      imgID,
			UploadURL:      s.server.URL + "/put/" + imgID,
			UploadHeaders:  map[string]string{"Content-Type": "image/jpeg"},
			PublicURL:      "https://images.cafemood.co/images/" + imgID + "/original",
			ExpiresAt:      time.Now().UTC().Add(15 * time.Minute).Format(time.RFC3339),
			MaxUploadBytes: 10 * 1024 * 1024,
			Size:           req.Size,
		})

	case r.Method == http.MethodPost && r.URL.Path == "/v1/images/complete":
		raw, _ := io.ReadAll(r.Body)
		var req imageservice.CompleteRequest
		_ = util.Unmarshal(raw, &req)
		s.mu.Lock()
		shouldFail := s.FailCompleteForUUIDs[req.ImageUUID]
		hook := s.OnComplete
		s.mu.Unlock()
		if hook != nil {
			hook(req.ImageUUID)
		}
		if shouldFail {
			writeStubJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream_complete_failed"})
			return
		}
		base := s.server.URL + "/r2/" + req.ImageUUID
		writeStubJSON(w, http.StatusOK, imageservice.CompleteResponse{
			ImageUUID:   req.ImageUUID,
			Original:    imageservice.PresignedURL{URL: base + "/original", Headers: map[string]string{}},
			OriginalPut: imageservice.PresignedURL{URL: base + "/original", Headers: map[string]string{}},
			Card:        imageservice.PresignedURL{URL: base + "/card", Headers: map[string]string{}},
			Thumbnail:   imageservice.PresignedURL{URL: base + "/thumb", Headers: map[string]string{}},
			PublicURLs: imageservice.VariantURLs{
				Original:  "https://images.cafemood.co/images/" + req.ImageUUID + "/original",
				Card:      "https://images.cafemood.co/images/" + req.ImageUUID + "/card",
				Thumbnail: "https://images.cafemood.co/images/" + req.ImageUUID + "/thumb",
			},
			Keys: imageservice.VariantURLs{
				Original:  "images/" + req.ImageUUID + "/original",
				Card:      "images/" + req.ImageUUID + "/card",
				Thumbnail: "images/" + req.ImageUUID + "/thumb",
			},
		})

	case r.Method == http.MethodPost && r.URL.Path == "/v1/images/delete":
		raw, _ := io.ReadAll(r.Body)
		var req imageservice.DeleteRequest
		_ = util.Unmarshal(raw, &req)
		s.mu.Lock()
		if req.ImageUUID != "" {
			s.DeletedUUIDs = append(s.DeletedUUIDs, req.ImageUUID)
		}
		s.mu.Unlock()
		writeStubJSON(w, http.StatusOK, map[string]bool{"ok": true})

	default:
		writeStubJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
	}
}

func tinyTestPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 120, G: 80, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
