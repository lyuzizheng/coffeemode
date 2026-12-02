// Package enums defines typed string enumerations shared across CoffeeMode API domains.
package enums

// CafeVisibility controls whether a cafe is publicly listed or private to its creator.
type CafeVisibility string

const (
	CafeVisibilityPublic  CafeVisibility = "public"
	CafeVisibilityPrivate CafeVisibility = "private"
)

// IsValid reports whether v is a recognized CafeVisibility value.
func (v CafeVisibility) IsValid() bool {
	return v == CafeVisibilityPublic || v == CafeVisibilityPrivate
}

// NavigationOutcome records the user's response to a navigation return prompt.
type NavigationOutcome string

const (
	NavigationOutcomePending     NavigationOutcome = "pending"
	NavigationOutcomeCheckedIn   NavigationOutcome = "checked_in"
	NavigationOutcomeNotVisited  NavigationOutcome = "not_visited"
	NavigationOutcomeDismissed   NavigationOutcome = "dismissed"
	NavigationOutcomeAutoExpired NavigationOutcome = "auto_expired"
)

// IsValid reports whether o is a recognized NavigationOutcome value.
func (o NavigationOutcome) IsValid() bool {
	switch o {
	case NavigationOutcomePending,
		NavigationOutcomeCheckedIn,
		NavigationOutcomeNotVisited,
		NavigationOutcomeDismissed,
		NavigationOutcomeAutoExpired:
		return true
	default:
		return false
	}
}

// CheckinFeedMode selects the ordering for check-in feeds.
type CheckinFeedMode string

const (
	CheckinFeedModeHelpful CheckinFeedMode = "helpful"
	CheckinFeedModeNewest  CheckinFeedMode = "newest"
)

// IsValid reports whether m is a recognized CheckinFeedMode value.
func (m CheckinFeedMode) IsValid() bool {
	return m == CheckinFeedModeHelpful || m == CheckinFeedModeNewest
}

// CafeSource identifies the upstream provider that originated a cafe record.
type CafeSource string

const (
	CafeSourceManual CafeSource = "manual"
	CafeSourceGoogle CafeSource = "google"
	CafeSourceApple  CafeSource = "apple"
	CafeSourceSeed   CafeSource = "seed"
)

// IsValid reports whether s is a recognized CafeSource value.
func (s CafeSource) IsValid() bool {
	switch s {
	case CafeSourceManual, CafeSourceGoogle, CafeSourceApple, CafeSourceSeed:
		return true
	default:
		return false
	}
}
