// Package turnstile provides fail-closed Cloudflare Turnstile server-side
// verification (matching web/lib/security/turnstile.ts 1:1).
package turnstile

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"coffeemode-api/common/logger"
	"coffeemode-api/util"
)

const (
	// DefaultSiteverifyURL is Cloudflare Turnstile's production siteverify endpoint.
	DefaultSiteverifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	// ActionPlacesResolve is the widget action for POST /api/places/resolve.
	ActionPlacesResolve = "places-resolve"

	maxTokenLength     = 2048
	siteverifyTimeout  = 10 * time.Second
	maxErrorDrainBytes = 4096
)

// Failure codes matching web/lib/security/turnstile.ts.
const (
	CodeRequired      = "turnstile_required"
	CodeRejected      = "turnstile_rejected"
	CodeUnavailable   = "turnstile_unavailable"
	CodeNotConfigured = "turnstile_not_configured"
)

// Result represents the outcome of verifying a Turnstile token.
type Result struct {
	OK      bool
	Code    string
	Message string
}

// Config configures the Turnstile verifier.
type Config struct {
	SecretKey     string
	IsProduction  bool
	SiteURL       string
	AllowedHosts  []string
	SiteverifyURL string
}

// Client verifies Turnstile tokens fail-closed.
type Client interface {
	Verify(ctx context.Context, token, remoteIP, action string) Result
}

type siteverifyResponse struct {
	Success  bool   `json:"success"`
	Action   string `json:"action"`
	Hostname string `json:"hostname"`
}

type httpClient struct {
	secretKey         string
	isProduction      bool
	siteverifyURL     string
	expectedHostnames map[string]struct{}
	client            *http.Client
}

var defaultClient Client

// Init initializes the package-level Turnstile client singleton.
func Init(cfg Config) {
	defaultClient = NewClient(cfg, nil)
	if strings.TrimSpace(cfg.SecretKey) == "" {
		logger.CtxWarnf(context.Background(), "[integration.turnstile] TURNSTILE_SECRET_KEY not configured (is_production=%v)", cfg.IsProduction)
	} else {
		logger.CtxInfof(context.Background(), "[integration.turnstile] initialized (is_production=%v)", cfg.IsProduction)
	}
}

// GetClient returns the initialized Turnstile Client singleton.
func GetClient() Client {
	return defaultClient
}

// SetClient replaces the package-level Client (intended for unit tests).
func SetClient(c Client) {
	defaultClient = c
}

// NewClient constructs a Turnstile verifier Client.
func NewClient(cfg Config, custom *http.Client) Client {
	hc := custom
	if hc == nil {
		hc = &http.Client{Timeout: siteverifyTimeout}
	}
	verifyURL := strings.TrimSpace(cfg.SiteverifyURL)
	if verifyURL == "" {
		verifyURL = DefaultSiteverifyURL
	}
	return &httpClient{
		secretKey:         strings.TrimSpace(cfg.SecretKey),
		isProduction:      cfg.IsProduction,
		siteverifyURL:     verifyURL,
		expectedHostnames: buildExpectedHostnames(cfg.SiteURL, cfg.AllowedHosts),
		client:            hc,
	}
}

// Verify checks token against Cloudflare Turnstile siteverify. Never throws;
// every failure mode resolves to Result{OK: false} so callers map it to 403.
func (c *httpClient) Verify(ctx context.Context, token, remoteIP, action string) Result {
	if c.secretKey == "" {
		if c.isProduction {
			return Result{
				OK:      false,
				Code:    CodeNotConfigured,
				Message: "bot verification is not configured",
			}
		}
		logger.CtxWarnf(ctx, "[turnstile] TURNSTILE_SECRET_KEY unset — skipping verification outside production")
		return Result{OK: true}
	}

	if token == "" || len(token) > maxTokenLength {
		return Result{
			OK:      false,
			Code:    CodeRequired,
			Message: "bot verification required, please retry",
		}
	}

	if action == "" {
		action = ActionPlacesResolve
	}

	res, ok := c.callSiteverify(ctx, token, remoteIP)
	if !ok {
		return Result{
			OK:      false,
			Code:    CodeUnavailable,
			Message: "bot verification unavailable, please retry",
		}
	}

	hostname := strings.ToLower(strings.TrimSpace(res.Hostname))
	_, hostAllowed := c.expectedHostnames[hostname]
	if !res.Success || res.Action != action || !hostAllowed {
		return Result{
			OK:      false,
			Code:    CodeRejected,
			Message: "bot verification failed, please retry",
		}
	}
	return Result{OK: true}
}

func (c *httpClient) callSiteverify(ctx context.Context, token, remoteIP string) (siteverifyResponse, bool) {
	form := url.Values{}
	form.Set("secret", c.secretKey)
	form.Set("response", token)
	if ip := strings.TrimSpace(remoteIP); ip != "" {
		form.Set("remoteip", ip)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.siteverifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return siteverifyResponse{}, false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.client.Do(req)
	if err != nil {
		return siteverifyResponse{}, false
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorDrainBytes)) //nolint:errcheck // best-effort drain
		_ = resp.Body.Close()                                                     //nolint:errcheck // best-effort close
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return siteverifyResponse{}, false
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return siteverifyResponse{}, false
	}
	var parsed siteverifyResponse
	if err := util.Unmarshal(raw, &parsed); err != nil {
		return siteverifyResponse{}, false
	}
	return parsed, true
}

func buildExpectedHostnames(siteURL string, allowedHosts []string) map[string]struct{} {
	names := make(map[string]struct{}, len(allowedHosts)+1)
	addHostEntry(names, siteURL)
	for _, entry := range allowedHosts {
		addHostEntry(names, entry)
	}
	if len(names) == 0 {
		names["localhost"] = struct{}{}
		names["127.0.0.1"] = struct{}{}
	}
	return names
}

func addHostEntry(names map[string]struct{}, raw string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	if strings.Contains(trimmed, "://") || strings.HasPrefix(trimmed, "//") {
		parseTarget := trimmed
		if strings.HasPrefix(trimmed, "//") {
			parseTarget = "http:" + trimmed
		}
		if u, err := url.Parse(parseTarget); err == nil && u.Hostname() != "" {
			names[strings.ToLower(u.Hostname())] = struct{}{}
		}
		return
	}
	if u, err := url.Parse("http://" + trimmed); err == nil && u.Hostname() != "" {
		names[strings.ToLower(u.Hostname())] = struct{}{}
	}
}
