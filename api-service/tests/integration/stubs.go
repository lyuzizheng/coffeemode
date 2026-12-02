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
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"coffeemode-api/integration/imageservice"
	"coffeemode-api/integration/poiservice"
	"coffeemode-api/integration/turnstile"
	"coffeemode-api/util"
)

// POIStub is an in-memory HTTP stand-in for CoffeeMode's poi-service Worker.
type POIStub struct {
	server *httptest.Server
	token  string

	mu                      sync.Mutex
	SearchResults           []poiservice.POISearchHit
	AutocompletePredictions []poiservice.PlacePrediction
	POIsByID                map[string]poiservice.POI
	ResolvePOI              *poiservice.POI
	ExternalStored          []poiservice.POI
	SearchCallCount         int
	LastSearchQuery         url.Values
}

// NewPOIStub starts a local httptest.Server emulating poi-service.
func NewPOIStub(token string) *POIStub {
	s := &POIStub{
		token:    token,
		POIsByID: make(map[string]poiservice.POI),
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	return s
}

// URL returns the stub server's base URL.
func (s *POIStub) URL() string { return s.server.URL }

// Close shuts down the stub server.
func (s *POIStub) Close() { s.server.Close() }

// Reset clears stub fixtures and call counters.
func (s *POIStub) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SearchResults = nil
	s.AutocompletePredictions = nil
	s.POIsByID = make(map[string]poiservice.POI)
	s.ResolvePOI = nil
	s.ExternalStored = nil
	s.SearchCallCount = 0
	s.LastSearchQuery = nil
}

// SetPOI registers a POI returned by GET /poi/{place_id}.
func (s *POIStub) SetPOI(poi poiservice.POI) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.POIsByID[poi.PlaceID] = poi
}

// SetSearchResults configures GET /poi/search hits.
func (s *POIStub) SetSearchResults(hits []poiservice.POISearchHit) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SearchResults = hits
}

// SetAutocompletePredictions configures GET /poi/autocomplete predictions.
func (s *POIStub) SetAutocompletePredictions(preds []poiservice.PlacePrediction) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.AutocompletePredictions = preds
}

// SetResolvePOI configures POST /poi/resolve response.
func (s *POIStub) SetResolvePOI(poi *poiservice.POI) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ResolvePOI = poi
}

// GetSearchCallCount returns the number of GET /poi/search requests received.
func (s *POIStub) GetSearchCallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.SearchCallCount
}

// GetExternalStored returns a copy of POIs sent to POST /poi/external.
func (s *POIStub) GetExternalStored() []poiservice.POI {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]poiservice.POI, len(s.ExternalStored))
	copy(out, s.ExternalStored)
	return out
}

func (s *POIStub) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if s.token != "" && r.Header.Get("x-poi-service-token") != s.token {
		writeStubJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/poi/search":
		s.mu.Lock()
		s.SearchCallCount++
		s.LastSearchQuery = r.URL.Query()
		results := s.SearchResults
		s.mu.Unlock()
		if results == nil {
			results = []poiservice.POISearchHit{}
		}
		writeStubJSON(w, http.StatusOK, poiservice.POISearchResponse{Results: results})

	case r.Method == http.MethodGet && r.URL.Path == "/poi/autocomplete":
		s.mu.Lock()
		preds := s.AutocompletePredictions
		s.mu.Unlock()
		if preds == nil {
			preds = []poiservice.PlacePrediction{}
		}
		writeStubJSON(w, http.StatusOK, poiservice.AutocompleteResponse{Predictions: preds})

	case r.Method == http.MethodPost && r.URL.Path == "/poi/external":
		raw, _ := io.ReadAll(r.Body)
		var payload struct {
			POIs []poiservice.POI `json:"pois"`
		}
		if err := util.Unmarshal(raw, &payload); err != nil {
			writeStubJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
			return
		}
		s.mu.Lock()
		s.ExternalStored = append(s.ExternalStored, payload.POIs...)
		for _, p := range payload.POIs {
			s.POIsByID[p.PlaceID] = p
		}
		s.mu.Unlock()
		writeStubJSON(w, http.StatusOK, poiservice.StoreExternalResponse{Stored: len(payload.POIs)})

	case r.Method == http.MethodPost && r.URL.Path == "/poi/resolve":
		s.mu.Lock()
		poi := s.ResolvePOI
		s.mu.Unlock()
		if poi == nil {
			writeStubJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "unresolved"})
			return
		}
		writeStubJSON(w, http.StatusOK, poi)

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/poi/"):
		placeID, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/poi/"))
		s.mu.Lock()
		poi, ok := s.POIsByID[placeID]
		s.mu.Unlock()
		if !ok {
			writeStubJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		writeStubJSON(w, http.StatusOK, poi)

	default:
		writeStubJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
	}
}

// ImageStub is an in-memory HTTP stand-in for CoffeeMode's image-service Worker.
type ImageStub struct {
	server *httptest.Server
	token  string

	mu            sync.Mutex
	UploadCalls   int
	DeletedUUIDs  []string
	NextImageUUID string
}

// NewImageStub starts a local httptest.Server emulating image-service.
func NewImageStub(token string) *ImageStub {
	s := &ImageStub{token: token}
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

// TurnstileStub is an in-memory HTTP stand-in for Cloudflare Turnstile siteverify.
type TurnstileStub struct {
	server *httptest.Server

	mu         sync.Mutex
	Allow      bool
	Action     string
	Hostname   string
	StatusCode int
	Calls      int
	LastToken  string
}

// NewTurnstileStub starts a local httptest.Server emulating Turnstile siteverify.
func NewTurnstileStub() *TurnstileStub {
	s := &TurnstileStub{
		Allow:      true,
		Action:     turnstile.ActionPlacesResolve,
		Hostname:   "127.0.0.1",
		StatusCode: http.StatusOK,
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	return s
}

// URL returns the stub server's URL.
func (s *TurnstileStub) URL() string { return s.server.URL }

// Close shuts down the stub server.
func (s *TurnstileStub) Close() { s.server.Close() }

// Configure updates stub response behavior.
func (s *TurnstileStub) Configure(allow bool, action, hostname string, statusCode int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Allow = allow
	if action != "" {
		s.Action = action
	}
	if hostname != "" {
		s.Hostname = hostname
	}
	if statusCode == 0 {
		statusCode = http.StatusOK
	}
	s.StatusCode = statusCode
}

// Reset restores default allow behavior and clears counters.
func (s *TurnstileStub) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Allow = true
	s.Action = turnstile.ActionPlacesResolve
	s.Hostname = "127.0.0.1"
	s.StatusCode = http.StatusOK
	s.Calls = 0
	s.LastToken = ""
}

func (s *TurnstileStub) serveHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	s.mu.Lock()
	s.Calls++
	s.LastToken = r.FormValue("response")
	allow := s.Allow
	action := s.Action
	hostname := s.Hostname
	statusCode := s.StatusCode
	s.mu.Unlock()

	if statusCode != http.StatusOK {
		w.WriteHeader(statusCode)
		return
	}
	writeStubJSON(w, http.StatusOK, map[string]any{
		"success":  allow,
		"action":   action,
		"hostname": hostname,
	})
}

func writeStubJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	raw, err := util.MarshalToBytes(payload)
	if err != nil {
		return
	}
	_, _ = w.Write(raw)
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
