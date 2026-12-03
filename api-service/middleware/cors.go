package middleware

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/hertz-contrib/cors"

	"coffeemode-api/common/logger"
	"coffeemode-api/config"
)

const corsMaxAge = 24 * time.Hour

func corsPolicy() cors.Config {
	env := "development"
	var customOrigins []string
	if config.AppConfig != nil {
		env = config.AppConfig.Environment
		customOrigins = config.AppConfig.CORSAllowedOrigins
	}

	origins := allowedOrigins(env, customOrigins)

	policy := cors.Config{
		AllowMethods: []string{"GET", "POST", "PUT", "DELETE", "OPTIONS", "PATCH", "HEAD"},
		AllowHeaders: []string{
			"Origin",
			"Content-Type",
			"Authorization",
			"X-Request-ID",
			"X-Trace-ID",
			"Idempotency-Key",
		},
		ExposeHeaders:    []string{"Content-Length", "Content-Type", "X-Request-ID", "Retry-After"},
		AllowCredentials: true,
		MaxAge:           corsMaxAge,
	}

	if origins == nil {
		policy.AllowOriginFunc = func(string) bool { return true }
		logger.CtxInfof(context.Background(), "[cors] configured for %s environment — echoing any origin", env)
	} else {
		policy.AllowOriginFunc = func(origin string) bool {
			return isOriginAllowed(origin, origins)
		}
		logger.CtxInfof(context.Background(), "[cors] configured for %s environment — allowing %s",
			env, strings.Join(origins, ", "))
	}

	return policy
}

func allowedOrigins(environment string, custom []string) []string {
	if len(custom) > 0 {
		return custom
	}
	switch environment {
	case "local", "development", "testing":
		return nil
	case "prod", "production":
		return []string{
			"https://cafemood.app",
			"https://www.cafemood.app",
		}
	default:
		return []string{
			"https://staging.cafemood.app",
			"https://cafemood.app",
			"http://localhost:3000",
		}
	}
}

func isOriginAllowed(origin string, allowed []string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return false
	}
	for _, pattern := range allowed {
		if origin == pattern {
			return true
		}
		if strings.Contains(pattern, "*.") && matchWildcardOrigin(origin, pattern) {
			return true
		}
	}
	return false
}

func matchWildcardOrigin(origin, pattern string) bool {
	if strings.ContainsAny(origin, "?#") {
		return false
	}
	parts := strings.SplitN(pattern, "*.", 2)
	if len(parts) != 2 || !strings.HasSuffix(parts[0], "://") || parts[1] == "" {
		return false
	}
	expectedScheme := strings.TrimSuffix(parts[0], "://")
	expectedSuffix := "." + strings.ToLower(parts[1])

	parsed, err := url.Parse(origin)
	if err != nil || parsed.User != nil {
		return false
	}
	if parsed.Scheme != expectedScheme {
		return false
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return false
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return false
	}

	host := strings.ToLower(parsed.Host)
	if !strings.HasSuffix(host, expectedSuffix) {
		return false
	}
	sub := strings.TrimSuffix(host, expectedSuffix)
	return isValidSubdomain(sub)
}

func isValidSubdomain(sub string) bool {
	if sub == "" {
		return false
	}
	for _, label := range strings.Split(sub, ".") {
		if label == "" || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

// CORSConfig returns the Hertz CORS middleware configured for the current environment.
func CORSConfig() app.HandlerFunc {
	return cors.New(corsPolicy())
}
