package middleware

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/response"
	"coffeemode-api/config"
)

var localhostHostnames = map[string]struct{}{
	"localhost": {},
	"127.0.0.1": {},
	"::1":       {},
	"[::1]":     {},
}

// OriginMiddleware enforces CSRF same-origin validation on mutating HTTP methods
// (POST, PUT, PATCH, DELETE) using config.AppConfig.SiteURL and AllowedHosts.
func OriginMiddleware() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		siteURL := ""
		var allowedHosts []string
		if config.AppConfig != nil {
			// In non-production with no explicit ALLOWED_HOSTS and only the default
			// localhost SiteURL, leave allowedHosts empty so ephemeral localhost /
			// 127.0.0.1 ports (dev/E2E) are permitted while non-local origins still 403.
			if config.AppConfig.IsProduction() ||
				len(config.AppConfig.AllowedHosts) > 0 ||
				parseOriginHost(config.AppConfig.SiteURL) != "localhost:3000" {
				siteURL = config.AppConfig.SiteURL
			}
			allowedHosts = config.AppConfig.AllowedHosts
		}
		if !isMutatingMethod(string(c.Method())) {
			c.Next(ctx)
			return
		}
		if !IsSameOrigin(c, buildAllowedHosts(siteURL, allowedHosts)) {
			response.WriteError(ctx, c, errs.New(errs.CodeForbiddenOrigin, "cross-origin request forbidden"))
			c.Abort()
			return
		}
		c.Next(ctx)
	}
}

// NewOriginMiddleware constructs a CSRF same-origin middleware with explicit
// siteURL and allowedHosts (intended for unit tests and explicit configuration).
func NewOriginMiddleware(siteURL string, allowedHosts []string) app.HandlerFunc {
	allowed := buildAllowedHosts(siteURL, allowedHosts)
	return func(ctx context.Context, c *app.RequestContext) {
		if !isMutatingMethod(string(c.Method())) {
			c.Next(ctx)
			return
		}
		if !IsSameOrigin(c, allowed) {
			response.WriteError(ctx, c, errs.New(errs.CodeForbiddenOrigin, "cross-origin request forbidden"))
			c.Abort()
			return
		}
		c.Next(ctx)
	}
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// IsSameOrigin mirrors web/lib/security/origin.ts isSameOrigin:
//  1. Reject if Sec-Fetch-Site == "cross-site".
//  2. Validate Origin against request Host (never X-Forwarded-Host) and allowedHosts.
//  3. Fall back to Referer when Origin is absent.
//  4. Allow requests without Origin/Referer and not Sec-Fetch-Site: cross-site.
func IsSameOrigin(c *app.RequestContext, allowedHosts map[string]struct{}) bool {
	if strings.EqualFold(strings.TrimSpace(string(c.GetHeader("Sec-Fetch-Site"))), "cross-site") {
		return false
	}

	host := strings.TrimSpace(string(c.Host()))

	if origin := strings.TrimSpace(string(c.GetHeader("Origin"))); origin != "" {
		return matchesOriginOrReferer(origin, host, allowedHosts)
	}

	if referer := strings.TrimSpace(string(c.GetHeader("Referer"))); referer != "" {
		return matchesOriginOrReferer(referer, host, allowedHosts)
	}

	return true
}

func matchesOriginOrReferer(rawURL, reqHost string, allowedHosts map[string]struct{}) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if reqHost != "" && strings.EqualFold(u.Host, reqHost) {
		return true
	}
	return isAllowedOriginHost(u.Host, u.Hostname(), allowedHosts)
}

func isAllowedOriginHost(host, hostname string, allowedHosts map[string]struct{}) bool {
	cleanHost := strings.ToLower(host)
	if len(allowedHosts) > 0 {
		_, ok := allowedHosts[cleanHost]
		return ok
	}
	_, isLocal := localhostHostnames[strings.ToLower(hostname)]
	return isLocal
}

func buildAllowedHosts(siteURL string, extra []string) map[string]struct{} {
	allowed := make(map[string]struct{}, len(extra)+1)
	if parsed := parseOriginHost(siteURL); parsed != "" {
		allowed[parsed] = struct{}{}
	}
	for _, entry := range extra {
		if parsed := parseAllowlistEntry(entry); parsed != "" {
			allowed[parsed] = struct{}{}
		}
	}
	return allowed
}

func parseOriginHost(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return strings.ToLower(u.Host)
}

func parseAllowlistEntry(entry string) string {
	trimmed := strings.TrimSpace(entry)
	if trimmed == "" {
		return ""
	}
	hostPart := trimmed
	if strings.Contains(trimmed, "://") || strings.HasPrefix(trimmed, "//") {
		raw := trimmed
		if strings.HasPrefix(trimmed, "//") {
			raw = "http:" + trimmed
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return ""
		}
		hostPart = u.Host
	}
	if hostPart == "" || strings.ContainsAny(hostPart, "/?#") {
		return ""
	}
	u, err := url.Parse("http://" + hostPart)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Host)
}
