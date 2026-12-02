package middleware

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/google/uuid"
	"go.uber.org/zap/zapcore"

	"coffeemode-api/common/logger"
	"coffeemode-api/common/meta"
	"coffeemode-api/config"
	"coffeemode-api/util"
)

var (
	redactedQueryParams = map[string]struct{}{
		"code":          {},
		"token":         {},
		"access_token":  {},
		"refresh_token": {},
	}
	builtInAccessLogSkipPaths = map[string]struct{}{
		"/ping":       {},
		"/metrics":    {},
		"/api/health": {},
	}
)

// LoggerMetadataMiddleware attaches request_id/trace_id and LogMetadata to ctx,
// echoes X-Request-ID on the response, and emits a structured access log on completion.
func LoggerMetadataMiddleware() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		startTime := util.CtxGetStartTime(c)
		if startTime == nil {
			now := time.Now()
			startTime = &now
			util.CtxSetStartTime(c, startTime)
		}

		path := string(c.Path())
		method := string(c.Method())
		query := redactAccessLogQuery(string(c.Request.URI().QueryString()))
		ip := c.ClientIP()
		userAgent := string(c.GetHeader("User-Agent"))
		acceptLang := string(c.GetHeader("Accept-Language"))

		requestID := strings.TrimSpace(string(c.GetHeader("X-Request-ID")))
		traceID := strings.TrimSpace(string(c.GetHeader("X-Trace-ID")))
		if requestID == "" {
			if traceID != "" {
				requestID = traceID
			} else {
				requestID = uuid.NewString()
			}
		}
		if traceID == "" {
			traceID = requestID
		}
		c.Header("X-Request-ID", requestID)

		md := &meta.LogMetadata{
			Stage:          meta.StageRequest,
			StartTime:      startTime,
			RequestID:      &requestID,
			TraceID:        &traceID,
			Path:           &path,
			Method:         &method,
			Query:          &query,
			IP:             &ip,
			UserAgent:      &userAgent,
			AcceptLanguage: &acceptLang,
		}

		ctx = meta.WithRequestID(ctx, requestID)
		ctx = meta.WithMetadata(ctx, md)
		c.Next(ctx)

		status := c.Response.StatusCode()
		md.Status = &status
		if len(c.Errors) > 0 {
			errStr := c.Errors[0].Error()
			md.Error = &errStr
		}
		costMs := time.Since(*startTime).Milliseconds()
		md.Cost = &costMs

		if authCtx := util.CtxGetAuthContext(c); authCtx != nil && authCtx.UserID != "" {
			uid := authCtx.UserID
			md.AuthUserID = &uid
		}

		msg := formatAccessLogMessage(method, path, query, status, costMs, len(c.Response.Body()))
		fields := md.ToZapFields()

		switch accessLogLevel(path, status) {
		case zapcore.DebugLevel:
			logger.CtxDebug(ctx, msg, fields...)
		case zapcore.ErrorLevel:
			logger.CtxError(ctx, msg, fields...)
		default:
			logger.CtxInfo(ctx, msg, fields...)
		}
	}
}

func formatAccessLogMessage(method, path, query string, status int, costMs int64, respLen int) string {
	var b strings.Builder
	b.WriteString("[access] ")
	b.WriteString(method)
	b.WriteByte(' ')
	b.WriteString(path)
	if query != "" {
		b.WriteByte('?')
		b.WriteString(query)
	}
	b.WriteString(" -> ")
	b.WriteString(strconv.Itoa(status))
	b.WriteString(" (")
	b.WriteString(strconv.FormatInt(costMs, 10))
	b.WriteString("ms, ")
	b.WriteString(strconv.Itoa(respLen))
	b.WriteString("B)")
	return b.String()
}

func accessLogLevel(path string, status int) zapcore.Level {
	if status >= http.StatusInternalServerError {
		return zapcore.ErrorLevel
	}
	if isAccessLogSkipPath(path) || status == http.StatusNotFound {
		return zapcore.DebugLevel
	}
	return zapcore.InfoLevel
}

func isAccessLogSkipPath(path string) bool {
	if _, skip := builtInAccessLogSkipPaths[path]; skip {
		return true
	}
	if config.AppConfig == nil {
		return false
	}
	for _, p := range config.AppConfig.AccessLogSkipPaths {
		if p == path {
			return true
		}
	}
	return false
}

func redactAccessLogQuery(query string) string {
	if query == "" {
		return ""
	}
	pairs := strings.Split(query, "&")
	for i, pair := range pairs {
		key, val, found := strings.Cut(pair, "=")
		if !found {
			continue
		}
		if _, sensitive := redactedQueryParams[key]; sensitive {
			pairs[i] = key + "=[redacted]_" + strconv.Itoa(len(val))
		}
	}
	return strings.Join(pairs, "&")
}
