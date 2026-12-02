// Package imageservice provides the outbound HTTP client for CoffeeMode's
// image-service Cloudflare Worker (IMAGE_SERVICE_URL / IMAGE_SERVICE_TOKEN).
package imageservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/meta"
	"coffeemode-api/config"
	"coffeemode-api/util"
)

const (
	defaultWorkerTimeout = 5 * time.Second
	requestIDHeader      = "x-request-id"
	imageTokenHeader     = "x-image-service-token" //nolint:gosec // HTTP header name, not a secret
	maxErrorDrainBytes   = 4096
)

// ErrNotConfigured is returned when IMAGE_SERVICE_URL or IMAGE_SERVICE_TOKEN is unset.
var ErrNotConfigured = errors.New("IMAGE_SERVICE_URL and IMAGE_SERVICE_TOKEN must be set")

// Error represents a sanitized upstream or transport failure from image-service.
type Error struct {
	Message        string
	Status         int
	UpstreamStatus int
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// PresignedURL matches web/shared/images/types.ts PresignedUrl.
type PresignedURL struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// UploadResponse matches POST /v1/images/upload response shape.
type UploadResponse struct {
	ImageUUID      string            `json:"imageUuid"`
	UploadURL      string            `json:"uploadUrl"`
	UploadHeaders  map[string]string `json:"uploadHeaders"`
	PublicURL      string            `json:"publicUrl"`
	ExpiresAt      string            `json:"expiresAt"`
	MaxUploadBytes int64             `json:"maxUploadBytes"`
	Size           int64             `json:"size"`
}

// CompleteRequest matches POST /v1/images/complete request shape.
type CompleteRequest struct {
	ImageUUID  string `json:"imageUuid"`
	TargetType string `json:"targetType"`
	TargetID   string `json:"targetId"`
	UserID     string `json:"userId,omitempty"`
}

// VariantURLs holds public URLs or R2 object keys for the 3 image variants.
type VariantURLs struct {
	Original  string `json:"original"`
	Card      string `json:"card"`
	Thumbnail string `json:"thumbnail"`
}

// CompleteResponse matches POST /v1/images/complete response shape.
type CompleteResponse struct {
	ImageUUID   string       `json:"imageUuid"`
	Original    PresignedURL `json:"original"`
	OriginalPut PresignedURL `json:"originalPut"`
	Card        PresignedURL `json:"card"`
	Thumbnail   PresignedURL `json:"thumbnail"`
	PublicURLs  VariantURLs  `json:"publicUrls"`
	Keys        VariantURLs  `json:"keys"`
}

// DeleteRequest matches POST /v1/images/delete request shape.
type DeleteRequest struct {
	ImageUUID    string `json:"imageUuid"`
	UserID       string `json:"userId,omitempty"`
	KeepOriginal bool   `json:"keepOriginal,omitempty"`
}

// Client defines outbound HTTP operations against image-service.
type Client interface {
	RequestUploadURL(ctx context.Context, sizeBytes int64) (*UploadResponse, error)
	GetProcessURLs(ctx context.Context, req CompleteRequest) (*CompleteResponse, error)
	DeleteImageVariants(ctx context.Context, imageUUID string, keepOriginal bool) error
}

type httpClient struct {
	baseURL string
	token   string
	client  *http.Client
}

var defaultClient Client

// Init initializes the package-level image-service client singleton.
func Init(baseURL, token string) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	timeout := workerTimeout()
	defaultClient = NewClient(trimmed, strings.TrimSpace(token), &http.Client{Timeout: timeout})
	if trimmed == "" || strings.TrimSpace(token) == "" {
		logger.CtxWarnf(context.Background(), "[integration.imageservice] IMAGE_SERVICE_URL or IMAGE_SERVICE_TOKEN not configured")
	} else {
		logger.CtxInfof(context.Background(), "[integration.imageservice] initialized: base_url=%s timeout=%s", trimmed, timeout)
	}
}

// GetClient returns the initialized image-service Client singleton.
func GetClient() Client {
	return defaultClient
}

// SetClient replaces the package-level Client (intended for unit tests).
func SetClient(c Client) {
	defaultClient = c
}

// NewClient constructs an image-service Client.
func NewClient(baseURL, token string, custom *http.Client) Client {
	hc := custom
	if hc == nil {
		hc = &http.Client{Timeout: workerTimeout()}
	}
	return &httpClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		client:  hc,
	}
}

func workerTimeout() time.Duration {
	if config.ProductConfig != nil && config.ProductConfig.Images.WorkerTimeoutMs > 0 {
		return time.Duration(config.ProductConfig.Images.WorkerTimeoutMs) * time.Millisecond
	}
	return defaultWorkerTimeout
}

func (c *httpClient) RequestUploadURL(ctx context.Context, sizeBytes int64) (*UploadResponse, error) {
	payload := struct {
		Size int64 `json:"size"`
	}{Size: sizeBytes}
	var out UploadResponse
	if err := c.doJSON(ctx, "upload", "/v1/images/upload", payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *httpClient) GetProcessURLs(ctx context.Context, req CompleteRequest) (*CompleteResponse, error) {
	var out CompleteResponse
	if err := c.doJSON(ctx, "complete", "/v1/images/complete", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *httpClient) DeleteImageVariants(ctx context.Context, imageUUID string, keepOriginal bool) error {
	payload := DeleteRequest{
		ImageUUID:    imageUUID,
		KeepOriginal: keepOriginal,
	}
	return c.doJSON(ctx, "delete", "/v1/images/delete", payload, nil)
}

func (c *httpClient) doJSON(ctx context.Context, endpoint, path string, body any, target any) error {
	if c.baseURL == "" || c.token == "" {
		return ErrNotConfigured
	}

	reqID := meta.GetRequestID(ctx)
	if reqID == "" {
		reqID = uuid.NewString()
	}

	raw, err := util.MarshalToBytes(body)
	if err != nil {
		return fmt.Errorf("marshaling image-service %s request: %w", endpoint, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("creating image-service %s request: %w", endpoint, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(imageTokenHeader, c.token)
	req.Header.Set(requestIDHeader, reqID)

	resp, err := c.client.Do(req)
	if err != nil {
		logger.CtxError(ctx, "image-service transport error",
			zap.String("route", "image-service "+endpoint),
			zap.String("request_id", reqID),
			zap.Int("status", http.StatusBadGateway),
			zap.String("code", string(errs.CodeUpstreamError)),
			zap.Error(err),
		)
		return &Error{Message: "Image service unavailable", Status: http.StatusBadGateway}
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorDrainBytes)) //nolint:errcheck // best-effort drain
		if closeErr := resp.Body.Close(); closeErr != nil {
			logger.CtxWarnf(ctx, "[integration.imageservice] closing response body: %v", closeErr)
		}
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return classifyUpstreamError(ctx, endpoint, resp.StatusCode, reqID)
	}

	if target == nil {
		return nil
	}

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		logger.CtxError(ctx, "image-service read error",
			zap.String("route", "image-service "+endpoint),
			zap.String("request_id", reqID),
			zap.Int("status", http.StatusBadGateway),
			zap.String("code", string(errs.CodeUpstreamError)),
			zap.Error(err),
		)
		return &Error{Message: "Image service unavailable", Status: http.StatusBadGateway}
	}
	if err := util.Unmarshal(respBytes, target); err != nil {
		logger.CtxError(ctx, "image-service decode error",
			zap.String("route", "image-service "+endpoint),
			zap.String("request_id", reqID),
			zap.Int("status", http.StatusBadGateway),
			zap.String("code", string(errs.CodeUpstreamError)),
			zap.Error(err),
		)
		return &Error{Message: "Image service unavailable", Status: http.StatusBadGateway}
	}
	return nil
}

func classifyUpstreamError(ctx context.Context, endpoint string, upstreamStatus int, reqID string) *Error {
	effectiveStatus := errs.SanitizePassthroughStatus(upstreamStatus)
	var msg string
	switch effectiveStatus {
	case http.StatusNotFound:
		msg = "Image not found"
	case http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		msg = "Image rejected by the image service"
	default:
		msg = "Image service unavailable"
	}

	fields := []zap.Field{
		zap.String("route", "image-service "+endpoint),
		zap.String("request_id", reqID),
		zap.Int("upstream_status", upstreamStatus),
		zap.Int("status", effectiveStatus),
	}
	if effectiveStatus >= http.StatusInternalServerError {
		fields = append(fields, zap.String("code", string(errs.CodeUpstreamError)))
	}
	logger.CtxError(ctx, "image-service upstream error", fields...)

	return &Error{
		Message:        msg,
		Status:         effectiveStatus,
		UpstreamStatus: upstreamStatus,
	}
}
