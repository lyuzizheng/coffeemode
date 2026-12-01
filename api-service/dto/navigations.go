package dto

// RecordedNavigation is the 201 payload for POST /api/navigations.
type RecordedNavigation struct {
	ID        string `json:"id"`
	Resolved  bool   `json:"resolved"`
	CreatedAt string `json:"created_at"`
}

// NavPromptCafe is the embedded cafe preview in a return-visit prompt.
type NavPromptCafe struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Cover *string `json:"cover"`
}

// NavPromptItem is a single return-visit prompt item (matches web/shared/navigations/prompt.ts).
type NavPromptItem struct {
	ID        string        `json:"id"`
	CreatedAt string        `json:"created_at"`
	Cafe      NavPromptCafe `json:"cafe"`
}

// NavPromptResponse is the 200 payload for GET /api/navigations/prompt.
type NavPromptResponse struct {
	Prompt *NavPromptItem `json:"prompt"`
}

// ResolveNavigationResponse is the 200 payload for POST /api/navigations/:id/resolve.
type ResolveNavigationResponse struct {
	Outcome string `json:"outcome"`
}
