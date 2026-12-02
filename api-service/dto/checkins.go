package dto

// CheckInFeedMode identifies the ordering mode for GET /api/cafes/:id/checkins.
type CheckInFeedMode string

const (
	// CheckInFeedModeNewest orders by visited_at DESC, id DESC.
	CheckInFeedModeNewest CheckInFeedMode = "newest"
	// CheckInFeedModeHelpful orders by frozen helpful snapshot score or likes_count DESC.
	CheckInFeedModeHelpful CheckInFeedMode = "helpful"
)

// CreateCheckInResponse is the JSON payload for POST /api/checkins (201 fresh or 200 deduped).
type CreateCheckInResponse struct {
	CheckinID string `json:"checkin_id"`
}

// LastCheckIn represents the caller's latest live check-in at a cafe (GET /api/checkins/last).
type LastCheckIn struct {
	ID        string              `json:"id"`
	Scores    CheckInScores       `json:"scores"`
	MaxStay   *string             `json:"max_stay"`
	Note      *string             `json:"note"`
	Photos    []PublicStoredImage `json:"photos"`
	VisitedAt string              `json:"visited_at"`
}

// LastCheckInResponse is the JSON payload for GET /api/checkins/last.
type LastCheckInResponse struct {
	Checkin            *LastCheckIn `json:"checkin"`
	RevisitWindowHours int          `json:"revisit_window_hours"`
}

// CheckInMutationResponse is the JSON payload for PATCH /api/checkins/:id and DELETE /api/checkins/:id.
type CheckInMutationResponse struct {
	CafeID string `json:"cafe_id"`
}

// ToggleCheckInLikeResponse is the JSON payload for POST /api/checkins/:id/like.
type ToggleCheckInLikeResponse struct {
	Liked      bool `json:"liked"`
	LikesCount int  `json:"likes_count"`
}

// PublicCheckIn is the public check-in item returned by GET /api/cafes/:id/checkins.
type PublicCheckIn struct {
	ID            string              `json:"id"`
	Scores        CheckInScores       `json:"scores"`
	MaxStay       *string             `json:"max_stay"`
	Note          *string             `json:"note"`
	Photos        []PublicStoredImage `json:"photos"`
	LikesCount    int                 `json:"likes_count"`
	LikedByViewer bool                `json:"liked_by_viewer"`
	OwnedByViewer bool                `json:"owned_by_viewer"`
	VisitedAt     string              `json:"visited_at"`
	Author        *PublicAuthor       `json:"author"`
}

// CheckInFeedPage is the paginated response for GET /api/cafes/:id/checkins.
type CheckInFeedPage struct {
	Checkins   []PublicCheckIn `json:"checkins"`
	NextCursor *string         `json:"next_cursor"`
}
