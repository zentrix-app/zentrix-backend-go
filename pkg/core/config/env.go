package config

import (
	"os"
	"strconv"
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
