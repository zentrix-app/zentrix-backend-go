package util

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	mr "math/rand"
	"strings"
)

// GenerateRandomString generates a random string of specified length
func GenerateRandomString(length int) string {
	bytes := make([]byte, length/2)
	_, _ = rand.Read(bytes)
	return hex.EncodeToString(bytes)
}

// GenerateRandomBytes generates random bytes of specified length
func GenerateRandomBytes(length int) ([]byte, error) {
	bytes := make([]byte, length)
	_, err := rand.Read(bytes)
	return bytes, err
}

func randomString(n int) string {
	const chars = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	for i := range b {
		b[i] = chars[mr.Intn(len(chars))]
	}
	return string(b)
}

func GenerateSlug(name string) string {
	// "John's Workspace" -> "johns-workspace-a3f9k"
	base := strings.ToLower(name)
	base = strings.ReplaceAll(base, "'", "")
	base = strings.ReplaceAll(base, " ", "-")

	suffix := randomString(5)
	return fmt.Sprintf("%s-%s", base, suffix)
}
