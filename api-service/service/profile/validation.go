package profile

import (
	"math"
	"strings"
	"time"
	"unicode"

	"coffeemode-api/common/errs"
	"coffeemode-api/config"
	dalprofile "coffeemode-api/dal/profile"
	"coffeemode-api/dto"
	"coffeemode-api/util/validation"
)

// ParseProfileCursor decodes "<timestamp>_<uuid>" or returns 400 invalid_cursor.
func ParseProfileCursor(cursor string) (*dalprofile.Cursor, error) {
	parts := strings.Split(cursor, "_")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, errs.New(errs.CodeInvalidCursor, "invalid cursor")
	}
	if !validation.IsValidUUID(parts[1]) {
		return nil, errs.New(errs.CodeInvalidCursor, "invalid cursor")
	}
	if _, err := time.Parse(time.RFC3339Nano, parts[0]); err != nil {
		return nil, errs.New(errs.CodeInvalidCursor, "invalid cursor")
	}
	return &dalprofile.Cursor{VisitedAt: parts[0], ID: parts[1]}, nil
}

// ParseProfilePatch validates raw JSON map for PATCH /api/profile matching web/lib/validation/profile.ts.
func ParseProfilePatch(raw map[string]any) (PatchInput, error) {
	var patch PatchInput
	count := 0

	if v, ok := raw["displayName"]; ok {
		s, err := parseDisplayName(v)
		if err != nil {
			return PatchInput{}, err
		}
		patch.DisplayName = &s
		count++
	}
	if v, ok := raw["currentCity"]; ok {
		s, err := parseCurrentCity(v)
		if err != nil {
			return PatchInput{}, err
		}
		patch.CurrentCity = &s
		count++
	}
	if v, ok := raw["currentCityName"]; ok {
		s, hasValue, err := parseCurrentCityName(v)
		if err != nil {
			return PatchInput{}, err
		}
		patch.CurrentCityNameSet = true
		if hasValue {
			patch.CurrentCityName = &s
		}
		count++
	}
	if v, ok := raw["onboarded"]; ok {
		b, okBool := v.(bool)
		if !okBool {
			return PatchInput{}, errs.New(errs.CodeInvalidOnboarded, "")
		}
		patch.Onboarded = &b
		count++
	}
	if v, ok := raw["lastLocation"]; ok {
		loc, err := parseLastLocation(v)
		if err != nil {
			return PatchInput{}, err
		}
		patch.LastLocation = loc
		count++
	}

	if count == 0 {
		return PatchInput{}, errs.New(errs.CodeEmptyPatch, "")
	}
	return patch, nil
}

func parseDisplayName(v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", errs.New(errs.CodeInvalidDisplayName, "")
	}
	trimmed := strings.TrimSpace(s)
	n := len([]rune(trimmed))
	if n == 0 || n > config.ProductConfig.Profile.DisplayNameMaxChars {
		return "", errs.New(errs.CodeDisplayNameLength, "")
	}
	return trimmed, nil
}

func parseCurrentCity(v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", errs.New(errs.CodeInvalidCurrentCity, "")
	}
	trimmed := strings.ToLower(strings.TrimSpace(s))
	n := len([]rune(trimmed))
	if n == 0 || n > config.ProductConfig.Validation.ProfileCityMaxChars {
		return "", errs.New(errs.CodeInvalidCurrentCity, "")
	}
	return trimmed, nil
}

func stripCityNameControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) ||
			unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return -1
		}
		return r
	}, s)
}

func parseCurrentCityName(v any) (string, bool, error) {
	if v == nil {
		return "", false, nil
	}
	s, ok := v.(string)
	if !ok {
		return "", false, errs.New(errs.CodeInvalidCurrentCityName, "")
	}
	cleaned := strings.TrimSpace(stripCityNameControl(s))
	n := len([]rune(cleaned))
	if n == 0 || n > config.ProductConfig.Validation.ProfileCityNameMaxChars {
		return "", false, errs.New(errs.CodeInvalidCurrentCityName, "")
	}
	return cleaned, true, nil
}

func parseLastLocation(v any) (*dto.Coordinates, error) {
	obj, ok := v.(map[string]any)
	if !ok || obj == nil {
		return nil, errs.New(errs.CodeInvalidLastLocation, "")
	}
	lat, latOK := obj["lat"].(float64)
	lng, lngOK := obj["lng"].(float64)
	if !latOK || !lngOK || math.IsNaN(lat) || math.IsInf(lat, 0) ||
		math.IsNaN(lng) || math.IsInf(lng, 0) ||
		math.Abs(lat) > 90 || math.Abs(lng) > 180 {
		return nil, errs.New(errs.CodeInvalidLastLocation, "")
	}
	return &dto.Coordinates{Lat: lat, Lng: lng}, nil
}
