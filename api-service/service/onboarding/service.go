// Package onboarding implements geolocation-based city resolution and first-visit onboarding persistence
// (Spec 0001 §Onboarding, DG121/DG122).
package onboarding

import (
	"context"

	"coffeemode-api/common/errs"
	"coffeemode-api/config"
	dalprofile "coffeemode-api/dal/profile"
	"coffeemode-api/dto"
	serviceprofile "coffeemode-api/service/profile"
	"coffeemode-api/util/cities"
	"coffeemode-api/util/validation"
)

// Service defines the onboarding domain operations.
type Service interface {
	Locate(ctx context.Context, userID string, lat, lng float64) (*dto.OnboardingLocateResponse, error)
}

type serviceImpl struct {
	profiles serviceprofile.Service
}

var defaultService Service

// Init initializes the package-level onboarding Service singleton.
func Init(profiles serviceprofile.Service) {
	defaultService = NewService(profiles)
}

// GetService returns the initialized onboarding Service singleton.
func GetService() Service {
	return defaultService
}

// SetService overrides the package-level onboarding Service (intended for unit tests).
func SetService(s Service) {
	defaultService = s
}

// NewService constructs an onboarding Service.
func NewService(profiles serviceprofile.Service) Service {
	return &serviceImpl{profiles: profiles}
}

// Locate resolves (lat, lng) to a launch or runtime city and, when userID is non-empty,
// persists onboarded=true, last_location, and current_city (+ clears current_city_name).
func (s *serviceImpl) Locate(
	ctx context.Context,
	userID string,
	lat, lng float64,
) (*dto.OnboardingLocateResponse, error) {
	if !validation.IsValidLatLng(lat, lng) {
		return nil, errs.New(errs.CodeInvalidLocation, "")
	}

	res := cities.ResolveLocatedCity(lat, lng, config.ProductConfig.Onboarding.CityCoverageKm)

	var cityDTO *dto.ResolvedCity
	if res.City != nil {
		cityDTO = &dto.ResolvedCity{
			ID:      res.City.ID,
			Name:    res.City.Name,
			NameZh:  res.City.NameZh,
			TZ:      res.City.TZ,
			Center:  dto.Coordinates{Lat: res.City.Center.Lat, Lng: res.City.Center.Lng},
			Runtime: res.City.Runtime,
		}
	}

	if userID != "" {
		onboarded := true
		latVal, lngVal := lat, lng
		fields := dalprofile.UpdateFields{
			Onboarded: &onboarded,
			LastLat:   &latVal,
			LastLng:   &lngVal,
		}
		if cityDTO != nil {
			cityID := cityDTO.ID
			fields.CurrentCity = &cityID
			// BRAWUKA-696: clear any stale reverse-geocoded display name when city updates.
			fields.CurrentCityNameSet = true
			fields.CurrentCityName = nil
		}
		if _, err := s.profiles.UpdateRaw(ctx, userID, fields); err != nil {
			return nil, err
		}
	}

	return &dto.OnboardingLocateResponse{
		City:       cityDTO,
		InCoverage: res.InCoverage,
	}, nil
}
