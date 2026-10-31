package logger

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestNewZapLogger(t *testing.T) {
	t.Run("nil zap logger defaults to nop", func(t *testing.T) {
		log := NewZapLogger(nil)
		require.NotNil(t, log)
		assert.NotNil(t, log.Zap())
		assert.NoError(t, log.Sync())
		assert.NotPanics(t, func() {
			log.Info("test message")
			log.Infof("formatted %s", "message")
		})
	})

	t.Run("non-nil zap logger wraps properly", func(t *testing.T) {
		core, logs := observer.New(zap.InfoLevel)
		z := zap.New(core)
		log := NewZapLogger(z)
		require.NotNil(t, log)
		assert.Equal(t, z, log.Zap())

		log.Info("hello world", String("key", "val"))
		require.Equal(t, 1, logs.Len())
		entry := logs.All()[0]
		assert.Equal(t, "hello world", entry.Message)
		assert.Equal(t, "val", entry.ContextMap()["key"])
	})
}

func TestNewNopLogger(t *testing.T) {
	log := NewNopLogger()
	require.NotNil(t, log)
	assert.NotNil(t, log.Zap())
	assert.NoError(t, log.Sync())
	assert.NotPanics(t, func() {
		log.Debug("debug")
		log.Info("info")
		log.Warn("warn")
		log.Error("error")
		log.Debugf("debug %d", 1)
		log.Infof("info %d", 2)
		log.Warnf("warn %d", 3)
		log.Errorf("error %d", 4)
		_ = log.With(String("a", "b"))
		_ = log.WithContext(context.Background())
	})
}

func TestZapLogger_LogLevelsAndSugar(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	z := zap.New(core)
	log := NewZapLogger(z)

	log.Debug("debug msg", Int("num", 10))
	log.Info("info msg", Bool("flag", true))
	log.Warn("warn msg", Float64("rate", 3.14))
	log.Error("error msg", Error(errors.New("fail")))

	log.Debugf("debugf %s", "arg")
	log.Infof("infof %s", "arg")
	log.Warnf("warnf %s", "arg")
	log.Errorf("errorf %s", "arg")

	all := logs.All()
	require.Equal(t, 8, len(all))

	assert.Equal(t, zap.DebugLevel, all[0].Level)
	assert.Equal(t, "debug msg", all[0].Message)

	assert.Equal(t, zap.InfoLevel, all[1].Level)
	assert.Equal(t, "info msg", all[1].Message)

	assert.Equal(t, zap.WarnLevel, all[2].Level)
	assert.Equal(t, "warn msg", all[2].Message)

	assert.Equal(t, zap.ErrorLevel, all[3].Level)
	assert.Equal(t, "error msg", all[3].Message)

	assert.Equal(t, "debugf arg", all[4].Message)
	assert.Equal(t, "infof arg", all[5].Message)
	assert.Equal(t, "warnf arg", all[6].Message)
	assert.Equal(t, "errorf arg", all[7].Message)
}

func TestContextWithRequestID(t *testing.T) {
	t.Run("nil context returns empty", func(t *testing.T) {
		assert.Equal(t, "", RequestIDFromContext(nil))
	})

	t.Run("context without request id returns empty", func(t *testing.T) {
		assert.Equal(t, "", RequestIDFromContext(context.Background()))
	})

	t.Run("context with request id returns id", func(t *testing.T) {
		ctx := ContextWithRequestID(context.Background(), "req-12345")
		assert.Equal(t, "req-12345", RequestIDFromContext(ctx))
	})

	t.Run("logger tagged with context request id", func(t *testing.T) {
		core, logs := observer.New(zap.InfoLevel)
		log := NewZapLogger(zap.New(core))

		ctx := ContextWithRequestID(context.Background(), "req-test-999")
		ctxLog := log.WithContext(ctx)

		ctxLog.Info("request started")
		require.Equal(t, 1, logs.Len())
		entry := logs.All()[0]
		assert.Equal(t, "req-test-999", entry.ContextMap()["request_id"])

		// Calling WithContext without request id returns original logger
		sameLog := log.WithContext(context.Background())
		assert.Equal(t, log, sameLog)
	})
}

func TestZapLogger_With(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	log := NewZapLogger(zap.New(core))

	childLog := log.With(String("service", "core"), Int("version", 1))
	childLog.Info("worker started")

	require.Equal(t, 1, logs.Len())
	fields := logs.All()[0].ContextMap()
	assert.Equal(t, "core", fields["service"])
	assert.Equal(t, int64(1), fields["version"])
}

func TestZapLogger_NilSafety(t *testing.T) {
	var nilLogger *ZapLogger

	assert.NotPanics(t, func() {
		nilLogger.Debug("msg")
		nilLogger.Info("msg")
		nilLogger.Warn("msg")
		nilLogger.Error("msg")
		nilLogger.Debugf("msg %s", "arg")
		nilLogger.Infof("msg %s", "arg")
		nilLogger.Warnf("msg %s", "arg")
		nilLogger.Errorf("msg %s", "arg")
		_ = nilLogger.Sync()
		_ = nilLogger.Zap()
		_ = nilLogger.With(String("k", "v"))
		_ = nilLogger.WithContext(context.Background())
	})

	emptyLogger := &ZapLogger{logger: nil}
	assert.NotPanics(t, func() {
		emptyLogger.Debug("msg")
		emptyLogger.Info("msg")
		emptyLogger.Warn("msg")
		emptyLogger.Error("msg")
		emptyLogger.Debugf("msg %s", "arg")
		emptyLogger.Infof("msg %s", "arg")
		emptyLogger.Warnf("msg %s", "arg")
		emptyLogger.Errorf("msg %s", "arg")
		_ = emptyLogger.Sync()
		_ = emptyLogger.Zap()
		_ = emptyLogger.With(String("k", "v"))
		_ = emptyLogger.WithContext(context.Background())
	})
}

func TestFieldHelpers(t *testing.T) {
	assert.Equal(t, "key", String("key", "val").Key)
	assert.Equal(t, "key", Int("key", 42).Key)
	assert.Equal(t, "key", Int64("key", 42000).Key)
	assert.Equal(t, "key", Float64("key", 1.23).Key)
	assert.Equal(t, "key", Bool("key", true).Key)
	assert.Equal(t, "key", Any("key", []string{"a"}).Key)
	assert.Equal(t, "error", Error(errors.New("boom")).Key)
	assert.Equal(t, "request_id", RequestID("req-1").Key)
	assert.Equal(t, "user_id", UserID("usr-1").Key)
	assert.Equal(t, "method", Method("GET").Key)
	assert.Equal(t, "path", Path("/users").Key)
	assert.Equal(t, "status_code", StatusCode(200).Key)
	assert.Equal(t, "duration", Duration(time.Millisecond).Key)
	assert.Equal(t, "trace_id", TraceID("tr-1").Key)
	assert.Equal(t, "span_id", SpanID("sp-1").Key)
}

func TestInitLogger_Configurations(t *testing.T) {
	t.Run("stdout console default", func(t *testing.T) {
		cfg := LoggerConfig{
			Level:  "debug",
			Stdout: true,
			Format: "console",
		}
		l := InitLogger(cfg)
		require.NotNil(t, l)
		assert.Equal(t, zapcore.DebugLevel, l.Level())
	})

	t.Run("stdout json format", func(t *testing.T) {
		cfg := LoggerConfig{
			Level:  "warn",
			Stdout: true,
			Format: "json",
		}
		l := InitLogger(cfg)
		require.NotNil(t, l)
		assert.Equal(t, zapcore.WarnLevel, l.Level())
	})

	t.Run("invalid log level defaults to info", func(t *testing.T) {
		cfg := LoggerConfig{
			Level:  "invalid-level-name",
			Stdout: true,
		}
		l := InitLogger(cfg)
		require.NotNil(t, l)
		assert.Equal(t, zapcore.InfoLevel, l.Level())
	})

	t.Run("file logger with rotation", func(t *testing.T) {
		tmpDir := t.TempDir()
		logFile := "app.log"

		cfg := LoggerConfig{
			Path:                 tmpDir,
			File:                 logFile,
			Level:                "info",
			Stdout:               false,
			RotateSize:           10,
			RotateExpire:         7,
			RotateBackupLimit:    3,
			RotateBackupCompress: 1,
		}

		l := InitLogger(cfg)
		require.NotNil(t, l)

		l.Info("testing file logging output", zap.String("module", "test"))
		_ = l.Sync()

		filePath := filepath.Join(tmpDir, logFile)
		content, err := os.ReadFile(filePath)
		require.NoError(t, err)
		assert.Contains(t, string(content), "testing file logging output")
		assert.Contains(t, string(content), `"module":"test"`)
	})

	t.Run("invalid path fallback without panic", func(t *testing.T) {
		// Use a file path where directory cannot be created (e.g. invalid permissions or non-directory)
		tmpDir := t.TempDir()
		blockingFile := filepath.Join(tmpDir, "blocked")
		err := os.WriteFile(blockingFile, []byte("blocker"), 0644)
		require.NoError(t, err)

		cfg := LoggerConfig{
			Path:   filepath.Join(blockingFile, "subpath"),
			File:   "test.log",
			Stdout: true,
		}

		assert.NotPanics(t, func() {
			l := InitLogger(cfg)
			require.NotNil(t, l)
			l.Info("safe fallback")
		})
	})
}
