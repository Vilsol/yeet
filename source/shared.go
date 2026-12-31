package source

import (
	"path/filepath"
	"strings"
)

func cleanPath(path string, dirPath string) string {
	trimmed := strings.ReplaceAll(filepath.Clean(dirPath), "\\", "/")
	toRemove := len(strings.Split(trimmed, "/"))

	if trimmed == "." || trimmed == "" {
		toRemove = 0
	}

	cleanedPath := strings.ReplaceAll(filepath.Clean(path), "\\", "/")

	// Remove the initial path
	cleanedPath = strings.Join(strings.Split(cleanedPath, "/")[toRemove:], "/")

	if !strings.HasPrefix(cleanedPath, "/") {
		cleanedPath = "/" + cleanedPath
	}

	return cleanedPath
}

// hidden reports if any part of a URL path starts with a dot, /.well-known/ is meant to be public
func hidden(cleanedPath string) bool {
	for i, part := range strings.Split(strings.TrimPrefix(cleanedPath, "/"), "/") {
		if strings.HasPrefix(part, ".") && (i > 0 || part != ".well-known") {
			return true
		}
	}

	return false
}
