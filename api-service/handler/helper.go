package handler

import (
	"context"

	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
)

// HandleServiceCallWithReq executes a service call, logging and mapping any error.
func HandleServiceCallWithReq[Req any, Resp any](
	ctx context.Context,
	op string,
	req *Req,
	call func(context.Context, *Req) (*Resp, error),
) (*Resp, error) {
	resp, err := call(ctx, req)
	if err != nil {
		logger.CtxError(ctx, op+" failed", zap.Error(err))
		return nil, MapServiceError(err)
	}
	return resp, nil
}

// MapServiceError normalizes any service-layer error into a typed *errs.APIError.
func MapServiceError(err error) error {
	if err == nil {
		return nil
	}
	if errs.APIErrorOf(err) != nil {
		return err
	}
	return errs.ErrInternal
}
