package cache

import (
	"path/filepath"
	"testing"
	"time"
)

func TestHiddenFiles(t *testing.T) {
	files := map[string]string{
		"a.txt":                    "a",
		".env":                     "secret",
		".git/config":              "secret",
		"docs/.hidden":             "secret",
		"docs/.cache/b.txt":        "secret",
		"docs/.well-known/c.txt":   "secret",
		".well-known/security.txt": "contact",
		".well-known/.d":           "secret",
	}

	for name, allowed := range map[string]bool{"blocked": false, "allowed": true} {
		t.Run(name, func(t *testing.T) {
			// The served folder may be hidden itself
			dir := filepath.Join(t.TempDir(), ".output", "public")
			writeFiles(t, dir, files)
			setViper(t, "hidden-files", allowed)
			c := newLocalCache(t, dir, true)

			for path, content := range files {
				got, err := read(c, "/"+path, "")
				if visible := allowed || content != "secret"; visible && got != content || !visible && err == nil {
					t.Errorf("/%s: got %q, %v", path, got, err)
				}
			}

			writeFiles(t, dir, map[string]string{
				".new":            "secret",
				".late/x.txt":     "secret",
				"new/.x":          "secret",
				"new/visible.txt": "visible",
			})
			expect(t, c, "/new/visible.txt", "visible")
			if allowed {
				expect(t, c, "/.new", "secret")
				expect(t, c, "/.late/x.txt", "secret")
				expect(t, c, "/new/.x", "secret")
				return
			}
			time.Sleep(50 * time.Millisecond)
			for _, path := range []string{"/.new", "/.late/x.txt", "/new/.x"} {
				if got, err := read(c, path, ""); err == nil {
					t.Errorf("%s: got %q", path, got)
				}
			}
		})
	}
}
