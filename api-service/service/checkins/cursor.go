package checkins

import (
	"encoding/base64"
	"math"
	"time"

	"coffeemode-api/common/errs"
	dalcheckins "coffeemode-api/dal/checkins"
	"coffeemode-api/dto"
	"coffeemode-api/util"
	"coffeemode-api/util/validation"
)

const invalidFeedCursorMsg = "cursor is invalid or was issued for another mode"

// FeedCursorPayload is the mode-bound keyset pagination token for GET /api/cafes/:id/checkins.
// Matches web/lib/discovery/feed-cursor.ts FeedCursorV1 | FeedCursorV2 1:1.
type FeedCursorPayload struct {
	V         int                 `json:"v"`
	Mode      dto.CheckInFeedMode `json:"mode"`
	Likes     *int                `json:"likes,omitempty"`
	Run       string              `json:"run,omitempty"`
	Score     *float64            `json:"score,omitempty"`
	VisitedAt string              `json:"visited_at"`
	ID        string              `json:"id"`
}

// EncodeFeedCursor encodes payload as a base64url (unpadded) JSON token.
func EncodeFeedCursor(payload FeedCursorPayload) (string, error) {
	raw, err := util.MarshalToBytes(payload)
	if err != nil {
		return "", errs.ErrInternal
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeFeedCursor decodes and strictly validates a base64url cursor token against mode.
func DecodeFeedCursor(raw string, mode dto.CheckInFeedMode) (*dalcheckins.FeedCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, errs.NewValidationError(invalidFeedCursorMsg)
	}
	val, err := util.UnmarshalToInterface(decoded)
	if err != nil {
		return nil, errs.NewValidationError(invalidFeedCursorMsg)
	}
	m, ok := val.(map[string]any)
	if !ok || m == nil {
		return nil, errs.NewValidationError(invalidFeedCursorMsg)
	}

	cursorMode, ok := m["mode"].(string)
	if !ok || dto.CheckInFeedMode(cursorMode) != mode {
		return nil, errs.NewValidationError(invalidFeedCursorMsg)
	}

	verFloat, ok := m["v"].(float64)
	if !ok || math.Trunc(verFloat) != verFloat {
		return nil, errs.NewValidationError(invalidFeedCursorMsg)
	}

	switch int(verFloat) {
	case 2:
		return decodeFeedCursorV2(m, mode)
	case 1:
		return decodeFeedCursorV1(m, mode)
	default:
		return nil, errs.NewValidationError(invalidFeedCursorMsg)
	}
}

func decodeFeedCursorV2(m map[string]any, mode dto.CheckInFeedMode) (*dalcheckins.FeedCursor, error) {
	if mode != dto.CheckInFeedModeHelpful {
		return nil, errs.NewValidationError(invalidFeedCursorMsg)
	}
	runID, okRun := m["run"].(string)
	score, okScore := m["score"].(float64)
	visitedAt, id, okBase := parseCursorBase(m)
	if !okRun || !validation.IsValidUUID(runID) || !okScore || !validation.IsFinite(score) || score < 0 || !okBase {
		return nil, errs.NewValidationError(invalidFeedCursorMsg)
	}
	return &dalcheckins.FeedCursor{
		Version:   2,
		Run:       runID,
		Score:     score,
		VisitedAt: visitedAt,
		ID:        id,
	}, nil
}

func decodeFeedCursorV1(m map[string]any, mode dto.CheckInFeedMode) (*dalcheckins.FeedCursor, error) {
	visitedAt, id, okBase := parseCursorBase(m)
	if !okBase {
		return nil, errs.NewValidationError(invalidFeedCursorMsg)
	}
	var likesPtr *int
	if mode == dto.CheckInFeedModeHelpful {
		likesFloat, okLikes := m["likes"].(float64)
		if !okLikes || !validation.IsFinite(likesFloat) || math.Trunc(likesFloat) != likesFloat || likesFloat < 0 {
			return nil, errs.NewValidationError(invalidFeedCursorMsg)
		}
		v := int(likesFloat)
		likesPtr = &v
	}
	return &dalcheckins.FeedCursor{
		Version:   1,
		Likes:     likesPtr,
		VisitedAt: visitedAt,
		ID:        id,
	}, nil
}

func parseCursorBase(m map[string]any) (time.Time, string, bool) {
	visitedRaw, okTS := m["visited_at"].(string)
	id, okID := m["id"].(string)
	if !okTS || !okID || !validation.IsValidUUID(id) {
		return time.Time{}, "", false
	}
	parsedTS, err := validation.ParseStrictISO8601(visitedRaw)
	if err != nil {
		return time.Time{}, "", false
	}
	return parsedTS.UTC(), id, true
}
