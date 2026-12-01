package dto

// ImageUploadRequest is the request body for POST /api/images/upload.
type ImageUploadRequest struct {
	Size *float64 `json:"size"`
}

// ImageUploadResponse is returned by POST /api/images/upload.
type ImageUploadResponse struct {
	ImageUUID      string            `json:"imageUuid"`
	UploadURL      string            `json:"uploadUrl"`
	UploadHeaders  map[string]string `json:"uploadHeaders"`
	PublicURL      string            `json:"publicUrl"`
	ExpiresAt      string            `json:"expiresAt"`
	MaxUploadBytes int64             `json:"maxUploadBytes"`
	Size           int64             `json:"size"`
}
