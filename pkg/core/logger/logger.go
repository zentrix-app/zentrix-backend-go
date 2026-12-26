package logger

import (
	"context"
	"os"
	"path/filepath"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

// LoggerConfig defines configuration parameters for Zap logger
type LoggerConfig struct {
	Path                 string `yaml:"path" json:"path"`
	File                 string `yaml:"file" json:"file"`
	Prefix               string `yaml:"prefix" json:"prefix"`
	Level                string `yaml:"level" json:"level"`
	TimeFormat           string `yaml:"timeFormat" json:"timeFormat"`
	Header               bool   `yaml:"header" json:"header"`
	StSkip               int    `yaml:"stSkip" json:"stSkip"`
	Stdout               bool   `yaml:"stdout" json:"stdout"`
	RotateSize           int    `yaml:"rotateSize" json:"rotateSize"`
	RotateExpire         int    `yaml:"rotateExpire" json:"rotateExpire"`
	RotateBackupLimit    int    `yaml:"rotateBackupLimit" json:"rotateBackupLimit"`
	RotateBackupCompress int    `yaml:"rotateBackupCompress" json:"rotateBackupCompress"`
	// Format of the stdout output: "console" (default) or "json". Files are always JSON.
	Format string `yaml:"format" json:"format"`
}

type requestIDKey struct{}

// ContextWithRequestID stores the request ID so loggers derived with
// WithContext tag every line with it. An empty ID keeps the one ctx already has.
func ContextWithRequestID(ctx context.Context, requestID string) context.Context {
	if requestID == "" {
		return ctx
	}
	return context.WithValue(ctx, requestIDKey{}, requestID)
}

// RequestIDFromContext returns the request ID stored by ContextWithRequestID.
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// Logger interface defines uniform logging operations
type Logger interface {
	Debug(msg string, fields ...zap.Field)
	Info(msg string, fields ...zap.Field)
	Warn(msg string, fields ...zap.Field)
	Error(msg string, fields ...zap.Field)
	Fatal(msg string, fields ...zap.Field)
	Debugf(template string, args ...interface{})
	Infof(template string, args ...interface{})
	Warnf(template string, args ...interface{})
	Errorf(template string, args ...interface{})
	Fatalf(template string, args ...interface{})
	WithContext(ctx context.Context) Logger
	With(fields ...zap.Field) Logger
	Zap() *zap.Logger
	Sync() error
}

// ZapLogger wraps zap.Logger to implement Logger
type ZapLogger struct {
	logger *zap.Logger
}

// NewZapLogger creates a new Logger from zap.Logger
func NewZapLogger(l *zap.Logger) Logger {
	if l == nil {
		l = zap.NewNop()
	}
	return &ZapLogger{logger: l}
}

// NewNopLogger returns a no-op Logger that discards all log messages.
func NewNopLogger() Logger {
	return &ZapLogger{logger: zap.NewNop()}
}

// InitLogger initializes a production-grade Zap logger with optional log rotation
func InitLogger(config LoggerConfig) *zap.Logger {
	level, err := zapcore.ParseLevel(config.Level)
	if err != nil {
		level = zapcore.InfoLevel
	}

	encoderConfig := zap.NewProductionEncoderConfig()
	encoderConfig.TimeKey = "timestamp"
	encoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
	encoderConfig.EncodeLevel = zapcore.CapitalLevelEncoder
	encoderConfig.EncodeCaller = zapcore.ShortCallerEncoder

	var cores []zapcore.Core
	var setupErr error

	if config.File != "" && config.Path != "" {
		if err := os.MkdirAll(config.Path, 0755); err != nil {
			setupErr = err
		}
	}
	if config.File != "" && setupErr == nil {
		filePath := filepath.Join(config.Path, config.File)
		fileCore := zapcore.NewCore(
			zapcore.NewJSONEncoder(encoderConfig),
			zapcore.AddSync(&lumberjack.Logger{
				Filename:   filePath,
				MaxSize:    config.RotateSize,
				MaxBackups: config.RotateBackupLimit,
				MaxAge:     config.RotateExpire,
				Compress:   config.RotateBackupCompress > 0,
			}),
			level,
		)
		cores = append(cores, fileCore)
	}

	if config.Stdout || len(cores) == 0 {
		encoder := zapcore.NewConsoleEncoder(encoderConfig)
		if config.Format == "json" {
			encoder = zapcore.NewJSONEncoder(encoderConfig)
		}
		stdoutCore := zapcore.NewCore(
			encoder,
			zapcore.AddSync(os.Stdout),
			level,
		)
		cores = append(cores, stdoutCore)
	}

	core := zapcore.NewTee(cores...)
	l := zap.New(core, zap.AddCaller(), zap.AddCallerSkip(config.StSkip))
	if setupErr != nil {
		l.Warn("log directory unavailable, file logging disabled", zap.String("path", config.Path), zap.Error(setupErr))
	}
	return l
}

func (l *ZapLogger) Debug(msg string, fields ...zap.Field) {
	if l != nil && l.logger != nil {
		l.logger.Debug(msg, fields...)
	}
}
func (l *ZapLogger) Info(msg string, fields ...zap.Field) {
	if l != nil && l.logger != nil {
		l.logger.Info(msg, fields...)
	}
}
func (l *ZapLogger) Warn(msg string, fields ...zap.Field) {
	if l != nil && l.logger != nil {
		l.logger.Warn(msg, fields...)
	}
}
func (l *ZapLogger) Error(msg string, fields ...zap.Field) {
	if l != nil && l.logger != nil {
		l.logger.Error(msg, fields...)
	}
}
func (l *ZapLogger) Fatal(msg string, fields ...zap.Field) {
	if l != nil && l.logger != nil {
		l.logger.Fatal(msg, fields...)
	}
}

func (l *ZapLogger) Debugf(template string, args ...interface{}) {
	if l != nil && l.logger != nil {
		l.logger.Sugar().Debugf(template, args...)
	}
}
func (l *ZapLogger) Infof(template string, args ...interface{}) {
	if l != nil && l.logger != nil {
		l.logger.Sugar().Infof(template, args...)
	}
}
func (l *ZapLogger) Warnf(template string, args ...interface{}) {
	if l != nil && l.logger != nil {
		l.logger.Sugar().Warnf(template, args...)
	}
}
func (l *ZapLogger) Errorf(template string, args ...interface{}) {
	if l != nil && l.logger != nil {
		l.logger.Sugar().Errorf(template, args...)
	}
}
func (l *ZapLogger) Fatalf(template string, args ...interface{}) {
	if l != nil && l.logger != nil {
		l.logger.Sugar().Fatalf(template, args...)
	}
}

// WithContext returns a logger tagged with the request ID carried by ctx, if any.
func (l *ZapLogger) WithContext(ctx context.Context) Logger {
	if l == nil || l.logger == nil {
		return NewNopLogger()
	}
	if id := RequestIDFromContext(ctx); id != "" {
		return &ZapLogger{logger: l.logger.With(RequestID(id))}
	}
	return l
}

func (l *ZapLogger) With(fields ...zap.Field) Logger {
	if l == nil || l.logger == nil {
		return NewNopLogger()
	}
	return &ZapLogger{logger: l.logger.With(fields...)}
}

func (l *ZapLogger) Zap() *zap.Logger {
	if l == nil || l.logger == nil {
		return zap.NewNop()
	}
	return l.logger
}

func (l *ZapLogger) Sync() error {
	if l == nil || l.logger == nil {
		return nil
	}
	return l.logger.Sync()
}

// Field helper functions
func String(key, val string) zap.Field          { return zap.String(key, val) }
func Int(key string, val int) zap.Field         { return zap.Int(key, val) }
func Int64(key string, val int64) zap.Field     { return zap.Int64(key, val) }
func Float64(key string, val float64) zap.Field { return zap.Float64(key, val) }
func Bool(key string, val bool) zap.Field       { return zap.Bool(key, val) }
func Any(key string, val interface{}) zap.Field { return zap.Any(key, val) }
func Error(err error) zap.Field                 { return zap.Error(err) }
func RequestID(id string) zap.Field             { return zap.String("request_id", id) }
func UserID(id string) zap.Field                { return zap.String("user_id", id) }
func Method(method string) zap.Field            { return zap.String("method", method) }
func Path(path string) zap.Field                { return zap.String("path", path) }
func StatusCode(code int) zap.Field             { return zap.Int("status_code", code) }
func Duration(duration interface{}) zap.Field   { return zap.Any("duration", duration) }
func TraceID(id string) zap.Field               { return zap.String("trace_id", id) }
func SpanID(id string) zap.Field                { return zap.String("span_id", id) }
