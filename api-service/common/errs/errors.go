// Package errs defines CoffeeMode's Spec 0011 API error registry and typed
// APIError values. Machine error codes and canonical HTTP statuses match
// web/shared/errors.ts 1:1.
package errs

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrorCode is the machine-readable error code clients branch on (Spec 0011 D3).
type ErrorCode string

// Registered error codes matching web/shared/errors.ts.
const (
	// auth
	CodeUnauthorized          ErrorCode = "unauthorized"
	CodeForbidden             ErrorCode = "forbidden"
	CodeForbiddenOrigin       ErrorCode = "forbidden_origin"
	CodeBotVerificationFailed ErrorCode = "bot_verification_failed"
	CodeInvalidProvider       ErrorCode = "invalid_provider"
	CodeProviderStartFailed   ErrorCode = "provider_start_failed"
	CodeSignoutFailed         ErrorCode = "signout_failed"
	CodeNotConfigured         ErrorCode = "not_configured"
	CodeBetaNotAllowed        ErrorCode = "beta_not_allowed"

	// request
	CodeInvalidRequest       ErrorCode = "invalid_request"
	CodeInvalidBody          ErrorCode = "invalid_body"
	CodeInvalidLimit         ErrorCode = "invalid_limit"
	CodeInvalidCursor        ErrorCode = "invalid_cursor"
	CodeCursorVersionExpired ErrorCode = "cursor_version_expired"
	CodeRateLimited          ErrorCode = "rate_limited"
	CodeEmptyPatch           ErrorCode = "empty_patch"

	// server
	CodeInternalError ErrorCode = "internal_error"
	CodeUpstreamError ErrorCode = "upstream_error"
	CodeDBUnavailable ErrorCode = "db_unavailable"

	// resource
	CodeNotFound ErrorCode = "not_found"

	// profile
	CodeProfileNotFound        ErrorCode = "profile_not_found"
	CodeInvalidHandle          ErrorCode = "invalid_handle"
	CodeHandleTaken            ErrorCode = "handle_taken"
	CodeHandleChangeTooSoon    ErrorCode = "handle_change_too_soon"
	CodeInvalidDisplayName     ErrorCode = "invalid_display_name"
	CodeDisplayNameLength      ErrorCode = "display_name_length"
	CodeInvalidCurrentCity     ErrorCode = "invalid_current_city"
	CodeInvalidCurrentCityName ErrorCode = "invalid_current_city_name"
	CodeInvalidLastLocation    ErrorCode = "invalid_last_location"
	CodeInvalidOnboarded       ErrorCode = "invalid_onboarded"
	CodeInvalidLocation        ErrorCode = "invalid_location"

	// cafe
	CodeCafeExists           ErrorCode = "cafe_exists"
	CodeCafeHasOtherCheckins ErrorCode = "cafe_has_other_checkins"

	// checkin
	CodeDuplicateCheckin  ErrorCode = "duplicate_checkin"
	CodeSelfLikeForbidden ErrorCode = "self_like_forbidden"
	CodeInvalidPhotos     ErrorCode = "invalid_photos"

	// places
	CodeInvalidMapsURL ErrorCode = "invalid_maps_url"
	CodePOIService     ErrorCode = "poi_service"

	// images
	CodeImageServiceError ErrorCode = "image_service_error"
	CodeSizeExceeded      ErrorCode = "size_exceeded"

	// mapkit
	CodeMapKitNotConfigured ErrorCode = "mapkit_not_configured"
	CodeMapKitTokenError    ErrorCode = "mapkit_token_error" //nolint:gosec // error code identifier, not a credential

	// poi-worker
	CodeUnresolvable    ErrorCode = "unresolvable"
	CodeInvalidUpstream ErrorCode = "invalid_upstream"
)

// ErrorCodeEntry describes a registered error code's canonical HTTP status and domain.
// Passthrough codes (poi_service, image_service_error) set Passthrough=true and default to 502.
type ErrorCodeEntry struct {
	Status      int
	Passthrough bool
	Domain      string
}

var registry = map[ErrorCode]ErrorCodeEntry{
	// auth
	CodeUnauthorized:          {Status: http.StatusUnauthorized, Domain: "auth"},
	CodeForbidden:             {Status: http.StatusForbidden, Domain: "auth"},
	CodeForbiddenOrigin:       {Status: http.StatusForbidden, Domain: "auth"},
	CodeBotVerificationFailed: {Status: http.StatusForbidden, Domain: "auth"},
	CodeInvalidProvider:       {Status: http.StatusBadRequest, Domain: "auth"},
	CodeProviderStartFailed:   {Status: http.StatusInternalServerError, Domain: "auth"},
	CodeSignoutFailed:         {Status: http.StatusInternalServerError, Domain: "auth"},
	CodeNotConfigured:         {Status: http.StatusServiceUnavailable, Domain: "auth"},
	CodeBetaNotAllowed:        {Status: http.StatusForbidden, Domain: "auth"},

	// request
	CodeInvalidRequest:       {Status: http.StatusBadRequest, Domain: "request"},
	CodeInvalidBody:          {Status: http.StatusBadRequest, Domain: "request"},
	CodeInvalidLimit:         {Status: http.StatusBadRequest, Domain: "request"},
	CodeInvalidCursor:        {Status: http.StatusBadRequest, Domain: "request"},
	CodeCursorVersionExpired: {Status: http.StatusGone, Domain: "request"},
	CodeRateLimited:          {Status: http.StatusTooManyRequests, Domain: "request"},
	CodeEmptyPatch:           {Status: http.StatusBadRequest, Domain: "request"},

	// server
	CodeInternalError: {Status: http.StatusInternalServerError, Domain: "server"},
	CodeUpstreamError: {Status: http.StatusBadGateway, Domain: "server"},
	CodeDBUnavailable: {Status: http.StatusServiceUnavailable, Domain: "server"},

	// resource
	CodeNotFound: {Status: http.StatusNotFound, Domain: "resource"},

	// profile
	CodeProfileNotFound:        {Status: http.StatusNotFound, Domain: "profile"},
	CodeInvalidHandle:          {Status: http.StatusBadRequest, Domain: "profile"},
	CodeHandleTaken:            {Status: http.StatusConflict, Domain: "profile"},
	CodeHandleChangeTooSoon:    {Status: http.StatusUnprocessableEntity, Domain: "profile"},
	CodeInvalidDisplayName:     {Status: http.StatusUnprocessableEntity, Domain: "profile"},
	CodeDisplayNameLength:      {Status: http.StatusUnprocessableEntity, Domain: "profile"},
	CodeInvalidCurrentCity:     {Status: http.StatusUnprocessableEntity, Domain: "profile"},
	CodeInvalidCurrentCityName: {Status: http.StatusUnprocessableEntity, Domain: "profile"},
	CodeInvalidLastLocation:    {Status: http.StatusUnprocessableEntity, Domain: "profile"},
	CodeInvalidOnboarded:       {Status: http.StatusUnprocessableEntity, Domain: "profile"},
	CodeInvalidLocation:        {Status: http.StatusBadRequest, Domain: "profile"},

	// cafe
	CodeCafeExists:           {Status: http.StatusConflict, Domain: "cafe"},
	CodeCafeHasOtherCheckins: {Status: http.StatusConflict, Domain: "cafe"},

	// checkin
	CodeDuplicateCheckin:  {Status: http.StatusConflict, Domain: "checkin"},
	CodeSelfLikeForbidden: {Status: http.StatusForbidden, Domain: "checkin"},
	CodeInvalidPhotos:     {Status: http.StatusUnprocessableEntity, Domain: "checkin"},

	// places
	CodeInvalidMapsURL: {Status: http.StatusBadRequest, Domain: "places"},
	CodePOIService:     {Status: http.StatusBadGateway, Passthrough: true, Domain: "places"},

	// images
	CodeImageServiceError: {Status: http.StatusBadGateway, Passthrough: true, Domain: "images"},
	CodeSizeExceeded:      {Status: http.StatusRequestEntityTooLarge, Domain: "images"},

	// mapkit
	CodeMapKitNotConfigured: {Status: http.StatusServiceUnavailable, Domain: "mapkit"},
	CodeMapKitTokenError:    {Status: http.StatusInternalServerError, Domain: "mapkit"},

	// poi-worker
	CodeUnresolvable:    {Status: http.StatusUnprocessableEntity, Domain: "poi-worker"},
	CodeInvalidUpstream: {Status: http.StatusBadGateway, Domain: "poi-worker"},
}

// APIError is the typed error returned across service and handler layers.
type APIError struct {
	Code       string
	Message    string
	HTTPStatus int
	Details    map[string]any
}

// Error implements the error interface.
func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return e.Code
}

// WithDetails returns a shallow copy of APIError with Details attached.
func (e *APIError) WithDetails(details map[string]any) *APIError {
	if e == nil {
		return nil
	}
	cp := *e
	cp.Details = details
	return &cp
}

// IsRegistered reports whether code is present in the Spec 0011 registry.
func IsRegistered(code ErrorCode) bool {
	_, ok := registry[code]
	return ok
}

// DefaultStatus returns the canonical HTTP status for code (502 for passthrough
// codes, 500 for unregistered codes).
func DefaultStatus(code ErrorCode) int {
	if entry, ok := registry[code]; ok {
		return entry.Status
	}
	return http.StatusInternalServerError
}

// SanitizePassthroughStatus clamps upstream worker statuses to {404, 413, 422}
// and maps everything else to 502 (Spec 0011 D3/D8).
func SanitizePassthroughStatus(upstreamStatus int) int {
	switch upstreamStatus {
	case http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return upstreamStatus
	default:
		return http.StatusBadGateway
	}
}

// New constructs an APIError for a registered ErrorCode using its canonical HTTP status.
func New(code ErrorCode, message string) *APIError {
	return &APIError{
		Code:       string(code),
		Message:    message,
		HTTPStatus: DefaultStatus(code),
	}
}

// NewWithStatus constructs an APIError with an explicit HTTP status (e.g. passthrough codes).
func NewWithStatus(code ErrorCode, message string, status int) *APIError {
	return &APIError{
		Code:       string(code),
		Message:    message,
		HTTPStatus: status,
	}
}

// NewNotFoundError constructs a not_found APIError for the given resource name.
func NewNotFoundError(resource string) *APIError {
	msg := "resource not found"
	if resource != "" {
		msg = fmt.Sprintf("%s not found", resource)
	}
	return New(CodeNotFound, msg)
}

// NewValidationError constructs an invalid_request APIError with a message.
func NewValidationError(message string) *APIError {
	return New(CodeInvalidRequest, message)
}

// APIErrorOf extracts an *APIError from err via errors.As, or returns nil.
func APIErrorOf(err error) *APIError {
	if err == nil {
		return nil
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return nil
}

// Common sentinel APIErrors.
var (
	ErrUnauthorized  = New(CodeUnauthorized, "unauthorized")
	ErrForbidden     = New(CodeForbidden, "forbidden")
	ErrInvalidInput  = New(CodeInvalidRequest, "invalid request")
	ErrInvalidBody   = New(CodeInvalidBody, "invalid request body")
	ErrNotFound      = New(CodeNotFound, "not found")
	ErrInternal      = New(CodeInternalError, "internal server error")
	ErrDatabase      = New(CodeInternalError, "database error")
	ErrDBUnavailable = New(CodeDBUnavailable, "database unavailable")
	ErrRateLimited   = New(CodeRateLimited, "rate limit exceeded")
)
