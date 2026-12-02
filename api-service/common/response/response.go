// Package response renders Spec 0011 flat JSON error envelopes and 2xx JSON responses
// using bytedance/sonic via util/json.go.
package response

import (
	"context"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/google/uuid"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/meta"
	"coffeemode-api/util"
)

const contentTypeJSON = "application/json; charset=utf-8"

// ErrorEnvelope is CoffeeMode's Spec 0011 flat JSON error payload.
type ErrorEnvelope struct {
	Error     string         `json:"error"`
	Message   string         `json:"message,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
	RequestID string         `json:"request_id,omitempty"`
}

// BuildErrorEnvelope constructs a Spec 0011 ErrorEnvelope from an *errs.APIError
// and context. On 5xx responses, request_id is always populated (generated if missing).
func BuildErrorEnvelope(ctx context.Context, apiErr *errs.APIError) ErrorEnvelope {
	if apiErr == nil {
		apiErr = errs.ErrInternal
	}
	reqID := meta.GetRequestID(ctx)
	if reqID == "" && apiErr.HTTPStatus >= http.StatusInternalServerError {
		reqID = uuid.NewString()
	}
	return ErrorEnvelope{
		Error:     apiErr.Code,
		Message:   apiErr.Message,
		Details:   apiErr.Details,
		RequestID: reqID,
	}
}

// WriteJSON serializes payload with sonic and writes status + application/json response.
func WriteJSON(c *app.RequestContext, status int, payload any) {
	if payload == nil {
		c.Status(status)
		return
	}
	body, err := util.MarshalToBytes(payload)
	if err != nil {
		fallback, _ := util.MarshalToBytes(ErrorEnvelope{ //nolint:errcheck // static struct always marshals
			Error:     string(errs.CodeInternalError),
			Message:   "failed to encode response",
			RequestID: uuid.NewString(),
		})
		c.Data(http.StatusInternalServerError, contentTypeJSON, fallback)
		return
	}
	c.Data(status, contentTypeJSON, body)
}

// OK writes a 200 JSON response.
func OK(c *app.RequestContext, payload any) {
	WriteJSON(c, http.StatusOK, payload)
}

// Created writes a 201 JSON response.
func Created(c *app.RequestContext, payload any) {
	WriteJSON(c, http.StatusCreated, payload)
}

// NoContent writes a 204 empty response.
func NoContent(c *app.RequestContext) {
	c.Status(http.StatusNoContent)
}

// WriteError writes a Spec 0011 flat JSON error envelope with apiErr.HTTPStatus
// and records apiErr.Code on request LogMetadata when present.
func WriteError(ctx context.Context, c *app.RequestContext, apiErr *errs.APIError) {
	if apiErr == nil {
		apiErr = errs.ErrInternal
	}
	status := apiErr.HTTPStatus
	if status == 0 {
		status = http.StatusInternalServerError
	}
	if md := meta.GetMetadataFromContext(ctx); md != nil {
		md.ErrorCode = apiErr.Code
	}
	env := BuildErrorEnvelope(ctx, apiErr)
	WriteJSON(c, status, env)
}
