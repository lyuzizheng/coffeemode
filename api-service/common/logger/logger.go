// Package logger provides structured logging backed by Zap with a Hertz
// hlog.FullLogger adapter and automatic request_id/trace_id context enrichment.
package logger

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"

	"github.com/cloudwego/hertz/pkg/common/hlog"
	"github.com/mattn/go-colorable"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"coffeemode-api/common/meta"
)

const defaultServiceName = "coffeemode-api"

var (
	currentLogger atomic.Pointer[HertzZapLogger]
	initMu        sync.Mutex
)

// Option customizes logger construction.
type Option func(*loggerOptions)

type loggerOptions struct {
	environment string
	serviceName string
}

// WithEnvironment tags every log entry with an environment field.
func WithEnvironment(env string) Option {
	return func(o *loggerOptions) {
		o.environment = env
	}
}

// WithServiceName overrides the default service tag.
func WithServiceName(name string) Option {
	return func(o *loggerOptions) {
		if name != "" {
			o.serviceName = name
		}
	}
}

// HertzZapLogger adapts zap.Logger to Hertz's hlog.FullLogger interface.
type HertzZapLogger struct {
	Logger       *zap.Logger
	level        hlog.Level
	atomicLevel  zap.AtomicLevel
	encodeConfig zapcore.EncoderConfig
	isDebug      bool
}

func newEncoderConfig(isDebug bool) zapcore.EncoderConfig {
	cfg := zapcore.EncoderConfig{
		MessageKey:     "msg",
		LevelKey:       "level",
		TimeKey:        "ts",
		NameKey:        "logger",
		CallerKey:      "caller",
		FunctionKey:    zapcore.OmitKey,
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.CapitalColorLevelEncoder,
		EncodeTime:     zapcore.ISO8601TimeEncoder,
		EncodeDuration: zapcore.StringDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}
	if !isDebug {
		cfg.EncodeLevel = zapcore.CapitalLevelEncoder
	}
	return cfg
}

// NewWithCore builds a HertzZapLogger around a caller-supplied zapcore.Core (primarily for tests).
func NewWithCore(core zapcore.Core, opts ...Option) *HertzZapLogger {
	o := &loggerOptions{serviceName: defaultServiceName}
	for _, opt := range opts {
		opt(o)
	}

	atomicLevel := zap.NewAtomicLevelAt(zapcore.InfoLevel)
	zl := zap.New(
		core,
		zap.AddCaller(),
		zap.AddCallerSkip(2),
		zap.AddStacktrace(zapcore.ErrorLevel),
		zap.Fields(
			zap.String("service", o.serviceName),
			zap.String("environment", o.environment),
		),
	)
	return &HertzZapLogger{
		Logger:      zl,
		level:       hlog.LevelInfo,
		atomicLevel: atomicLevel,
		encodeConfig: zapcore.EncoderConfig{
			MessageKey: "msg", LevelKey: "level", TimeKey: "ts",
		},
	}
}

// NewLogger creates a new HertzZapLogger and installs it as the package-level logger.
func NewLogger(isDebug bool, opts ...Option) *HertzZapLogger {
	o := &loggerOptions{serviceName: defaultServiceName}
	for _, opt := range opts {
		opt(o)
	}

	encCfg := newEncoderConfig(isDebug)
	initLevel := zapcore.InfoLevel
	hLevel := hlog.LevelInfo
	if isDebug {
		initLevel = zapcore.DebugLevel
		hLevel = hlog.LevelDebug
	}
	atomicLevel := zap.NewAtomicLevelAt(initLevel)

	var core zapcore.Core
	if isDebug {
		core = zapcore.NewCore(
			zapcore.NewConsoleEncoder(encCfg),
			zapcore.AddSync(colorable.NewColorableStdout()),
			atomicLevel,
		)
	} else {
		core = zapcore.NewCore(
			zapcore.NewJSONEncoder(encCfg),
			zapcore.AddSync(os.Stdout),
			atomicLevel,
		)
	}

	zl := zap.New(
		core,
		zap.AddCaller(),
		zap.AddCallerSkip(2),
		zap.AddStacktrace(zapcore.ErrorLevel),
		zap.Fields(
			zap.String("service", o.serviceName),
			zap.String("environment", o.environment),
		),
	)

	hertzLogger := &HertzZapLogger{
		Logger:       zl,
		level:        hLevel,
		atomicLevel:  atomicLevel,
		encodeConfig: encCfg,
		isDebug:      isDebug,
	}
	currentLogger.Store(hertzLogger)
	return hertzLogger
}

// Stop flushes buffered log entries before exit.
func (l *HertzZapLogger) Stop() {
	if l != nil && l.Logger != nil {
		_ = l.Logger.Sync() //nolint:errcheck // best-effort sync on shutdown
	}
}

func (l *HertzZapLogger) loggerForCtx(ctx context.Context) *zap.Logger {
	zl := l.Logger
	if skip := meta.GetAdditionalCallerSkip(ctx); skip > 0 {
		zl = zl.WithOptions(zap.AddCallerSkip(skip))
	}
	if md := meta.GetMetadataFromContext(ctx); md != nil {
		if fields := md.ToZapFieldsTraceID(); len(fields) > 0 {
			zl = zl.With(fields...)
		}
	} else if reqID := meta.GetRequestID(ctx); reqID != "" {
		zl = zl.With(zap.String("request_id", reqID))
	}
	return zl
}

// --- hlog.FullLogger implementation ---

func (l *HertzZapLogger) SetLevel(level hlog.Level) {
	l.level = level
	switch level {
	case hlog.LevelTrace, hlog.LevelDebug:
		l.atomicLevel.SetLevel(zapcore.DebugLevel)
	case hlog.LevelInfo, hlog.LevelNotice:
		l.atomicLevel.SetLevel(zapcore.InfoLevel)
	case hlog.LevelWarn:
		l.atomicLevel.SetLevel(zapcore.WarnLevel)
	case hlog.LevelError:
		l.atomicLevel.SetLevel(zapcore.ErrorLevel)
	case hlog.LevelFatal:
		l.atomicLevel.SetLevel(zapcore.FatalLevel)
	}
}

func (l *HertzZapLogger) SetOutput(w io.Writer) {
	var enc zapcore.Encoder
	if l.isDebug {
		enc = zapcore.NewConsoleEncoder(l.encodeConfig)
	} else {
		enc = zapcore.NewJSONEncoder(l.encodeConfig)
	}
	core := zapcore.NewCore(enc, zapcore.AddSync(w), l.atomicLevel)
	l.Logger = zap.New(core, zap.AddCaller(), zap.AddCallerSkip(2), zap.AddStacktrace(zapcore.ErrorLevel))
}

func (l *HertzZapLogger) Trace(v ...any)  { l.Logger.Debug(fmt.Sprint(v...)) }
func (l *HertzZapLogger) Debug(v ...any)  { l.Logger.Debug(fmt.Sprint(v...)) }
func (l *HertzZapLogger) Info(v ...any)   { l.Logger.Info(fmt.Sprint(v...)) }
func (l *HertzZapLogger) Notice(v ...any) { l.Logger.Info(fmt.Sprint(v...)) }
func (l *HertzZapLogger) Warn(v ...any)   { l.Logger.Warn(fmt.Sprint(v...)) }
func (l *HertzZapLogger) Error(v ...any)  { l.Logger.Error(fmt.Sprint(v...)) }
func (l *HertzZapLogger) Fatal(v ...any)  { l.Logger.Fatal(fmt.Sprint(v...)) }

func (l *HertzZapLogger) Tracef(format string, v ...any)  { l.Logger.Debug(fmt.Sprintf(format, v...)) }
func (l *HertzZapLogger) Debugf(format string, v ...any)  { l.Logger.Debug(fmt.Sprintf(format, v...)) }
func (l *HertzZapLogger) Infof(format string, v ...any)   { l.Logger.Info(fmt.Sprintf(format, v...)) }
func (l *HertzZapLogger) Noticef(format string, v ...any) { l.Logger.Info(fmt.Sprintf(format, v...)) }
func (l *HertzZapLogger) Warnf(format string, v ...any)   { l.Logger.Warn(fmt.Sprintf(format, v...)) }
func (l *HertzZapLogger) Errorf(format string, v ...any)  { l.Logger.Error(fmt.Sprintf(format, v...)) }
func (l *HertzZapLogger) Fatalf(format string, v ...any)  { l.Logger.Fatal(fmt.Sprintf(format, v...)) }

func (l *HertzZapLogger) CtxTracef(ctx context.Context, format string, v ...any) {
	l.loggerForCtx(ctx).Debug(fmt.Sprintf(format, v...))
}
func (l *HertzZapLogger) CtxDebugf(ctx context.Context, format string, v ...any) {
	l.loggerForCtx(ctx).Debug(fmt.Sprintf(format, v...))
}
func (l *HertzZapLogger) CtxInfof(ctx context.Context, format string, v ...any) {
	l.loggerForCtx(ctx).Info(fmt.Sprintf(format, v...))
}
func (l *HertzZapLogger) CtxNoticef(ctx context.Context, format string, v ...any) {
	l.loggerForCtx(ctx).Info(fmt.Sprintf(format, v...))
}
func (l *HertzZapLogger) CtxWarnf(ctx context.Context, format string, v ...any) {
	l.loggerForCtx(ctx).Warn(fmt.Sprintf(format, v...))
}
func (l *HertzZapLogger) CtxErrorf(ctx context.Context, format string, v ...any) {
	l.loggerForCtx(ctx).Error(fmt.Sprintf(format, v...))
}
func (l *HertzZapLogger) CtxFatalf(ctx context.Context, format string, v ...any) {
	l.loggerForCtx(ctx).Fatal(fmt.Sprintf(format, v...))
}

func active() *HertzZapLogger {
	if l := currentLogger.Load(); l != nil {
		return l
	}
	initMu.Lock()
	defer initMu.Unlock()
	if l := currentLogger.Load(); l != nil {
		return l
	}
	return NewLogger(true)
}

// --- Package-level context-aware structured logging functions ---

func CtxDebug(ctx context.Context, msg string, fields ...zap.Field) {
	active().loggerForCtx(ctx).Debug(msg, fields...)
}

func CtxInfo(ctx context.Context, msg string, fields ...zap.Field) {
	active().loggerForCtx(ctx).Info(msg, fields...)
}

func CtxWarn(ctx context.Context, msg string, fields ...zap.Field) {
	active().loggerForCtx(ctx).Warn(msg, fields...)
}

func CtxError(ctx context.Context, msg string, fields ...zap.Field) {
	active().loggerForCtx(ctx).Error(msg, fields...)
}

func CtxDebugf(ctx context.Context, format string, args ...any) {
	active().loggerForCtx(ctx).Debug(fmt.Sprintf(format, args...))
}

func CtxInfof(ctx context.Context, format string, args ...any) {
	active().loggerForCtx(ctx).Info(fmt.Sprintf(format, args...))
}

func CtxWarnf(ctx context.Context, format string, args ...any) {
	active().loggerForCtx(ctx).Warn(fmt.Sprintf(format, args...))
}

func CtxErrorf(ctx context.Context, format string, args ...any) {
	active().loggerForCtx(ctx).Error(fmt.Sprintf(format, args...))
}

func CtxFatalf(ctx context.Context, format string, args ...any) {
	active().loggerForCtx(ctx).Fatal(fmt.Sprintf(format, args...))
}
