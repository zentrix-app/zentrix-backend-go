package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestEnv(t *testing.T) {
	t.Run("Get", func(t *testing.T) {
		t.Setenv("TEST_KEY", "custom_val")
		assert.Equal(t, "custom_val", Get("TEST_KEY", "default"))
		assert.Equal(t, "default", Get("UNSET_KEY", "default"))
	})

	t.Run("GetInt", func(t *testing.T) {
		t.Setenv("TEST_INT", "123")
		t.Setenv("INVALID_INT", "abc")
		assert.Equal(t, 123, GetInt("TEST_INT", 456))
		assert.Equal(t, 456, GetInt("INVALID_INT", 456))
		assert.Equal(t, 456, GetInt("UNSET_INT", 456))
	})

	t.Run("GetBool", func(t *testing.T) {
		t.Setenv("TEST_BOOL", "true")
		t.Setenv("INVALID_BOOL", "xyz")
		assert.True(t, GetBool("TEST_BOOL", false))
		assert.False(t, GetBool("INVALID_BOOL", false))
		assert.True(t, GetBool("UNSET_BOOL", true))
	})

	t.Run("GetDuration", func(t *testing.T) {
		t.Setenv("TEST_DUR", "5s")
		t.Setenv("INVALID_DUR", "invalid")
		assert.Equal(t, 5*time.Second, GetDuration("TEST_DUR", 1*time.Second))
		assert.Equal(t, 1*time.Second, GetDuration("INVALID_DUR", 1*time.Second))
		assert.Equal(t, 1*time.Second, GetDuration("UNSET_DUR", 1*time.Second))
	})
}
