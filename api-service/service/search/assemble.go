package search

import (
	"coffeemode-api/config"
	dalsearch "coffeemode-api/dal/search"
	"coffeemode-api/dto"
	"coffeemode-api/integration/poiservice"
	servicecafes "coffeemode-api/service/cafes"
	servicestats "coffeemode-api/service/stats"
	"coffeemode-api/util"
	"coffeemode-api/util/geo"
	"coffeemode-api/util/hours"
)

func assembleItems(br branchResults, refPoint dto.SearchReferencePoint, wantLive bool) []dto.SearchResultItem {
	seenIDs := collectCafeExternalIDs(br.rawCafes)
	items := make([]dto.SearchResultItem, 0, len(br.filteredCafes)+len(br.storedPOIs)+len(br.livePredictions))
	items = appendCafeItems(items, br.filteredCafes, refPoint)
	items = appendStoredPOIItems(items, br.storedPOIs, seenIDs, refPoint)
	if wantLive && !br.liveFailed && isExternalSourceEnabled("google") {
		items = appendLivePredictionItems(items, br.livePredictions, br.liveSession, seenIDs, refPoint)
	}
	return items
}

func collectCafeExternalIDs(cafes []dalsearch.CafeSearchRow) map[string]struct{} {
	ids := make(map[string]struct{}, len(cafes)*2)
	for _, c := range cafes {
		if c.GooglePlaceID != nil && *c.GooglePlaceID != "" {
			ids[*c.GooglePlaceID] = struct{}{}
		}
		if c.ApplePOIID != nil && *c.ApplePOIID != "" {
			ids[*c.ApplePOIID] = struct{}{}
		}
	}
	return ids
}

func appendCafeItems(
	items []dto.SearchResultItem,
	cafes []cafeCandidate,
	refPoint dto.SearchReferencePoint,
) []dto.SearchResultItem {
	for i := range cafes {
		cafe := cafes[i].summary
		lat, lng := cafe.Lat, cafe.Lng
		items = append(items, dto.SearchResultItem{
			ID:               cafe.ID,
			Type:             "cafe",
			Source:           "coffeemode",
			Name:             cafe.Name,
			Address:          cafe.Address,
			Lat:              &lat,
			Lng:              &lng,
			DistanceM:        computeDistanceM(refPoint, lat, lng),
			IsFromCityCenter: refPoint.IsFromCityCenter,
			Cafe:             &cafe,
		})
	}
	return items
}

func appendStoredPOIItems(
	items []dto.SearchResultItem,
	pois []poiservice.POI,
	seenIDs map[string]struct{},
	refPoint dto.SearchReferencePoint,
) []dto.SearchResultItem {
	for i := range pois {
		poi := pois[i]
		if !isExternalSourceEnabled(poi.Source) {
			continue
		}
		if _, dup := seenIDs[poi.PlaceID]; dup {
			continue
		}
		seenIDs[poi.PlaceID] = struct{}{}
		lat, lng := poi.Lat, poi.Lng
		poiCopy := poi
		items = append(items, dto.SearchResultItem{
			ID:               poi.PlaceID,
			Type:             "poi",
			Source:           mapPOISource(poi.Source),
			Name:             poi.Name,
			Address:          poi.Address,
			Lat:              &lat,
			Lng:              &lng,
			DistanceM:        computeDistanceM(refPoint, lat, lng),
			IsFromCityCenter: refPoint.IsFromCityCenter,
			POI:              &poiCopy,
		})
	}
	return items
}

func appendLivePredictionItems(
	items []dto.SearchResultItem,
	predictions []poiservice.PlacePrediction,
	session string,
	seenIDs map[string]struct{},
	refPoint dto.SearchReferencePoint,
) []dto.SearchResultItem {
	for i := range predictions {
		pred := predictions[i]
		if _, dup := seenIDs[pred.PlaceID]; dup {
			continue
		}
		seenIDs[pred.PlaceID] = struct{}{}
		predCopy := pred
		items = append(items, dto.SearchResultItem{
			ID:                pred.PlaceID,
			Type:              "poi",
			Source:            "google",
			Name:              pred.Name,
			Address:           pred.Address,
			Lat:               nil,
			Lng:               nil,
			DistanceM:         pred.DistanceMeters,
			IsFromCityCenter:  refPoint.IsFromCityCenter,
			Prediction:        &predCopy,
			PredictionSession: session,
		})
	}
	return items
}

func isExternalSourceEnabled(source string) bool {
	ext := config.ProductConfig.Search.ExternalSources
	switch source {
	case "google":
		return ext.Google
	case "apple":
		return ext.Apple
	default:
		return true
	}
}

func mapPOISource(source string) string {
	switch source {
	case "google":
		return "google"
	case "apple":
		return "apple"
	default:
		return "stored_poi"
	}
}

func computeDistanceM(ref dto.SearchReferencePoint, lat, lng float64) *float64 {
	if ref.Lat == nil || ref.Lng == nil {
		return nil
	}
	d := float64(geo.HaversineDistanceM(*ref.Lat, *ref.Lng, lat, lng))
	return &d
}

func toCafeSummary(row dalsearch.CafeSearchRow, dimWeights servicestats.DimWeights) dto.CafeSummary {
	var wh hours.WeeklyHours
	if len(row.OpeningHours) > 0 {
		_ = util.Unmarshal(row.OpeningHours, &wh) //nolint:errcheck // best-effort decode
	}
	return dto.CafeSummary{
		ID:                  row.ID,
		Name:                row.Name,
		Lat:                 row.Lat,
		Lng:                 row.Lng,
		Address:             row.Address,
		City:                row.City,
		TZ:                  row.TZ,
		OpeningHours:        wh,
		PriceRange:          row.PriceRange,
		WorkStats:           servicestats.CoerceWorkStats(row.WorkStats, dimWeights),
		Cover:               row.Cover,
		MaintainedByService: servicecafes.IsServiceMaintained(row.CreatedBy),
		Visibility:          row.Visibility,
	}
}
