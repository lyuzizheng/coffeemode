package profile

import (
	"context"

	"coffeemode-api/common/errs"
	"coffeemode-api/config"
	dalprofile "coffeemode-api/dal/profile"
	"coffeemode-api/dto"
	"coffeemode-api/util/cities"
)

func isLaunchCityID(id string) bool {
	for _, c := range cities.Launch {
		if c.ID == id {
			return true
		}
	}
	return false
}

func rederiveCurrentCity(currentCity string, loc *dto.Coordinates) string {
	if isLaunchCityID(currentCity) {
		return currentCity
	}
	if loc == nil {
		return ""
	}
	res := cities.ResolveLocatedCity(loc.Lat, loc.Lng, config.ProductConfig.Onboarding.CityCoverageKm)
	if res.City == nil {
		return ""
	}
	return res.City.ID
}

func (s *serviceImpl) resolveCityPatch(ctx context.Context, userID string, patch *PatchInput) error {
	needsProfile := patch.CurrentCityNameSet || (patch.CurrentCity != nil && patch.LastLocation == nil)
	existing, err := s.loadProfileIfNeeded(ctx, userID, needsProfile)
	if err != nil {
		return err
	}
	applyDerivedCity(patch, existing)
	normalizeCityName(patch, existing)
	return nil
}

func (s *serviceImpl) loadProfileIfNeeded(
	ctx context.Context,
	userID string,
	needed bool,
) (*dalprofile.ProfileRow, error) {
	if !needed {
		return nil, nil //nolint:nilnil // caller only inspects existing when needed is true
	}
	existing, found, err := s.repo.GetProfile(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !found || existing == nil {
		return nil, errs.New(errs.CodeProfileNotFound, "")
	}
	return existing, nil
}

func applyDerivedCity(patch *PatchInput, existing *dalprofile.ProfileRow) {
	if patch.CurrentCity == nil {
		return
	}
	loc := patch.LastLocation
	if loc == nil && existing != nil && existing.HasLastLocation {
		loc = &dto.Coordinates{Lat: existing.LastLat, Lng: existing.LastLng}
	}
	derived := rederiveCurrentCity(*patch.CurrentCity, loc)
	if derived == "" {
		patch.CurrentCity = nil
		patch.CurrentCityNameSet = false
		patch.CurrentCityName = nil
		return
	}
	patch.CurrentCity = &derived
	patch.CurrentCityNameSet = true
	if isLaunchCityID(derived) {
		patch.CurrentCityName = nil
	}
}

func normalizeCityName(patch *PatchInput, existing *dalprofile.ProfileRow) {
	if !patch.CurrentCityNameSet {
		return
	}
	finalCity := ""
	if patch.CurrentCity != nil {
		finalCity = *patch.CurrentCity
	} else if existing != nil {
		finalCity = existing.CurrentCity
	}
	if finalCity == "" || isLaunchCityID(finalCity) {
		patch.CurrentCityName = nil
	}
}
