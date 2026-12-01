package cafes

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"coffeemode-api/common/errs"
	"coffeemode-api/config"
	"coffeemode-api/dto"
	"coffeemode-api/util"
	"coffeemode-api/util/hours"
	"coffeemode-api/util/validation"
)

const (
	maxCafeNameChars      = 200
	maxCityChars          = 100
	maxProviderIDChars    = 1024
	defaultAddressMaxChar = 300
	defaultNoteMaxChars   = 500
	defaultPhotoCap       = 6
	defaultMaxRadiusKm    = 10.0
	defaultListLimitMax   = 50
)

var (
	maxStayValues = []string{"unlimited", "3h", "2h", "1h", "peak", "unknown"}
	iso8601TSRe   = regexp.MustCompile(
		`^(\d{4})-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d+)?(?:Z|[+-](?:[01]\d|2[0-3]):?[0-5]\d)$`,
	)
)

// CreateCafeCheckInInput holds validated fields for the creator's fused first check-in.
type CreateCafeCheckInInput struct {
	Scores    dto.CheckInScores
	MaxStay   string
	Note      string
	PhotoIDs  []string
	VisitedAt *time.Time
}

// CreateCafeInput holds validated fields for POST /api/cafes.
type CreateCafeInput struct {
	Name          string
	Lat           float64
	Lng           float64
	Address       *string
	City          *string
	GooglePlaceID *string
	ApplePOIID    *string
	OpeningHours  hours.WeeklyHours
	PriceRange    *int
	Checkin       CreateCafeCheckInInput
}

// ListNearbyRequest holds parsed query inputs for GET /api/cafes.
type ListNearbyRequest struct {
	LatProvided    bool
	LngProvided    bool
	Lat            float64
	Lng            float64
	RadiusProvided bool
	RadiusKm       float64
	LimitProvided  bool
	LimitRaw       string
	ViewerID       string
}

// ValidateListNearbyParams validates and clamps GET /api/cafes query parameters.
func ValidateListNearbyParams(req ListNearbyRequest) (lat, lng, radiusKm float64, limit int, err error) {
	if !req.LatProvided || !req.LngProvided || !isFinite(req.Lat) || !isFinite(req.Lng) {
		return 0, 0, 0, 0, errs.NewValidationError("lat and lng query params (numbers) required")
	}
	if !validation.IsValidLatLng(req.Lat, req.Lng) {
		return 0, 0, 0, 0, errs.NewValidationError("lat must be within [-90,90], lng within [-180,180]")
	}

	maxRadius := maxSearchRadiusKm()
	radius := maxRadius
	if req.RadiusProvided {
		radius = req.RadiusKm
	}
	if !isFinite(radius) || radius <= 0 {
		return 0, 0, 0, 0, errs.NewValidationError("radius_km must be a positive number")
	}
	if radius > maxRadius {
		radius = maxRadius
	}

	maxLimit := listLimitMax()
	limit = maxLimit
	if req.LimitProvided {
		parsedLimit, ok := parsePositiveInt(req.LimitRaw)
		if !ok {
			return 0, 0, 0, 0, errs.NewValidationError("limit must be a positive integer")
		}
		limit = min(parsedLimit, maxLimit)
	}
	return req.Lat, req.Lng, radius, limit, nil
}

// ParseCreateCafeBody validates a decoded JSON object for POST /api/cafes,
// matching web/lib/validation/cafe.ts 1:1.
func ParseCreateCafeBody(body any) (*CreateCafeInput, error) {
	raw, ok := body.(map[string]any)
	if !ok || raw == nil {
		return nil, errs.NewValidationError("object body required")
	}

	name, lat, lng, err := parseCafeCoreFields(raw)
	if err != nil {
		return nil, err
	}

	address, city, googleID, appleID, err := parseCafeOptionalStrings(raw)
	if err != nil {
		return nil, err
	}

	priceRange, err := parsePriceRange(raw["price_range"])
	if err != nil {
		return nil, err
	}

	openingHours, err := parseOpeningHours(raw["opening_hours"])
	if err != nil {
		return nil, err
	}

	checkin, err := parseCreationCheckIn(raw["checkin"])
	if err != nil {
		return nil, err
	}

	return &CreateCafeInput{
		Name:          name,
		Lat:           lat,
		Lng:           lng,
		Address:       address,
		City:          city,
		GooglePlaceID: googleID,
		ApplePOIID:    appleID,
		OpeningHours:  openingHours,
		PriceRange:    priceRange,
		Checkin:       *checkin,
	}, nil
}

func parseCafeCoreFields(raw map[string]any) (string, float64, float64, error) {
	nameRaw, ok := raw["name"].(string)
	if !ok || strings.TrimSpace(nameRaw) == "" {
		return "", 0, 0, errs.NewValidationError("name (non-empty string) required")
	}
	name := strings.TrimSpace(nameRaw)
	if len([]rune(name)) > maxCafeNameChars {
		return "", 0, 0, errs.NewValidationError(fmt.Sprintf("name is too long (max %d)", maxCafeNameChars))
	}

	lat, okLat := raw["lat"].(float64)
	if !okLat || !validation.IsValidLat(lat) {
		return "", 0, 0, errs.NewValidationError("lat must be a number between -90 and 90")
	}
	lng, okLng := raw["lng"].(float64)
	if !okLng || !validation.IsValidLng(lng) {
		return "", 0, 0, errs.NewValidationError("lng must be a number between -180 and 180")
	}
	return name, lat, lng, nil
}

func parseCafeOptionalStrings(raw map[string]any) (address, city, googleID, appleID *string, err error) {
	addrMax := defaultAddressMaxChar
	if config.ProductConfig != nil && config.ProductConfig.Validation.CafeAddressMaxChars > 0 {
		addrMax = config.ProductConfig.Validation.CafeAddressMaxChars
	}
	if address, err = parseOptionalString(raw["address"], "address", addrMax); err != nil {
		return nil, nil, nil, nil, err
	}
	if city, err = parseOptionalString(raw["city"], "city", maxCityChars); err != nil {
		return nil, nil, nil, nil, err
	}
	if googleID, err = parseOptionalString(raw["google_place_id"], "google_place_id", maxProviderIDChars); err != nil {
		return nil, nil, nil, nil, err
	}
	if appleID, err = parseOptionalString(raw["apple_poi_id"], "apple_poi_id", maxProviderIDChars); err != nil {
		return nil, nil, nil, nil, err
	}
	return address, city, googleID, appleID, nil
}

func parseOptionalString(val any, field string, maxLen int) (*string, error) {
	if val == nil {
		return nil, nil //nolint:nilnil // optional absent field
	}
	s, ok := val.(string)
	if !ok {
		return nil, errs.NewValidationError(field + " must be a string")
	}
	trimmed := strings.TrimSpace(s)
	if maxLen > 0 && len([]rune(trimmed)) > maxLen {
		return nil, errs.NewValidationError(fmt.Sprintf("%s is too long (max %d)", field, maxLen))
	}
	if trimmed == "" {
		return nil, nil //nolint:nilnil // blank optional string normalizes to nil
	}
	return &trimmed, nil
}

func parsePriceRange(val any) (*int, error) {
	if val == nil {
		return nil, nil //nolint:nilnil // optional field
	}
	f, ok := val.(float64)
	if !ok || !isFinite(f) || math.Trunc(f) != f || f < 1 || f > 4 {
		return nil, errs.NewValidationError("price_range must be an integer between 1 and 4")
	}
	v := int(f)
	return &v, nil
}

func parseOpeningHours(val any) (hours.WeeklyHours, error) {
	if val == nil {
		return nil, nil //nolint:nilnil // optional field
	}
	encoded, err := util.MarshalToBytes(val)
	if err != nil {
		return nil, errs.NewValidationError("opening_hours must be {mon:{open,close},...} with HH:MM wall-clock times")
	}
	var wh hours.WeeklyHours
	if err := util.Unmarshal(encoded, &wh); err != nil || !hours.IsValidWeeklyHours(wh) {
		return nil, errs.NewValidationError("opening_hours must be {mon:{open,close},...} with HH:MM wall-clock times")
	}
	return wh, nil
}

func parseCreationCheckIn(val any) (*CreateCafeCheckInInput, error) {
	ckMap, ok := val.(map[string]any)
	if !ok || ckMap == nil {
		return nil, errs.NewValidationError("checkin (object) required — creation is the first check-in")
	}

	scores, err := parseScores(ckMap["scores"], "checkin.scores")
	if err != nil {
		return nil, err
	}
	if scores.Overall == nil {
		return nil, errs.NewValidationError("checkin.scores.overall is required on creation (spec 0001)")
	}

	maxStay, ok := ckMap["max_stay"].(string)
	if !ok || !slices.Contains(maxStayValues, maxStay) {
		return nil, errs.NewValidationError(
			fmt.Sprintf("checkin.max_stay is required, one of %s (unknown is a valid answer)", strings.Join(maxStayValues, "|")),
		)
	}

	noteRaw, ok := ckMap["note"].(string)
	if !ok || strings.TrimSpace(noteRaw) == "" {
		return nil, errs.NewValidationError("checkin.note (non-empty string) is required on creation (spec 0001)")
	}
	note := strings.TrimSpace(noteRaw)
	maxNote := noteMaxChars()
	if len([]rune(note)) > maxNote {
		return nil, errs.NewValidationError(fmt.Sprintf("checkin.note is too long (max %d)", maxNote))
	}

	photoIDs, err := parsePhotoIDs(ckMap["photo_ids"], "checkin.photo_ids", true)
	if err != nil {
		return nil, err
	}

	visitedAt, err := parseVisitedAt(ckMap["visited_at"], "checkin.visited_at")
	if err != nil {
		return nil, err
	}

	return &CreateCafeCheckInInput{
		Scores:    scores,
		MaxStay:   maxStay,
		Note:      note,
		PhotoIDs:  photoIDs,
		VisitedAt: visitedAt,
	}, nil
}

func parseScores(val any, field string) (dto.CheckInScores, error) {
	m, ok := val.(map[string]any)
	if !ok || m == nil {
		return dto.CheckInScores{}, errs.NewValidationError(field + " must be an object")
	}
	var scores dto.CheckInScores
	for k, rawScore := range m {
		dim := dto.WorkDim(k)
		if !isKnownDim(dim) {
			return dto.CheckInScores{}, errs.NewValidationError(fmt.Sprintf("%s.%s is not a known dimension", field, k))
		}
		f, ok := rawScore.(float64)
		if !ok || !isFinite(f) || f < 0 || f > 100 {
			return dto.CheckInScores{}, errs.NewValidationError(fmt.Sprintf("%s.%s must be a number between 0 and 100", field, k))
		}
		v := f
		scores.Set(dim, &v)
	}
	return scores, nil
}

func parsePhotoIDs(val any, field string, requireNonEmpty bool) ([]string, error) {
	list, ok := val.([]any)
	if !ok {
		if requireNonEmpty {
			return nil, errs.NewValidationError(field + " must contain at least one image UUID (spec 0001)")
		}
		return nil, errs.NewValidationError(field + " must be an array of image UUIDs")
	}
	if requireNonEmpty && len(list) == 0 {
		return nil, errs.NewValidationError(field + " must contain at least one image UUID (spec 0001)")
	}
	photoCap := checkinPhotoCap()
	if len(list) > photoCap {
		return nil, errs.NewValidationError(fmt.Sprintf("%s is limited to %d photos", field, photoCap))
	}

	seen := make(map[string]struct{}, len(list))
	out := make([]string, 0, len(list))
	for _, entry := range list {
		raw, ok := entry.(string)
		if !ok || !validation.IsValidUUID(raw) {
			return nil, errs.NewValidationError(field + " entries must be image UUIDs from /api/images/upload")
		}
		id := strings.ToLower(raw)
		if _, dup := seen[id]; dup {
			return nil, errs.NewValidationError(field + " must not contain duplicates")
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func parseVisitedAt(val any, field string) (*time.Time, error) {
	if val == nil {
		return nil, nil //nolint:nilnil // optional field
	}
	s, ok := val.(string)
	if !ok {
		return nil, errs.NewValidationError(field + " must be an ISO timestamp string")
	}
	if !iso8601TSRe.MatchString(s) {
		return nil, errs.NewValidationError(field + " must be an ISO 8601 timestamp")
	}
	parsed, err := parseStrictISO8601(s)
	if err != nil {
		return nil, errs.NewValidationError(field + " must be an ISO 8601 timestamp")
	}
	if parsed.After(time.Now().UTC()) {
		return nil, errs.NewValidationError(field + " cannot be in the future")
	}
	utc := parsed.UTC()
	return &utc, nil
}

func parseStrictISO8601(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02T15:04:05.999999999-0700", s)
}

func isKnownDim(dim dto.WorkDim) bool {
	dims := dto.WorkDims()
	return slices.Contains(dims[:], dim)
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func parsePositiveInt(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func maxSearchRadiusKm() float64 {
	if config.ProductConfig != nil && config.ProductConfig.Search.MaxRadiusKm > 0 {
		return config.ProductConfig.Search.MaxRadiusKm
	}
	return defaultMaxRadiusKm
}

func listLimitMax() int {
	if config.ProductConfig != nil && config.ProductConfig.Cafes.ListLimitMax > 0 {
		return config.ProductConfig.Cafes.ListLimitMax
	}
	return defaultListLimitMax
}

func noteMaxChars() int {
	if config.ProductConfig != nil && config.ProductConfig.Checkins.NoteMaxChars > 0 {
		return config.ProductConfig.Checkins.NoteMaxChars
	}
	return defaultNoteMaxChars
}

func checkinPhotoCap() int {
	if config.ProductConfig != nil && config.ProductConfig.Checkins.PhotoCap > 0 {
		return config.ProductConfig.Checkins.PhotoCap
	}
	return defaultPhotoCap
}
