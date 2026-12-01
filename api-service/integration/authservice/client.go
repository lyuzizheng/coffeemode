// Package authservice provides the internal HTTP client for CoffeeMode's
// standalone Better Auth container (AUTH_SERVICE_URL).
package authservice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"coffeemode-api/common/logger"
)

const (
	defaultTimeout = 5 * time.Second
	signOutPath    = "/api/auth/sign-out"
)

var (
	// ErrNotConfigured is returned when AUTH_SERVICE_URL is empty.
	ErrNotConfigured = errors.New("auth service URL is not configured")
	// ErrUpstreamStatus is returned when the auth service replies with a non-2xx status.
	ErrUpstreamStatus = errors.New("auth service returned error status")
)

// SignOutRequest carries forwarded headers for Better Auth's sign-out endpoint.
type SignOutRequest struct {
	CookieHeader string
	Origin       string
	ClientIP     string
	UserAgent    string
}

// SignOutResponse captures the upstream status code and Set-Cookie headers.
type SignOutResponse struct {
	StatusCode int
	SetCookies []string
}

// Client defines the outbound HTTP operations against AUTH_SERVICE_URL.
type Client interface {
	SignOut(ctx context.Context, req SignOutRequest) (*SignOutResponse, error)
}

type httpClient struct {
	baseURL string
	client  *http.Client
}

var defaultClient Client

// Init initializes the package-level auth-service client singleton.
func Init(baseURL string) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	defaultClient = NewClient(trimmed, nil)
	if trimmed == "" {
		logger.CtxWarnf(context.Background(), "[integration.authservice] AUTH_SERVICE_URL not configured")
	} else {
		logger.CtxInfof(context.Background(), "[integration.authservice] initialized: base_url=%s", trimmed)
	}
}

// GetClient returns the initialized auth-service Client singleton.
func GetClient() Client {
	return defaultClient
}

// SetClient replaces the package-level Client (intended for unit tests).
func SetClient(c Client) {
	defaultClient = c
}

// NewClient constructs an auth-service Client for baseURL using optional custom http.Client.
func NewClient(baseURL string, custom *http.Client) Client {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	hc := custom
	if hc == nil {
		hc = &http.Client{
			Timeout: defaultTimeout,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &httpClient{
		baseURL: trimmed,
		client:  hc,
	}
}

// SignOut posts to /api/auth/sign-out on the standalone auth service,
// forwarding Cookie, Origin, and client hint headers without following redirects.
func (c *httpClient) SignOut(ctx context.Context, req SignOutRequest) (*SignOutResponse, error) {
	if c.baseURL == "" {
		return nil, ErrNotConfigured
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+signOutPath, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("creating auth sign-out request: %w", err)
	}
	if req.CookieHeader != "" {
		httpReq.Header.Set("Cookie", req.CookieHeader)
	}
	if req.Origin != "" {
		httpReq.Header.Set("Origin", req.Origin)
	}
	if req.ClientIP != "" {
		httpReq.Header.Set("cf-connecting-ip", req.ClientIP)
	}
	if req.UserAgent != "" {
		httpReq.Header.Set("User-Agent", req.UserAgent)
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("calling auth sign-out: %w", err)
	}
	defer func() {
		if _, copyErr := io.Copy(io.Discard, resp.Body); copyErr != nil {
			logger.CtxWarnf(ctx, "[integration.authservice] draining sign-out response body: %v", copyErr)
		}
		if closeErr := resp.Body.Close(); closeErr != nil {
			logger.CtxWarnf(ctx, "[integration.authservice] closing sign-out response body: %v", closeErr)
		}
	}()

	out := &SignOutResponse{
		StatusCode: resp.StatusCode,
		SetCookies: resp.Header.Values("Set-Cookie"),
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return out, fmt.Errorf("%w: %d", ErrUpstreamStatus, resp.StatusCode)
	}
	return out, nil
}
