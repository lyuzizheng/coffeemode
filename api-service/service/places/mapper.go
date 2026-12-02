package places

import (
	"coffeemode-api/dto"
	"coffeemode-api/integration/poiservice"
)

func toPOIDTO(p poiservice.POI) dto.POI {
	return dto.POI{
		PlaceID:            p.PlaceID,
		Source:             p.Source,
		Name:               p.Name,
		Lat:                p.Lat,
		Lng:                p.Lng,
		Address:            p.Address,
		Types:              p.Types,
		BusinessStatus:     p.BusinessStatus,
		HoursJSON:          p.HoursJSON,
		FetchedAt:          p.FetchedAt,
		ExpiresAt:          p.ExpiresAt,
		NotPersistedReason: p.NotPersistedReason,
	}
}

func fromPOIDTO(p dto.POI) poiservice.POI {
	return poiservice.POI{
		PlaceID:            p.PlaceID,
		Source:             p.Source,
		Name:               p.Name,
		Lat:                p.Lat,
		Lng:                p.Lng,
		Address:            p.Address,
		Types:              p.Types,
		BusinessStatus:     p.BusinessStatus,
		HoursJSON:          p.HoursJSON,
		FetchedAt:          p.FetchedAt,
		ExpiresAt:          p.ExpiresAt,
		NotPersistedReason: p.NotPersistedReason,
	}
}

func toSearchResponseDTO(res *poiservice.POISearchResponse) *dto.POISearchResponse {
	hits := make([]dto.POISearchHit, 0, len(res.Results))
	for _, h := range res.Results {
		hits = append(hits, dto.POISearchHit{
			POI:        toPOIDTO(h.POI),
			DistanceKm: h.DistanceKm,
		})
	}
	return &dto.POISearchResponse{Results: hits}
}

func toAutocompleteResponseDTO(res *poiservice.AutocompleteResponse) *dto.AutocompleteResponse {
	preds := make([]dto.PlacePrediction, 0, len(res.Predictions))
	for _, p := range res.Predictions {
		preds = append(preds, dto.PlacePrediction{
			PlaceID:        p.PlaceID,
			Source:         p.Source,
			Name:           p.Name,
			Address:        p.Address,
			Types:          p.Types,
			DistanceMeters: p.DistanceMeters,
		})
	}
	return &dto.AutocompleteResponse{Predictions: preds}
}

func toStoreExternalResponseDTO(res *poiservice.StoreExternalResponse) *dto.StoreExternalResponse {
	var skipped []dto.SkippedPOI
	if len(res.Skipped) > 0 {
		skipped = make([]dto.SkippedPOI, 0, len(res.Skipped))
		for _, s := range res.Skipped {
			skipped = append(skipped, dto.SkippedPOI{
				Index:  s.Index,
				Reason: s.Reason,
			})
		}
	}
	return &dto.StoreExternalResponse{
		Stored:  res.Stored,
		Skipped: skipped,
	}
}
