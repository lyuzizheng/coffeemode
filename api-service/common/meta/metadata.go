// Package meta provides typed request metadata and request/trace ID context propagation.
package meta

import (
	"context"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type contextKey string

const (
	metadataContextKey   contextKey = "metadata_key"
	callerSkipContextKey contextKey = "caller_skip_key"
	requestIDContextKey  contextKey = "request_id_key"
)

// Stage constants identify lifecycle phases in structured logs.
const (
	StageRequest = "request"
	StageInit    = "init"
	StageStop    = "stop"
	StageCronJob = "cronjob"
)

// LogMetadata carries request and response metadata for structured access logs.
type LogMetadata struct {
	Stage     string
	StartTime *time.Time
	RequestID *string
	TraceID   *string
	Status    *int
	Error     *string
	ErrorCode string
	Cost      *int64

	Path   *string
	Method *string
	Query  *string

	IP             *string
	UserAgent      *string
	AcceptLanguage *string

	AuthUserID *string
}

// MarshalLogObject implements zapcore.ObjectMarshaler.
func (m *LogMetadata) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	if m == nil {
		return nil
	}
	addStringPtr(enc, "request_id", m.RequestID)
	addStringPtr(enc, "trace_id", m.TraceID)
	addStringPtr(enc, "path", m.Path)
	addStringPtr(enc, "method", m.Method)
	addStringPtr(enc, "query", m.Query)

	if m.Stage != "" {
		enc.AddString("stage", m.Stage)
	}
	addTimePtr(enc, "start_time", m.StartTime)
	addIntPtr(enc, "status", m.Status)
	addInt64Ptr(enc, "cost_ms", m.Cost)
	addStringPtr(enc, "error", m.Error)
	if m.ErrorCode != "" {
		enc.AddString("error_code", m.ErrorCode)
	}

	addStringPtr(enc, "auth_user_id", m.AuthUserID)
	addStringPtr(enc, "ip", m.IP)
	addStringPtr(enc, "user_agent", m.UserAgent)
	addStringPtr(enc, "accept_language", m.AcceptLanguage)
	return nil
}

func addStringPtr(enc zapcore.ObjectEncoder, key string, value *string) {
	if value != nil && *value != "" {
		enc.AddString(key, *value)
	}
}

func addIntPtr(enc zapcore.ObjectEncoder, key string, value *int) {
	if value != nil {
		enc.AddInt(key, *value)
	}
}

func addInt64Ptr(enc zapcore.ObjectEncoder, key string, value *int64) {
	if value != nil {
		enc.AddInt64(key, *value)
	}
}

func addTimePtr(enc zapcore.ObjectEncoder, key string, value *time.Time) {
	if value != nil {
		enc.AddTime(key, *value)
	}
}

// WithMetadata attaches LogMetadata to ctx.
func WithMetadata(ctx context.Context, md *LogMetadata) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, metadataContextKey, md)
}

// GetMetadataFromContext retrieves LogMetadata from ctx, or nil if absent.
func GetMetadataFromContext(ctx context.Context) *LogMetadata {
	if ctx == nil {
		return nil
	}
	if md, ok := ctx.Value(metadataContextKey).(*LogMetadata); ok {
		return md
	}
	return nil
}

// WithRequestID stores requestID in ctx.
func WithRequestID(ctx context.Context, requestID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestIDContextKey, requestID)
}

// GetRequestID retrieves the request ID from ctx (checking explicit request ID
// first, then LogMetadata.RequestID / TraceID).
func GetRequestID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id, ok := ctx.Value(requestIDContextKey).(string); ok && id != "" {
		return id
	}
	if md := GetMetadataFromContext(ctx); md != nil {
		if md.RequestID != nil && *md.RequestID != "" {
			return *md.RequestID
		}
		if md.TraceID != nil && *md.TraceID != "" {
			return *md.TraceID
		}
	}
	return ""
}

// WithAdditionalCallerSkip stores an additional zap caller skip count in ctx.
func WithAdditionalCallerSkip(ctx context.Context, skip int) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if skip <= 0 {
		return ctx
	}
	return context.WithValue(ctx, callerSkipContextKey, skip)
}

// GetAdditionalCallerSkip retrieves the additional zap caller skip count from ctx.
func GetAdditionalCallerSkip(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	if skip, ok := ctx.Value(callerSkipContextKey).(int); ok {
		return skip
	}
	return 0
}

// ToZapFields converts LogMetadata to a zap field slice.
func (m *LogMetadata) ToZapFields() []zap.Field {
	if m == nil {
		return nil
	}
	return []zap.Field{zap.Object("metadata", m)}
}

// ToZapFieldsTraceID extracts request_id / trace_id fields for per-line log enrichment.
func (m *LogMetadata) ToZapFieldsTraceID() []zap.Field {
	if m == nil {
		return nil
	}
	fields := make([]zap.Field, 0, 2)
	if m.RequestID != nil && *m.RequestID != "" {
		fields = append(fields, zap.String("request_id", *m.RequestID))
	}
	if m.TraceID != nil && *m.TraceID != "" {
		fields = append(fields, zap.String("trace_id", *m.TraceID))
	}
	return fields
}
