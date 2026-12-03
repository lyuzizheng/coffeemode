//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"coffeemode-api/dto"
	"coffeemode-api/integration/poiservice"
)

func TestS4_SearchAndNavigations(t *testing.T) {
	h, err := NewHarness()
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	t.Cleanup(h.Close)

	ctx := t.Context()
	if err := h.MustTruncateAll(ctx); err != nil {
		t.Fatalf("MustTruncateAll: %v", err)
	}

	user, err := h.SeedUserSession(ctx, "searcher@example.com", "Searcher", true)
	if err != nil {
		t.Fatalf("SeedUserSession: %v", err)
	}

	// Create a cafe with 24/7 opening hours so open_now=true always matches via cafe_is_open_at SQL function.
	photo1 := h.UploadTestPhoto(t, user.CookieHeader)
	allDay := map[string]any{"open": "00:00", "close": "23:59"}
	cafeResp, cafeRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/cafes",
		user.CookieHeader,
		map[string]any{
			"name":    "Aoyama Espresso Studio",
			"lat":     35.6654,
			"lng":     139.7125,
			"address": "3-1-1 Minami-Aoyama, Tokyo",
			"city":    "Tokyo",
			"opening_hours": map[string]any{
				"mon": allDay,
				"tue": allDay,
				"wed": allDay,
				"thu": allDay,
				"fri": allDay,
				"sat": allDay,
				"sun": allDay,
			},
			"checkin": map[string]any{
				"scores":    map[string]any{"wifi": 95, "outlets": 90, "seats": 80, "coffee": 85, "overall": 90},
				"max_stay":  "unlimited",
				"note":      "Open late for deep work",
				"photo_ids": []string{photo1},
			},
		},
		nil,
	)
	RequireStatus(t, cafeResp, cafeRaw, http.StatusCreated)
	var createdCafe dto.CreateCafeResponse
	DecodeJSON(t, cafeRaw, &createdCafe)

	// Configure a stored POI hit in POIStub to verify own-cafe + stored-POI merge.
	poiAddr := "2-2-2 Aoyama, Tokyo"
	h.POIStub.SetSearchResults([]poiservice.POISearchHit{
		{
			POI: poiservice.POI{
				PlaceID: "ChIJ_aoyama_poi_99",
				Source:  "google",
				Name:    "Aoyama External Roasters",
				Lat:     35.6660,
				Lng:     139.7130,
				Address: &poiAddr,
				Types:   []string{"cafe"},
			},
		},
	})

	// 1. GET /api/search -> PostGIS/FTS + stored POI merge + open_now SQL + X-Search-Mode/X-Search-Cache.
	searchURL := "/api/search?q=Aoyama&city=Tokyo&lat=35.6654&lng=139.7125&open_now=true"
	s1Resp, s1Raw := h.DoJSON(t, http.MethodGet, searchURL, nil, nil)
	RequireStatus(t, s1Resp, s1Raw, http.StatusOK)
	if mode := s1Resp.Header.Get("X-Search-Mode"); mode != "stored_only" {
		t.Fatalf("GET /api/search: want X-Search-Mode=stored_only, got %q", mode)
	}
	if cacheHdr := s1Resp.Header.Get("X-Search-Cache"); cacheHdr != "miss" {
		t.Fatalf("GET /api/search first call: want X-Search-Cache=miss, got %q", cacheHdr)
	}
	var s1 dto.SearchResponse
	DecodeJSON(t, s1Raw, &s1)
	if len(s1.Results) < 2 {
		t.Fatalf("GET /api/search: expected own cafe + stored POI merged (>=2), got %d: %+v", len(s1.Results), s1.Results)
	}

	// Second identical call should hit the in-memory search cache.
	s2Resp, s2Raw := h.DoJSON(t, http.MethodGet, searchURL, nil, nil)
	RequireStatus(t, s2Resp, s2Raw, http.StatusOK)
	if cacheHdr := s2Resp.Header.Get("X-Search-Cache"); cacheHdr != "hit" {
		t.Fatalf("GET /api/search second call: want X-Search-Cache=hit, got %q", cacheHdr)
	}

	// Creating another cafe bumps cafesDataVersion and invalidates the search cache.
	photo2 := h.UploadTestPhoto(t, user.CookieHeader)
	c2Resp, c2Raw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/cafes",
		user.CookieHeader,
		map[string]any{
			"name": "Aoyama Second Cup",
			"lat":  35.6658,
			"lng":  139.7129,
			"city": "Tokyo",
			"opening_hours": map[string]any{
				"mon": allDay,
				"tue": allDay,
				"wed": allDay,
				"thu": allDay,
				"fri": allDay,
				"sat": allDay,
				"sun": allDay,
			},
			"checkin": map[string]any{
				"scores":    map[string]any{"wifi": 85, "overall": 85},
				"max_stay":  "3h",
				"note":      "Bright space",
				"photo_ids": []string{photo2},
			},
		},
		nil,
	)
	RequireStatus(t, c2Resp, c2Raw, http.StatusCreated)

	s3Resp, s3Raw := h.DoJSON(t, http.MethodGet, searchURL, nil, nil)
	RequireStatus(t, s3Resp, s3Raw, http.StatusOK)
	if cacheHdr := s3Resp.Header.Get("X-Search-Cache"); cacheHdr != "miss" {
		t.Fatalf("GET /api/search after cafe create: want X-Search-Cache=miss (invalidated), got %q", cacheHdr)
	}
	var s3 dto.SearchResponse
	DecodeJSON(t, s3Raw, &s3)
	if len(s3.Results) < 3 {
		t.Fatalf("GET /api/search after cafe create: want >=3 results, got %d", len(s3.Results))
	}

	// Anonymous include_live=true is forced to stored_only (BRAWUKA-621).
	anonLiveResp, anonLiveRaw := h.DoJSON(t, http.MethodGet, "/api/search?q=Aoyama&city=Tokyo&include_live=true", nil, nil)
	RequireStatus(t, anonLiveResp, anonLiveRaw, http.StatusOK)
	if mode := anonLiveResp.Header.Get("X-Search-Mode"); mode != "stored_only" {
		t.Fatalf("anonymous include_live=true: want X-Search-Mode=stored_only, got %q", mode)
	}

	// good_first=true boosts highest-rated own cafe to the top.
	gfResp, gfRaw := h.DoJSON(t, http.MethodGet, "/api/search?q=Aoyama&city=Tokyo&lat=35.6654&lng=139.7125&good_first=true", nil, nil)
	RequireStatus(t, gfResp, gfRaw, http.StatusOK)
	var gfOut dto.SearchResponse
	DecodeJSON(t, gfRaw, &gfOut)
	if len(gfOut.Results) < 2 || gfOut.Results[0].Type != "cafe" || gfOut.Results[0].Cafe == nil || gfOut.Results[0].Cafe.ID != createdCafe.CafeID {
		t.Fatalf("good_first=true: expected highest-rated cafe %s first, got %+v", createdCafe.CafeID, gfOut.Results)
	}

	// POI upstream 5xx graceful degradation: own cafes still returned + warnings includes poi_unavailable.
	h.POIStub.SetSearchError(http.StatusBadGateway)
	degResp, degRaw := h.DoJSON(t, http.MethodGet, "/api/search?q=Aoyama&city=Tokyo&lat=35.6654&lng=139.7125&limit=5", nil, nil)
	h.POIStub.SetSearchError(0)
	RequireStatus(t, degResp, degRaw, http.StatusOK)
	var degOut dto.SearchResponse
	DecodeJSON(t, degRaw, &degOut)
	if len(degOut.Results) < 2 {
		t.Fatalf("POI 5xx degradation: expected own cafes still returned (>=2), got %d", len(degOut.Results))
	}
	hasPOIWarn := false
	for _, w := range degOut.Warnings {
		if w == "poi_unavailable" {
			hasPOIWarn = true
		}
	}
	if !hasPOIWarn {
		t.Fatalf("POI 5xx degradation: expected warning=poi_unavailable, got %v", degOut.Warnings)
	}

	// Invalid search query params -> 400 invalid_request.
	badLatResp, badLatRaw := h.DoJSON(t, http.MethodGet, "/api/search?lat=999&lng=139.7", nil, nil)
	RequireErrorEnvelope(t, badLatResp, badLatRaw, http.StatusBadRequest, "invalid_request")

	badCityResp, badCityRaw := h.DoJSON(t, http.MethodGet, "/api/search?city=Atlantis", nil, nil)
	RequireErrorEnvelope(t, badCityResp, badCityRaw, http.StatusBadRequest, "invalid_request")

	// 2. Navigations flow (use a visitor who hasn't checked into createdCafe yet):
	visitor, err := h.SeedUserSession(ctx, "visitor@example.com", "Visitor", true)
	if err != nil {
		t.Fatalf("SeedUserSession(visitor): %v", err)
	}

	//    - Guest GET /api/navigations/prompt -> { prompt: null }
	guestPromptResp, guestPromptRaw := h.DoJSON(t, http.MethodGet, "/api/navigations/prompt", nil, nil)
	RequireStatus(t, guestPromptResp, guestPromptRaw, http.StatusOK)
	var guestPrompt dto.NavPromptResponse
	DecodeJSON(t, guestPromptRaw, &guestPrompt)
	if guestPrompt.Prompt != nil {
		t.Fatalf("guest GET /api/navigations/prompt: want nil prompt, got %+v", guestPrompt.Prompt)
	}

	//    - Signed-in POST /api/navigations -> 201
	navResp, navRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/navigations",
		visitor.CookieHeader,
		map[string]any{"cafe_id": createdCafe.CafeID},
		nil,
	)
	RequireStatus(t, navResp, navRaw, http.StatusCreated)
	var recNav dto.RecordedNavigation
	DecodeJSON(t, navRaw, &recNav)
	if recNav.ID == "" || recNav.Resolved {
		t.Fatalf("POST /api/navigations: unexpected payload %+v", recNav)
	}

	// Backdate navigation created_at by 25 hours so it satisfies PromptQueue.MinAgeHours (24h).
	if _, err := h.DB.ExecContext(
		ctx,
		`UPDATE navigations SET created_at = $1 WHERE id = $2`,
		time.Now().UTC().Add(-25*time.Hour),
		recNav.ID,
	); err != nil {
		t.Fatalf("backdate navigation: %v", err)
	}

	//    - Signed-in GET /api/navigations/prompt -> returns the eligible prompt.
	promptResp, promptRaw := h.DoWithCookie(t, http.MethodGet, "/api/navigations/prompt", visitor.CookieHeader, nil, nil)
	RequireStatus(t, promptResp, promptRaw, http.StatusOK)
	var promptOut dto.NavPromptResponse
	DecodeJSON(t, promptRaw, &promptOut)
	if promptOut.Prompt == nil || promptOut.Prompt.ID != recNav.ID || promptOut.Prompt.Cafe.ID != createdCafe.CafeID {
		t.Fatalf("GET /api/navigations/prompt: want nav %s, got %+v", recNav.ID, promptOut.Prompt)
	}

	//    - Invalid outcome -> 400 invalid_request; resolving another user's navigation -> 404.
	badOutResp, badOutRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		fmt.Sprintf("/api/navigations/%s/resolve", recNav.ID),
		visitor.CookieHeader,
		map[string]any{"outcome": "teleport"},
		nil,
	)
	RequireErrorEnvelope(t, badOutResp, badOutRaw, http.StatusBadRequest, "invalid_request")

	otherResResp, otherResRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		fmt.Sprintf("/api/navigations/%s/resolve", recNav.ID),
		user.CookieHeader,
		map[string]any{"outcome": "visited"},
		nil,
	)
	RequireErrorEnvelope(t, otherResResp, otherResRaw, http.StatusNotFound, "not_found")

	//    - POST /api/navigations/:id/resolve -> visited resolves it; subsequent prompt is nil.
	resResp, resRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		fmt.Sprintf("/api/navigations/%s/resolve", recNav.ID),
		visitor.CookieHeader,
		map[string]any{"outcome": "visited"},
		nil,
	)
	RequireStatus(t, resResp, resRaw, http.StatusOK)
	var resOut dto.ResolveNavigationResponse
	DecodeJSON(t, resRaw, &resOut)
	if resOut.Outcome != "visited" {
		t.Fatalf("POST /api/navigations/:id/resolve: want outcome=visited, got %+v", resOut)
	}

	afterPromptResp, afterPromptRaw := h.DoWithCookie(t, http.MethodGet, "/api/navigations/prompt", visitor.CookieHeader, nil, nil)
	RequireStatus(t, afterPromptResp, afterPromptRaw, http.StatusOK)
	var afterPrompt dto.NavPromptResponse
	DecodeJSON(t, afterPromptRaw, &afterPrompt)
	if afterPrompt.Prompt != nil {
		t.Fatalf("expected nil prompt after resolve, got %+v", afterPrompt.Prompt)
	}

	//    - Navigation auto-resolve when user creates a check-in at that cafe.
	nav2Resp, nav2Raw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/navigations",
		visitor.CookieHeader,
		map[string]any{"cafe_id": createdCafe.CafeID},
		nil,
	)
	RequireStatus(t, nav2Resp, nav2Raw, http.StatusCreated)
	var recNav2 dto.RecordedNavigation
	DecodeJSON(t, nav2Raw, &recNav2)
	if _, err := h.DB.ExecContext(
		ctx,
		`UPDATE navigations SET created_at = $1 WHERE id = $2`,
		time.Now().UTC().Add(-25*time.Hour),
		recNav2.ID,
	); err != nil {
		t.Fatalf("backdate navigation 2: %v", err)
	}

	ciAutoResp, ciAutoRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/checkins",
		visitor.CookieHeader,
		map[string]any{
			"cafe_id": createdCafe.CafeID,
			"scores":  map[string]any{"wifi": 92},
			"note":    "Auto-resolves navigation",
		},
		nil,
	)
	RequireStatus(t, ciAutoResp, ciAutoRaw, http.StatusCreated)

	autoPromptResp, autoPromptRaw := h.DoWithCookie(t, http.MethodGet, "/api/navigations/prompt", visitor.CookieHeader, nil, nil)
	RequireStatus(t, autoPromptResp, autoPromptRaw, http.StatusOK)
	var autoPrompt dto.NavPromptResponse
	DecodeJSON(t, autoPromptRaw, &autoPrompt)
	if autoPrompt.Prompt != nil {
		t.Fatalf("expected navigation auto-resolved on check-in, still got prompt %+v", autoPrompt.Prompt)
	}

	// 3. Unrated dimension (n=0) + dimension filter (filter_wifi=3) must not cause Postgres 22012 division-by-zero.
	if _, err := h.DB.ExecContext(
		ctx,
		`INSERT INTO cafes (name, location, city, visibility, created_by, work_stats)
		 VALUES (
		   'Zero Dim Roasters',
		   ST_SetSRID(ST_MakePoint(139.7126, 35.6655), 4326)::geography,
		   'Tokyo',
		   'public',
		   $1,
		   '{"n_checkins":1,"dims":{"wifi":{"sum":0,"n":0},"overall":{"sum":0,"n":0}}}'::jsonb
		 )`,
		user.UserID,
	); err != nil {
		t.Fatalf("insert unrated-dim cafe: %v", err)
	}

	dimResp, dimRaw := h.DoJSON(t, http.MethodGet, "/api/search?city=Tokyo&filter_wifi=3&filter_overall=3", nil, nil)
	RequireStatus(t, dimResp, dimRaw, http.StatusOK)
	var dimOut dto.SearchResponse
	DecodeJSON(t, dimRaw, &dimOut)
	for _, item := range dimOut.Results {
		if item.Cafe != nil && item.Cafe.Name == "Zero Dim Roasters" {
			t.Fatalf("expected unrated wifi cafe to be excluded by filter_wifi=3, got %+v", item.Cafe)
		}
	}
}
