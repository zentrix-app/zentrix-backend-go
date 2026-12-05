package config

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"
)

// Get returns the value of the environment variable named by key,
// or defaultVal if the variable is not present or empty.
func Get(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

// GetInt returns the integer value of the environment variable named by key,
// or defaultVal if the variable is not present, empty, or cannot be parsed as an int.
func GetInt(key string, defaultVal int) int {
	if val := os.Getenv(key); val != "" {
		if i, err := strconv.Atoi(val); err == nil {
			return i
		}
	}
	return defaultVal
}

// GetBool returns the boolean value of the environment variable named by key,
// or defaultVal if the variable is not present, empty, or cannot be parsed as a bool.
func GetBool(key string, defaultVal bool) bool {
	if val := os.Getenv(key); val != "" {
		if b, err := strconv.ParseBool(val); err == nil {
			return b
		}
	}
	return defaultVal
}

// GetDuration returns the time.Duration value of the environment variable named by key,
// or defaultVal if the variable is not present, empty, or cannot be parsed as a duration.
func GetDuration(key string, defaultVal time.Duration) time.Duration {
	if val := os.Getenv(key); val != "" {
		if d, err := time.ParseDuration(val); err == nil {
			return d
		}
	}
	return defaultVal
}

// GetArray returns the slice of strings parsed from an environment variable.
// It supports JSON array format (e.g. `["http://localhost:3000", "https://app.zentrix.cash"]`),
// bracketed lists (e.g. `[http://localhost:3000, http://127.0.0.1:3000]`),
// and comma-separated lists (e.g. `http://localhost:3000,http://127.0.0.1:3000`).
// Each element is trimmed of whitespace, surrounding quotes, and trailing slashes,
// and converted to lowercase. Empty elements are discarded.
// If the variable is not present, empty, or parses to an empty slice, defaultVal is returned.
func GetArray(key string, defaultVal []string) []string {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return defaultVal
	}

	var rawItems []string

	// Check if formatted as bracketed array
	if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
		var jsonArr []string
		if err := json.Unmarshal([]byte(val), &jsonArr); err == nil {
			rawItems = jsonArr
		} else {
			// Fallback: bracketed but not strict JSON (e.g. [a, b, c])
			trimmed := strings.TrimPrefix(val, "[")
			trimmed = strings.TrimSuffix(trimmed, "]")
			rawItems = strings.Split(trimmed, ",")
		}
	} else {
		// Comma-separated list fallback
		rawItems = strings.Split(val, ",")
	}

	result := make([]string, 0, len(rawItems))
	for _, item := range rawItems {
		cleaned := strings.TrimSpace(item)
		cleaned = strings.Trim(cleaned, `"'`)
		cleaned = strings.TrimRight(cleaned, "/")
		cleaned = strings.ToLower(cleaned)
		if cleaned != "" {
			result = append(result, cleaned)
		}
	}

	if len(result) == 0 {
		return defaultVal
	}
	return result
}
