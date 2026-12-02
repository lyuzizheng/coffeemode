package validation

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
)

// MaxStayValues lists all allowed max_stay enum values.
var MaxStayValues = []string{"unlimited", "3h", "2h", "1h", "peak", "unknown"}

var iso8601TSRe = regexp.MustCompile(
	`^(\d{4})-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d+)?(?:Z|[+-](?:[01]\d|2[0-3]):?[0-5]\d)$`,
)

// ParseScores validates a JSON scores object and returns the parsed scores and dimension count.
func ParseScores(val any, field string) (dto.CheckInScores, int, error) {
	m, ok := val.(map[string]any)
	if !ok || m == nil {
		return dto.CheckInScores{}, 0, errs.NewValidationError(field + " must be an object")
	}
	var scores dto.CheckInScores
	count := 0
	for k, rawScore := range m {
		dim := dto.WorkDim(k)
		if !IsKnownDim(dim) {
			return dto.CheckInScores{}, 0, errs.NewValidationError(fmt.Sprintf("%s.%s is not a known dimension", field, k))
		}
		f, ok := rawScore.(float64)
		if !ok || !IsFinite(f) || f < 0 || f > 100 {
			return dto.CheckInScores{}, 0, errs.NewValidationError(fmt.Sprintf("%s.%s must be a number between 0 and 100", field, k))
		}
		v := f
		scores.Set(dim, &v)
		count++
	}
	return scores, count, nil
}

// ParseVisitedAt validates an optional ISO 8601 visited_at timestamp (not in the future).
func ParseVisitedAt(val any, field string) (*time.Time, error) {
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
	parsed, err := ParseStrictISO8601(s)
	if err != nil {
		return nil, errs.NewValidationError(field + " must be an ISO 8601 timestamp")
	}
	if parsed.After(time.Now().UTC()) {
		return nil, errs.NewValidationError(field + " cannot be in the future")
	}
	utc := parsed.UTC()
	return &utc, nil
}

// ParseStrictISO8601 parses an RFC3339Nano or offset-without-colon ISO 8601 timestamp.
func ParseStrictISO8601(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02T15:04:05.999999999-0700", s)
}

// IsKnownDim reports whether dim is a recognized check-in work dimension.
func IsKnownDim(dim dto.WorkDim) bool {
	dims := dto.WorkDims()
	return slices.Contains(dims[:], dim)
}

// IsFinite reports whether v is neither NaN nor Inf.
func IsFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// ParseOptionalPhotoIDs validates an optional array of unique image UUIDs up to photoCap.
func ParseOptionalPhotoIDs(val any, field string, photoCap int) ([]string, error) {
	if val == nil {
		return nil, nil
	}
	out, err := parsePhotoIDList(val, field, photoCap, false)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return out, nil
}

// ParseRequiredPhotoIDs validates a required non-empty array of unique image UUIDs up to photoCap.
func ParseRequiredPhotoIDs(val any, field string, photoCap int) ([]string, error) {
	return parsePhotoIDList(val, field, photoCap, true)
}

func parsePhotoIDList(val any, field string, photoCap int, requireNonEmpty bool) ([]string, error) {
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
	if len(list) > photoCap {
		return nil, errs.NewValidationError(fmt.Sprintf("%s is limited to %d photos", field, photoCap))
	}
	seen := make(map[string]struct{}, len(list))
	out := make([]string, 0, len(list))
	for _, entry := range list {
		raw, ok := entry.(string)
		if !ok || !IsValidUUID(raw) {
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
