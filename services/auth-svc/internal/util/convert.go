package util

import (
	"regexp"
	"strings"
)

func ConvertWorkspaceSlug(name string) string {
	// "example name" -> "example-name"
	name = strings.ToLower(name)
	re := regexp.MustCompile(`\s+`)
	name = re.ReplaceAllString(name, "-")
	return name
}
