// Package handler provides generic Hertz handler wrappers and unified Spec 0011 error mapping.
package handler

import (
	"context"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/response"
)

// GenericHandlerFunc handles a bound request without needing *app.RequestContext.
type GenericHandlerFunc[Req any, Resp any] func(context.Context, *Req) (*Resp, error)

// GenericCustomHandlerFunc handles a bound request with direct access to *app.RequestContext.
type GenericCustomHandlerFunc[Req any, Resp any] func(context.Context, *app.RequestContext, *Req) (*Resp, error)

func wrapHandlerCommon[Req any, Resp any](
	ctx context.Context,
	c *app.RequestContext,
	successStatus int,
	fn func(context.Context, *app.RequestContext, *Req) (*Resp, error),
) {
	var req Req
	if err := c.BindAndValidate(&req); err != nil {
		logger.CtxWarnf(ctx, "[handler] request bind/validate failed: path=%s err=%v", c.Path(), err)
		response.WriteError(ctx, c, errs.ErrInvalidInput)
		return
	}

	resp, err := fn(ctx, c, &req)
	if err != nil {
		mapped := MapServiceError(err)
		apiErr := errs.APIErrorOf(mapped)
		if apiErr == nil {
			apiErr = errs.ErrInternal
		}
		if apiErr.HTTPStatus >= http.StatusInternalServerError {
			logger.CtxErrorf(ctx, "[handler] server error: path=%s code=%s status=%d err=%v",
				c.Path(), apiErr.Code, apiErr.HTTPStatus, err)
		} else {
			logger.CtxWarnf(ctx, "[handler] client error: path=%s code=%s status=%d msg=%s",
				c.Path(), apiErr.Code, apiErr.HTTPStatus, apiErr.Message)
		}
		response.WriteError(ctx, c, apiErr)
		return
	}

	response.WriteJSON(c, successStatus, resp)
}

// WrapHandler wraps a GenericHandlerFunc into a Hertz app.HandlerFunc returning 200 OK.
func WrapHandler[Req any, Resp any](fn GenericHandlerFunc[Req, Resp]) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		wrapHandlerCommon(ctx, c, http.StatusOK, func(ctx context.Context, _ *app.RequestContext, req *Req) (*Resp, error) {
			return fn(ctx, req)
		})
	}
}

// WrapCustomHandler wraps a GenericCustomHandlerFunc into a Hertz app.HandlerFunc returning 200 OK.
func WrapCustomHandler[Req any, Resp any](fn GenericCustomHandlerFunc[Req, Resp]) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		wrapHandlerCommon(ctx, c, http.StatusOK, fn)
	}
}

// WrapCreatedHandler wraps a GenericCustomHandlerFunc into a Hertz app.HandlerFunc returning 201 Created.
func WrapCreatedHandler[Req any, Resp any](fn GenericCustomHandlerFunc[Req, Resp]) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		wrapHandlerCommon(ctx, c, http.StatusCreated, fn)
	}
}
