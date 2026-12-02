package dto

// Coordinates represents a WGS-84 lat/lng pair.
type Coordinates struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

// UserProfile matches web/types/profile-dto.ts UserProfileDto.
type UserProfile struct {
	ID                    string       `json:"id"`
	DisplayName           string       `json:"displayName"`
	AvatarURL             *string      `json:"avatarUrl"`
	CurrentCity           string       `json:"currentCity"`
	CurrentCityName       *string      `json:"currentCityName"`
	LastLocation          *Coordinates `json:"lastLocation"`
	Onboarded             bool         `json:"onboarded"`
	CreatedAt             string       `json:"createdAt"`
	ShowPublicIdentity    bool         `json:"showPublicIdentity"`
	PublicHandle          *string      `json:"publicHandle"`
	IdentityConsentedAt   *string      `json:"identityConsentedAt"`
	PublicHandleChangedAt *string      `json:"publicHandleChangedAt"`
}

// UserProfileStats matches web/types/profile-dto.ts UserProfileStatsDto.
type UserProfileStats struct {
	CafesCount    int `json:"cafesCount"`
	CheckinsCount int `json:"checkinsCount"`
}

// GetProfileResponse is the 200 payload for GET /api/profile.
type GetProfileResponse struct {
	Profile *UserProfile     `json:"profile"`
	Stats   UserProfileStats `json:"stats"`
}

// UpdateProfileResponse is the 200 payload for PATCH /api/profile.
type UpdateProfileResponse struct {
	Profile *UserProfile `json:"profile"`
}

// DeleteAccountResponse is the 200 payload for DELETE /api/profile.
type DeleteAccountResponse struct {
	OK               bool `json:"ok"`
	CheckinsRemoved  int  `json:"checkins_removed"`
	CafesTransferred int  `json:"cafes_transferred"`
}

// UserCafeItem matches web/types/profile-dto.ts UserCafeItemDto.
type UserCafeItem struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	City          string  `json:"city"`
	Cover         *string `json:"cover"`
	LastVisitedAt string  `json:"last_visited_at"`
	CheckinsCount int     `json:"checkins_count"`
	IsCreation    bool    `json:"is_creation"`
	Visibility    string  `json:"visibility"`
}

// UserCafesPage is the 200 payload for GET /api/profile/cafes.
type UserCafesPage struct {
	Items      []UserCafeItem `json:"items"`
	NextCursor *string        `json:"next_cursor"`
}

// UserCheckInItem matches web/types/profile-dto.ts UserCheckInItemDto.
type UserCheckInItem struct {
	ID            string        `json:"id"`
	CafeID        string        `json:"cafe_id"`
	CafeName      string        `json:"cafe_name"`
	CafeCity      string        `json:"cafe_city"`
	CafeIsDeleted bool          `json:"cafe_is_deleted"`
	VisitedAt     string        `json:"visited_at"`
	Scores        CheckInScores `json:"scores"`
	MaxStay       *string       `json:"max_stay"`
	LikesCount    int           `json:"likes_count"`
	Notes         *string       `json:"notes"`
	Photos        []StoredImage `json:"photos"`
	IsCreation    bool          `json:"is_creation"`
}

// UserCheckInsPage is the 200 payload for GET /api/profile/checkins.
type UserCheckInsPage struct {
	Items      []UserCheckInItem `json:"items"`
	NextCursor *string           `json:"next_cursor"`
}

// ProfileIdentityResponse is the 200 payload for PATCH /api/profile/identity.
type ProfileIdentityResponse struct {
	OK                    bool    `json:"ok"`
	ShowPublicIdentity    bool    `json:"showPublicIdentity"`
	PublicHandle          *string `json:"publicHandle"`
	IdentityConsentedAt   *string `json:"identityConsentedAt"`
	PublicHandleChangedAt *string `json:"publicHandleChangedAt"`
}

// ExportCheckIn represents one check-in row in GET /api/profile/export.
type ExportCheckIn struct {
	ID         string        `json:"id"`
	CafeID     string        `json:"cafe_id"`
	VisitedAt  string        `json:"visited_at"`
	Scores     CheckInScores `json:"scores"`
	MaxStay    *string       `json:"max_stay"`
	Note       *string       `json:"note"`
	Photos     []StoredImage `json:"photos"`
	IsCreation bool          `json:"is_creation"`
	LikesCount int           `json:"likes_count"`
	CreatedAt  string        `json:"created_at"`
	UpdatedAt  string        `json:"updated_at"`
	DeletedAt  *string       `json:"deleted_at"`
}

// ExportCafeCreated represents one created cafe row in GET /api/profile/export.
type ExportCafeCreated struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	City       *string `json:"city"`
	Address    *string `json:"address"`
	Lat        float64 `json:"lat"`
	Lng        float64 `json:"lng"`
	Visibility string  `json:"visibility"`
	CreatedAt  string  `json:"created_at"`
}

// ExportNavigation represents one navigation row in GET /api/profile/export.
type ExportNavigation struct {
	ID          string  `json:"id"`
	CafeID      string  `json:"cafe_id"`
	Resolved    bool    `json:"resolved"`
	Outcome     *string `json:"outcome"`
	AskCount    int     `json:"ask_count"`
	LastAskedAt *string `json:"last_asked_at"`
	CreatedAt   string  `json:"created_at"`
}

// ExportCheckInLike represents one check-in like row in GET /api/profile/export.
type ExportCheckInLike struct {
	ID        string `json:"id"`
	CheckinID string `json:"checkin_id"`
	CreatedAt string `json:"created_at"`
}

// ExportImageUploadIntent represents one upload intent row in GET /api/profile/export.
type ExportImageUploadIntent struct {
	ImageUUID string `json:"image_uuid"`
	CreatedAt string `json:"created_at"`
}

// ProfileExportBundle is the JSON download payload for GET /api/profile/export.
type ProfileExportBundle struct {
	ExportedAt         string                    `json:"exported_at"`
	Profile            *UserProfile              `json:"profile"`
	Checkins           []ExportCheckIn           `json:"checkins"`
	CafesCreated       []ExportCafeCreated       `json:"cafes_created"`
	Navigations        []ExportNavigation        `json:"navigations"`
	CheckinLikes       []ExportCheckInLike       `json:"checkin_likes"`
	ImageUploadIntents []ExportImageUploadIntent `json:"image_upload_intents"`
}
