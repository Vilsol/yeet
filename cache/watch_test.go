package cache

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWatchSubfolders(t *testing.T) {
	for name, relative := range map[string]bool{"absolute": false, "relative": true} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"a.txt": "a", "sub/deep/b.txt": "old"})

			path := dir
			if relative {
				t.Chdir(dir)
				path = "."
			}
			c := newLocalCache(t, path, true)

			expect(t, c, "/sub/deep/b.txt", "old")
			writeFiles(t, dir, map[string]string{"sub/deep/b.txt": "changed", "sub/new.txt": "new"})
			expect(t, c, "/sub/deep/b.txt", "changed")
			expect(t, c, "/sub/new.txt", "new")

			if err := os.Remove(filepath.Join(dir, "sub/new.txt")); err != nil {
				t.Fatal(err)
			}
			expect(t, c, "/sub/new.txt", "")
		})
	}
}

func TestWatchFolders(t *testing.T) {
	dir := t.TempDir()
	c := newLocalCache(t, dir, true)

	writeFiles(t, dir, map[string]string{"one/two/three/a.txt": "a", "one/index.html": "index"})
	expect(t, c, "/one/two/three/a.txt", "a")
	expect(t, c, "/one", "index")
	if got, err := read(c, "/one/two", ""); err == nil || err.Error() != "no file" {
		t.Errorf("folder was treated as a file: %q, %v", got, err)
	}

	if err := os.Rename(filepath.Join(dir, "one"), filepath.Join(dir, "moved")); err != nil {
		t.Fatal(err)
	}
	expect(t, c, "/one/two/three/a.txt", "")
	expect(t, c, "/moved/two/three/a.txt", "a")

	writeFiles(t, dir, map[string]string{"moved/two/three/a.txt": "changed"})
	expect(t, c, "/moved/two/three/a.txt", "changed")
	expect(t, c, "/one/two/three/a.txt", "")

	if err := os.RemoveAll(filepath.Join(dir, "moved")); err != nil {
		t.Fatal(err)
	}
	expect(t, c, "/moved/two/three/a.txt", "")
	expect(t, c, "/moved", "")
}

func TestWatchFolderMovedAway(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"site/sub/a.txt": "a"})
	c := newLocalCache(t, dir, true)
	expect(t, c, "/site/sub/a.txt", "a")

	if err := os.Rename(filepath.Join(dir, "site"), filepath.Join(t.TempDir(), "site")); err != nil {
		t.Fatal(err)
	}
	expect(t, c, "/site/sub/a.txt", "")
}
