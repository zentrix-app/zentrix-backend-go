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

	t.Run("GetArray", func(t *testing.T) {
		// 1. JSON Array format
		t.Setenv("TEST_JSON_ARR", `["http://localhost:3000", "https://app.zentrix.cash/"]`)
		assert.Equal(t, []string{"http://localhost:3000", "https://app.zentrix.cash"}, GetArray("TEST_JSON_ARR", nil))

		// 2. Relaxed Bracket format
		t.Setenv("TEST_BRACKET_ARR", `[http://localhost:3000, http://127.0.0.1:3000/]`)
		assert.Equal(t, []string{"http://localhost:3000", "http://127.0.0.1:3000"}, GetArray("TEST_BRACKET_ARR", nil))

		// 3. Comma-separated format
		t.Setenv("TEST_COMMA_ARR", "http://localhost:3000, https://zentrix.cash/")
		assert.Equal(t, []string{"http://localhost:3000", "https://zentrix.cash"}, GetArray("TEST_COMMA_ARR", nil))

		// 4. Empty/Unset handling with defaultVal
		defaultVal := []string{"http://localhost:3000"}
		assert.Equal(t, defaultVal, GetArray("UNSET_ARR", defaultVal))

		t.Setenv("EMPTY_ARR", "[]")
		assert.Equal(t, defaultVal, GetArray("EMPTY_ARR", defaultVal))

		t.Setenv("BLANK_ARR", "   ")
		assert.Equal(t, defaultVal, GetArray("BLANK_ARR", defaultVal))
	})
}
