//go:build integration

package integration

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"coffeemode-api/dto"
	"coffeemode-api/integration/poiservice"
	"coffeemode-api/integration/turnstile"
)

func TestS6_PlacesAndImages(t *testing.T) {
	h, err := NewHarness()
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	t.Cleanup(h.Close)

	ctx := t.Context()
	if err := h.MustTruncateAll(ctx); err != nil {
		t.Fatalf("MustTruncateAll: %v", err)
	}

	user, err := h.SeedUserSession(ctx, "places@example.com", "Places User", true)
	if err != nil {
		t.Fatalf("SeedUserSession: %v", err)
	}

	addr := "123 Omotesando, Tokyo"
	samplePOI := poiservice.POI{
		PlaceID: "ChIJ_omotesando_1",
		Source:  "google",
		Name:    "Omotesando Koffee",
		Lat:     35.6652,
		Lng:     139.7121,
		Address: &addr,
		Types:   []string{"cafe"},
	}
	h.POIStub.SetPOI(samplePOI)
	h.POIStub.SetSearchResults([]poiservice.POISearchHit{{POI: samplePOI}})
	h.POIStub.SetAutocompletePredictions([]poiservice.PlacePrediction{
		{
			PlaceID: samplePOI.PlaceID,
			Source:  "google",
			Name:    samplePOI.Name,
			Address: &addr,
			Types:   []string{"cafe"},
		},
	})
	h.POIStub.SetResolvePOI(&samplePOI)

	// 1. GET /api/places/search (happy path + missing q&coords / bad coords -> 400)
	missQResp, missQRaw := h.DoJSON(t, http.MethodGet, "/api/places/search", nil, nil)
	RequireErrorEnvelope(t, missQResp, missQRaw, http.StatusBadRequest, "invalid_request")

	badCoordResp, badCoordRaw := h.DoJSON(t, http.MethodGet, "/api/places/search?q=Omotesando&lat=999&lng=139.7121", nil, nil)
	RequireErrorEnvelope(t, badCoordResp, badCoordRaw, http.StatusBadRequest, "invalid_request")

	srResp, srRaw := h.DoJSON(t, http.MethodGet, "/api/places/search?q=Omotesando&lat=35.6652&lng=139.7121", nil, nil)
	RequireStatus(t, srResp, srRaw, http.StatusOK)
	var srOut dto.POISearchResponse
	DecodeJSON(t, srRaw, &srOut)
	if len(srOut.Results) != 1 || srOut.Results[0].PlaceID != samplePOI.PlaceID {
		t.Fatalf("GET /api/places/search: unexpected %+v", srOut)
	}

	// 2. GET /api/places/autocomplete (unauth -> 401, missing session -> 400, happy path -> 200)
	acUnauthResp, acUnauthRaw := h.DoJSON(t, http.MethodGet, "/api/places/autocomplete?q=Omotesando&session="+uuid.NewString(), nil, nil)
	RequireErrorEnvelope(t, acUnauthResp, acUnauthRaw, http.StatusUnauthorized, "unauthorized")

	acNoSessResp, acNoSessRaw := h.DoWithCookie(
		t,
		http.MethodGet,
		"/api/places/autocomplete?q=Omotesando&lat=35.6652&lng=139.7121",
		user.CookieHeader,
		nil,
		nil,
	)
	RequireErrorEnvelope(t, acNoSessResp, acNoSessRaw, http.StatusBadRequest, "invalid_request")

	acResp, acRaw := h.DoWithCookie(
		t,
		http.MethodGet,
		"/api/places/autocomplete?q=Omotesando&session="+uuid.NewString()+"&lat=35.6652&lng=139.7121",
		user.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, acResp, acRaw, http.StatusOK)
	var acOut dto.AutocompleteResponse
	DecodeJSON(t, acRaw, &acOut)
	if len(acOut.Predictions) != 1 || acOut.Predictions[0].PlaceID != samplePOI.PlaceID {
		t.Fatalf("GET /api/places/autocomplete: unexpected %+v", acOut)
	}

	// 3. GET /api/places/details
	dtResp, dtRaw := h.DoWithCookie(
		t,
		http.MethodGet,
		"/api/places/details?place_id="+samplePOI.PlaceID,
		user.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, dtResp, dtRaw, http.StatusOK)
	var dtOut dto.POI
	DecodeJSON(t, dtRaw, &dtOut)
	if dtOut.PlaceID != samplePOI.PlaceID || dtOut.Name != samplePOI.Name {
		t.Fatalf("GET /api/places/details: unexpected %+v", dtOut)
	}

	// 4. POST /api/places/external (empty batch -> 400, oversized batch >50 -> 400, happy path -> 200)
	emptyExtResp, emptyExtRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/places/external",
		user.CookieHeader,
		map[string]any{"pois": []map[string]any{}},
		nil,
	)
	RequireErrorEnvelope(t, emptyExtResp, emptyExtRaw, http.StatusBadRequest, "invalid_request")

	oversizedPOIs := make([]map[string]any, 51)
	for i := range oversizedPOIs {
		oversizedPOIs[i] = map[string]any{
			"place_id": "apple_poi_bulk_" + uuid.NewString(),
			"source":   "apple",
			"name":     "Bulk Cafe",
			"lat":      35.67,
			"lng":      139.70,
		}
	}
	overExtResp, overExtRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/places/external",
		user.CookieHeader,
		map[string]any{"pois": oversizedPOIs},
		nil,
	)
	RequireErrorEnvelope(t, overExtResp, overExtRaw, http.StatusBadRequest, "invalid_request")

	extResp, extRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/places/external",
		user.CookieHeader,
		map[string]any{
			"pois": []map[string]any{
				{
					"place_id": "apple_poi_42",
					"source":   "apple",
					"name":     "Harajuku Drip",
					"lat":      35.6702,
					"lng":      139.7027,
					"address":  "Harajuku, Tokyo",
					"types":    []string{"cafe"},
				},
			},
		},
		nil,
	)
	RequireStatus(t, extResp, extRaw, http.StatusOK)
	var extOut dto.StoreExternalResponse
	DecodeJSON(t, extRaw, &extOut)
	if extOut.Stored != 1 {
		t.Fatalf("POST /api/places/external: want stored=1, got %+v", extOut)
	}

	// 5. POST /api/places/resolve -> Turnstile fail-closed + maps URL host allowlist + happy path.
	// 5a. Missing Turnstile token -> 403 bot_verification_failed
	missingTokResp, missingTokRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/places/resolve",
		user.CookieHeader,
		map[string]any{
			"maps_share_url": "https://maps.app.goo.gl/abc123",
		},
		nil,
	)
	RequireStatus(t, missingTokResp, missingTokRaw, http.StatusForbidden)
	if errCode := DecodeMap(t, missingTokRaw)["error"]; errCode != "bot_verification_failed" {
		t.Fatalf("missing turnstile token: want bot_verification_failed, got %v", errCode)
	}

	// 5b. Rejected Turnstile token -> 403 bot_verification_failed
	h.TurnstileStub.Configure(false, turnstile.ActionPlacesResolve, "127.0.0.1", http.StatusOK)
	rejResp, rejRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/places/resolve",
		user.CookieHeader,
		map[string]any{
			"maps_share_url":        "https://maps.app.goo.gl/abc123",
			"cf-turnstile-response": "bad-token",
		},
		nil,
	)
	RequireStatus(t, rejResp, rejRaw, http.StatusForbidden)
	if errCode := DecodeMap(t, rejRaw)["error"]; errCode != "bot_verification_failed" {
		t.Fatalf("rejected turnstile token: want bot_verification_failed, got %v", errCode)
	}

	// 5c. Disallowed host -> 400 invalid_maps_url (even with valid Turnstile)
	h.TurnstileStub.Configure(true, turnstile.ActionPlacesResolve, "127.0.0.1", http.StatusOK)
	badHostResp, badHostRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/places/resolve",
		user.CookieHeader,
		map[string]any{
			"maps_share_url":        "https://evil.example.com/maps",
			"cf-turnstile-response": "valid-token",
		},
		nil,
	)
	RequireStatus(t, badHostResp, badHostRaw, http.StatusBadRequest)
	if errCode := DecodeMap(t, badHostRaw)["error"]; errCode != "invalid_maps_url" {
		t.Fatalf("disallowed host: want invalid_maps_url, got %v", errCode)
	}

	// 5d. Valid Turnstile + allowlisted Google Maps share URL -> 200 POI
	okResolveResp, okResolveRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/places/resolve",
		user.CookieHeader,
		map[string]any{
			"maps_share_url":        "https://maps.app.goo.gl/abc123",
			"cf-turnstile-response": "valid-token",
		},
		nil,
	)
	RequireStatus(t, okResolveResp, okResolveRaw, http.StatusOK)
	var resolvedPOI dto.POI
	DecodeJSON(t, okResolveRaw, &resolvedPOI)
	if resolvedPOI.PlaceID != samplePOI.PlaceID {
		t.Fatalf("POST /api/places/resolve: want %s, got %+v", samplePOI.PlaceID, resolvedPOI)
	}

	// 6. POST /api/images/upload -> negative size (400), oversized size (413), presign + image_upload_intents row persisted!
	negSizeResp, negSizeRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/images/upload",
		user.CookieHeader,
		map[string]any{"size": -5},
		nil,
	)
	RequireErrorEnvelope(t, negSizeResp, negSizeRaw, http.StatusBadRequest, "invalid_request")

	bigSizeResp, bigSizeRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/images/upload",
		user.CookieHeader,
		map[string]any{"size": 10*1024*1024 + 1},
		nil,
	)
	RequireErrorEnvelope(t, bigSizeResp, bigSizeRaw, http.StatusRequestEntityTooLarge, "size_exceeded")

	upResp, upRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/images/upload",
		user.CookieHeader,
		map[string]any{"size": 123456},
		nil,
	)
	RequireStatus(t, upResp, upRaw, http.StatusOK)
	var upOut dto.ImageUploadResponse
	DecodeJSON(t, upRaw, &upOut)
	if upOut.ImageUUID == "" || upOut.UploadURL == "" {
		t.Fatalf("POST /api/images/upload: unexpected payload %+v", upOut)
	}

	var intentUserID string
	if err := h.DB.QueryRowContext(
		ctx,
		`SELECT user_id::text FROM image_upload_intents WHERE image_uuid = $1`,
		upOut.ImageUUID,
	).Scan(&intentUserID); err != nil {
		t.Fatalf("query image_upload_intents for %s: %v", upOut.ImageUUID, err)
	}
	if intentUserID != user.UserID {
		t.Fatalf("image_upload_intents.user_id: want %s, got %s", user.UserID, intentUserID)
	}
}
