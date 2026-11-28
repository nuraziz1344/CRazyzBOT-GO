package logutil

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/google/uuid"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// contextKey is a private type to avoid context key collisions.
type contextKey string

const (
	// LogIDKey is the context key for the log correlation ID.
	LogIDKey contextKey = "logID"
	// LoggerKey is the context key for the request-scoped slog.Logger.
	LoggerKey contextKey = "logger"
)

func parseLevel(level string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelWarn
	}
}

type stdoutWriter struct{}

func (stdoutWriter) Write(p []byte) (int, error) {
	return os.Stdout.Write(p)
}

var lifecycleLogger = slog.New(slog.NewJSONHandler(stdoutWriter{}, &slog.HandlerOptions{
	Level: slog.LevelInfo,
}))

// InitJSONLogger configures the global slog logger to output structured JSON to stdout.
func InitJSONLogger(level string) {
	handler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: parseLevel(level),
	})
	slog.SetDefault(slog.New(handler))
}

// Lifecycle logs startup and connection milestones as INFO JSON regardless of LOG_LEVEL.
func Lifecycle(ctx context.Context, msg string, args ...any) {
	logger := lifecycleLogger
	if logID := GetLogID(ctx); logID != "" {
		logger = logger.With("logID", logID)
	}
	logger.Info(msg, args...)
}

type waLogger struct {
	module   string
	minLevel slog.Level
}

// NewWaLogger returns a waLog.Logger adapter that emits structured slog entries
// with a "module" attribute and respects minLevel.
func NewWaLogger(module, minLevel string) waLog.Logger {
	return &waLogger{
		module:   module,
		minLevel: parseLevel(minLevel),
	}
}

func (w *waLogger) logf(level slog.Level, msg string, args ...any) {
	if level < w.minLevel {
		return
	}
	logger := slog.Default()
	if !logger.Enabled(context.Background(), level) {
		return
	}
	logger.Log(context.Background(), level, fmt.Sprintf(msg, args...), "module", w.module)
}

func (w *waLogger) Errorf(msg string, args ...any) { w.logf(slog.LevelError, msg, args...) }
func (w *waLogger) Warnf(msg string, args ...any)  { w.logf(slog.LevelWarn, msg, args...) }
func (w *waLogger) Infof(msg string, args ...any)  { w.logf(slog.LevelInfo, msg, args...) }
func (w *waLogger) Debugf(msg string, args ...any) { w.logf(slog.LevelDebug, msg, args...) }

func (w *waLogger) Sub(module string) waLog.Logger {
	sub := module
	if w.module != "" {
		sub = w.module + "/" + module
	}
	return &waLogger{
		module:   sub,
		minLevel: w.minLevel,
	}
}

// NewID generates a new UUID v4 string for use as a log correlation ID.
func NewID() string {
	return uuid.New().String()
}

// WithLogID injects a logID and a request-scoped logger into the context.
// Returns the enriched context.
func WithLogID(ctx context.Context) context.Context {
	logID := NewID()
	ctx = context.WithValue(ctx, LogIDKey, logID)
	logger := slog.Default().With("logID", logID)
	ctx = context.WithValue(ctx, LoggerKey, logger)
	return ctx
}

// GetLogID extracts the logID from context. Returns empty string if not set.
func GetLogID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, ok := ctx.Value(LogIDKey).(string)
	if !ok {
		return ""
	}
	return id
}

// LoggerFromContext extracts the request-scoped logger from context.
// Falls back to the default slog logger if none is set.
func LoggerFromContext(ctx context.Context) *slog.Logger {
	if ctx == nil {
		return slog.Default()
	}
	logger, ok := ctx.Value(LoggerKey).(*slog.Logger)
	if !ok || logger == nil {
		return slog.Default()
	}
	return logger
}

// Debug logs at debug level with context-scoped logger.
func Debug(ctx context.Context, msg string, args ...any) {
	LoggerFromContext(ctx).Debug(msg, args...)
}

// Info logs at info level with context-scoped logger.
func Info(ctx context.Context, msg string, args ...any) {
	LoggerFromContext(ctx).Info(msg, args...)
}

// Warn logs at warn level with context-scoped logger.
func Warn(ctx context.Context, msg string, args ...any) {
	LoggerFromContext(ctx).Warn(msg, args...)
}

// Error logs at error level with context-scoped logger.
func Error(ctx context.Context, msg string, args ...any) {
	LoggerFromContext(ctx).Error(msg, args...)
}

// UserError returns a user-friendly error message that references the logID.
// Use this for user-facing responses instead of leaking err.Error() details.
func UserError(ctx context.Context) string {
	return "An error occurred. Reference: " + GetLogID(ctx)
}
