//go:build integration

package integration

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"

	"coffeemode-api/integration/poiservice"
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
	SearchErrorStatus       int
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
	s.SearchErrorStatus = 0
}

// SetSearchError configures GET /poi/search to fail with status (0 restores 200 OK).
func (s *POIStub) SetSearchError(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SearchErrorStatus = status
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
		errStatus := s.SearchErrorStatus
		results := s.SearchResults
		s.mu.Unlock()
		if errStatus != 0 {
			writeStubJSON(w, errStatus, map[string]string{"error": "poi_upstream_error"})
			return
		}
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

func writeStubJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	raw, err := util.MarshalToBytes(payload)
	if err != nil {
		return
	}
	_, _ = w.Write(raw)
}
