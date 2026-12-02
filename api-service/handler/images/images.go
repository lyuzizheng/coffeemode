// Package images implements HTTP handlers for /api/images/*.
package images

import (
	"bytes"
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
	serviceimages "coffeemode-api/service/images"
	"coffeemode-api/util"
)

// EmptyRequest is a placeholder for handlers that read request bodies directly.
type EmptyRequest struct{}

var imagesSvc serviceimages.Service

// SetService injects an images Service (intended for unit tests).
func SetService(svc serviceimages.Service) {
	imagesSvc = svc
}

func resolveService() serviceimages.Service {
	if imagesSvc != nil {
		return imagesSvc
	}
	return serviceimages.GetService()
}

// Upload handles POST /api/images/upload.
func Upload(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.ImageUploadResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}

	authCtx := util.CtxGetAuthContext(c)
	if authCtx == nil {
		authCtx = util.GetAuthContext(ctx)
	}
	if authCtx == nil || authCtx.UserID == "" {
		return nil, errs.ErrUnauthorized
	}

	bodyBytes, err := c.Body()
	if err != nil {
		return nil, errs.ErrInvalidBody
	}
	raw := bytes.TrimSpace(bodyBytes)
	if len(raw) == 0 {
		return nil, errs.ErrInvalidBody
	}
	anyVal, err := util.UnmarshalToInterface(raw)
	if err != nil {
		return nil, errs.ErrInvalidBody
	}
	bodyMap, ok := anyVal.(map[string]any)
	if !ok || bodyMap == nil {
		return nil, errs.NewValidationError("size (number, bytes) is required")
	}

	rawSize, exists := bodyMap["size"]
	if !exists {
		return nil, errs.NewValidationError("size (number, bytes) is required")
	}
	sizeFloat, isNum := rawSize.(float64)
	if !isNum {
		return nil, errs.NewValidationError("size must be a positive integer (bytes)")
	}

	sizeBytes, err := serviceimages.ValidateUploadSize(&sizeFloat)
	if err != nil {
		return nil, err
	}

	return svc.RequestUpload(ctx, authCtx.UserID, sizeBytes)
}
