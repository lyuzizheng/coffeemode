package checkins

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"coffeemode-api/common/errs"
	"coffeemode-api/config"
	"coffeemode-api/dto"
	"coffeemode-api/util/validation"
)

const (
	defaultNoteMaxChars       = 500
	defaultPhotoCap           = 6
	defaultRevisitWindowHours = 24
	defaultFeedPageSize       = 20
)

var (
	maxStayValues = []string{"unlimited", "3h", "2h", "1h", "peak", "unknown"}
	iso8601TSRe   = regexp.MustCompile(
		`^(\d{4})-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d+)?(?:Z|[+-](?:[01]\d|2[0-3]):?[0-5]\d)$`,
	)
)

// CreateCheckInInput holds validated fields for POST /api/checkins.
type CreateCheckInInput struct {
	CafeID         string
	Scores         dto.CheckInScores
	MaxStay        *string
	Note           *string
	PhotoIDs       []string
	VisitedAt      *time.Time
	IdempotencyKey *string
}

// UpdateCheckInInput holds validated selective patch fields for PATCH /api/checkins/:id.
type UpdateCheckInInput struct {
	HasScores bool
	Scores    dto.CheckInScores

	HasMaxStay bool
	MaxStay    *string

	HasNote bool
	Note    *string

	HasVisitedAt bool
	VisitedAt    time.Time

	AddPhotoIDs    []string
	RemovePhotoIDs []string
}

// ParseCreateCheckInBody validates a decoded JSON object for POST /api/checkins,
// matching web/lib/validation/checkin.ts parseCheckInBody 1:1.
func ParseCreateCheckInBody(body any) (*CreateCheckInInput, error) {
	raw, ok := body.(map[string]any)
	if !ok || raw == nil {
		return nil, errs.NewValidationError("object body required")
	}

	cafeID, ok := raw["cafe_id"].(string)
	if !ok || !validation.IsValidUUID(cafeID) {
		return nil, errs.NewValidationError("cafe_id (UUID string) required")
	}

	scores, err := parseRequiredScores(raw["scores"])
	if err != nil {
		return nil, err
	}

	maxStay, err := parseOptionalMaxStay(raw["max_stay"])
	if err != nil {
		return nil, err
	}

	note, err := parseCreateNote(raw["note"])
	if err != nil {
		return nil, err
	}

	photoIDs, err := parseOptionalPhotoIDs(raw["photo_ids"], "photo_ids")
	if err != nil {
		return nil, err
	}

	visitedAt, err := parseVisitedAt(raw["visited_at"], "visited_at")
	if err != nil {
		return nil, err
	}

	idempotencyKey, err := parseOptionalIdempotencyKey(raw["idempotency_key"])
	if err != nil {
		return nil, err
	}

	return &CreateCheckInInput{
		CafeID:         cafeID,
		Scores:         scores,
		MaxStay:        maxStay,
		Note:           note,
		PhotoIDs:       photoIDs,
		VisitedAt:      visitedAt,
		IdempotencyKey: idempotencyKey,
	}, nil
}

// ParseUpdateCheckInBody validates a decoded JSON object for PATCH /api/checkins/:id,
// matching web/lib/validation/checkin.ts parseUpdateCheckInBody 1:1.
func ParseUpdateCheckInBody(body any) (*UpdateCheckInInput, error) {
	raw, ok := body.(map[string]any)
	if !ok || raw == nil {
		return nil, errs.NewValidationError("object body required")
	}

	if !hasAnyUpdateField(raw) {
		return nil, errs.NewValidationError(
			"at least one of scores, max_stay, note, visited_at, add_photo_ids, remove_photo_ids required",
		)
	}

	out := &UpdateCheckInInput{}
	if err := parseUpdateScores(raw, out); err != nil {
		return nil, err
	}
	if err := parseUpdateMaxStay(raw, out); err != nil {
		return nil, err
	}
	if err := parseUpdateNote(raw, out); err != nil {
		return nil, err
	}
	if err := parseUpdateVisitedAt(raw, out); err != nil {
		return nil, err
	}
	if err := parseUpdatePhotoDeltas(raw, out); err != nil {
		return nil, err
	}
	return out, nil
}

func hasAnyUpdateField(raw map[string]any) bool {
	for _, key := range []string{"scores", "max_stay", "note", "visited_at", "add_photo_ids", "remove_photo_ids"} {
		if _, exists := raw[key]; exists {
			return true
		}
	}
	return false
}

func parseRequiredScores(val any) (dto.CheckInScores, error) {
	if val == nil {
		return dto.CheckInScores{}, errs.NewValidationError("scores with at least one dimension required (spec 0001)")
	}
	scores, count, err := parseScores(val, "scores")
	if err != nil {
		return dto.CheckInScores{}, err
	}
	if count == 0 {
		return dto.CheckInScores{}, errs.NewValidationError("scores must contain at least one dimension (spec 0001)")
	}
	return scores, nil
}

func parseUpdateScores(raw map[string]any, out *UpdateCheckInInput) error {
	val, exists := raw["scores"]
	if !exists {
		return nil
	}
	if val == nil {
		return errs.NewValidationError("scores must be an object when provided")
	}
	scores, count, err := parseScores(val, "scores")
	if err != nil {
		return err
	}
	if count == 0 {
		return errs.NewValidationError("scores must contain at least one dimension")
	}
	out.HasScores = true
	out.Scores = scores
	return nil
}

func parseScores(val any, field string) (dto.CheckInScores, int, error) {
	m, ok := val.(map[string]any)
	if !ok || m == nil {
		return dto.CheckInScores{}, 0, errs.NewValidationError(field + " must be an object")
	}
	var scores dto.CheckInScores
	count := 0
	for k, rawScore := range m {
		dim := dto.WorkDim(k)
		if !isKnownDim(dim) {
			return dto.CheckInScores{}, 0, errs.NewValidationError(fmt.Sprintf("%s.%s is not a known dimension", field, k))
		}
		f, ok := rawScore.(float64)
		if !ok || !isFinite(f) || f < 0 || f > 100 {
			return dto.CheckInScores{}, 0, errs.NewValidationError(fmt.Sprintf("%s.%s must be a number between 0 and 100", field, k))
		}
		v := f
		scores.Set(dim, &v)
		count++
	}
	return scores, count, nil
}

func parseOptionalMaxStay(val any) (*string, error) {
	if val == nil {
		return nil, nil //nolint:nilnil // optional field
	}
	s, ok := val.(string)
	if !ok || !slices.Contains(maxStayValues, s) {
		return nil, errs.NewValidationError("max_stay must be one of " + strings.Join(maxStayValues, "|"))
	}
	return &s, nil
}

func parseUpdateMaxStay(raw map[string]any, out *UpdateCheckInInput) error {
	val, exists := raw["max_stay"]
	if !exists {
		return nil
	}
	out.HasMaxStay = true
	if val == nil {
		out.MaxStay = nil
		return nil
	}
	s, ok := val.(string)
	if !ok || !slices.Contains(maxStayValues, s) {
		return errs.NewValidationError("max_stay must be one of " + strings.Join(maxStayValues, "|") + " or null")
	}
	out.MaxStay = &s
	return nil
}

func parseCreateNote(val any) (*string, error) {
	if val == nil {
		return nil, nil //nolint:nilnil // optional field
	}
	s, ok := val.(string)
	if !ok {
		return nil, errs.NewValidationError("note must be a string")
	}
	trimmed := strings.TrimSpace(s)
	maxLen := noteMaxChars()
	if len([]rune(trimmed)) > maxLen {
		return nil, errs.NewValidationError(fmt.Sprintf("note is too long (max %d)", maxLen))
	}
	if trimmed == "" {
		return nil, nil //nolint:nilnil // blank optional note normalizes to nil
	}
	return &trimmed, nil
}

func parseUpdateNote(raw map[string]any, out *UpdateCheckInInput) error {
	val, exists := raw["note"]
	if !exists {
		return nil
	}
	out.HasNote = true
	if val == nil {
		out.Note = nil
		return nil
	}
	s, ok := val.(string)
	if !ok {
		return errs.NewValidationError("note must be a string or null")
	}
	trimmed := strings.TrimSpace(s)
	maxLen := noteMaxChars()
	if len([]rune(trimmed)) > maxLen {
		return errs.NewValidationError(fmt.Sprintf("note is too long (max %d)", maxLen))
	}
	if trimmed == "" {
		out.Note = nil
		return nil
	}
	out.Note = &trimmed
	return nil
}

func parseUpdateVisitedAt(raw map[string]any, out *UpdateCheckInInput) error {
	val, exists := raw["visited_at"]
	if !exists {
		return nil
	}
	if val == nil {
		return errs.NewValidationError("visited_at cannot be null")
	}
	parsed, err := parseVisitedAt(val, "visited_at")
	if err != nil {
		return err
	}
	if parsed != nil {
		out.HasVisitedAt = true
		out.VisitedAt = *parsed
	}
	return nil
}

func parseUpdatePhotoDeltas(raw map[string]any, out *UpdateCheckInInput) error {
	addIDs, err := parseOptionalPhotoIDs(raw["add_photo_ids"], "add_photo_ids")
	if err != nil {
		return err
	}
	removeIDs, err := parseOptionalPhotoIDs(raw["remove_photo_ids"], "remove_photo_ids")
	if err != nil {
		return err
	}
	if len(addIDs) > 0 && len(removeIDs) > 0 {
		addSet := make(map[string]struct{}, len(addIDs))
		for _, id := range addIDs {
			addSet[id] = struct{}{}
		}
		for _, id := range removeIDs {
			if _, overlap := addSet[id]; overlap {
				return errs.NewValidationError("add_photo_ids and remove_photo_ids must not overlap")
			}
		}
	}
	out.AddPhotoIDs = addIDs
	out.RemovePhotoIDs = removeIDs
	return nil
}

func parseOptionalPhotoIDs(val any, field string) ([]string, error) {
	if val == nil {
		return nil, nil
	}
	list, ok := val.([]any)
	if !ok {
		return nil, errs.NewValidationError(field + " must be an array of image UUIDs")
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
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func parseOptionalIdempotencyKey(val any) (*string, error) {
	if val == nil {
		return nil, nil //nolint:nilnil // optional field
	}
	s, ok := val.(string)
	if !ok || !validation.IsValidUUID(s) {
		return nil, errs.NewValidationError("idempotency_key (UUID v4 string) required")
	}
	lower := strings.ToLower(s)
	return &lower, nil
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

func revisitWindowHours() int {
	if config.ProductConfig != nil && config.ProductConfig.Checkins.RevisitWindowHours > 0 {
		return config.ProductConfig.Checkins.RevisitWindowHours
	}
	return defaultRevisitWindowHours
}

func feedPageSize() int {
	if config.ProductConfig != nil && config.ProductConfig.Feed.PageSize > 0 {
		return config.ProductConfig.Feed.PageSize
	}
	return defaultFeedPageSize
}
