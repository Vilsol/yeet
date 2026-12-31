package cache

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/Vilsol/yeet/buffer"
	"github.com/Vilsol/yeet/source"
)

func setViper(t *testing.T, key string, value interface{}) {
	old := viper.Get(key)
	viper.Set(key, value)
	t.Cleanup(func() {
		viper.Set(key, old)
	})
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func newLocalCache(t *testing.T, dir string, watch bool) *HashMapCache {
	t.Helper()
	setViper(t, "index.file", "index.html")
	setViper(t, "paths", []string{dir})
	setViper(t, "watch", watch)

	c, err := NewHashMapCache(source.Local{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Index(); err != nil {
		t.Fatal(err)
	}
	return c
}

// expect waits for the content, an empty string means the file must be missing
func expect(t *testing.T, c *HashMapCache, path string, content string) {
	t.Helper()
	var got string
	var err error
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		got, err = read(c, path, "")
		if content == "" && err != nil && err.Error() == "no file" || content != "" && err == nil && got == content {
			return
		}
	}
	t.Errorf("%s: got %q, %v, want %q", path, got, err, content)
}

func TestIndexFilesLocal(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"index.html":      "root",
		"a.txt":           "a",
		"docs/index.html": "docs",
		"empty/b.txt":     "b",
	})
	c := newLocalCache(t, dir, false)

	for path, content := range map[string]string{
		"/":                "root",
		"/index.html":      "root",
		"/docs":            "docs",
		"/docs/":           "docs",
		"/docs/index.html": "docs",
		"/a.txt":           "a",
	} {
		expect(t, c, path, content)
	}
	for _, path := range []string{"/a.txt/", "/empty", "/empty/", "/nope"} {
		if got, err := read(c, path, ""); err == nil {
			t.Errorf("%s: got %q", path, got)
		}
	}
	if c.data.Len() != 4 {
		t.Errorf("%d entries for 4 files", c.data.Len())
	}
}

func TestIndexFilesHosts(t *testing.T) {
	setViper(t, "index.file", "index.html")
	src := &fakeSource{get: func(_ int, path string) (*buffer.ReplayBuffer, bool) {
		if path == "/index.html" || path == "/docs/index.html" {
			return file(path), false
		}
		return nil, false
	}}
	c := newTestCache(t, src, true)

	for path, content := range map[string]string{
		"/":      "/index.html",
		"/docs":  "/docs/index.html",
		"/docs/": "/docs/index.html",
	} {
		if got, err := read(c, path, "host"); got != content || err != nil {
			t.Errorf("%s: got %q, %v", path, got, err)
		}
	}
}

func TestWatchUpdatesIndex(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"index.html": "old"})
	c := newLocalCache(t, dir, true)

	expect(t, c, "/", "old")
	writeFiles(t, dir, map[string]string{"index.html": "changed"})
	expect(t, c, "/index.html", "changed")
	expect(t, c, "/", "changed")
}
