package cache

import (
	"fmt"
	"io"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/errors"

	"github.com/Vilsol/yeet/buffer"
)

func (c *HashMapCache) used() int64 {
	c.lock.Lock()
	defer c.lock.Unlock()
	return c.memoryUsed
}

// cached lists the files in memory, once all downloads are done
func (c *HashMapCache) cached(t *testing.T) map[string]int64 {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		files, busy, total := map[string]int64{}, false, int64(0)
		c.lock.Lock()
		for keyVal := range c.Iter() {
			if current := keyVal.Value.current.Load(); current != nil {
				busy = busy || !current.finished.Load()
				files[keyVal.Key] = current.bytes
				total += current.bytes
			}
		}
		used := c.memoryUsed
		c.lock.Unlock()

		if !busy {
			if total != used {
				t.Errorf("%d bytes are cached, but %d are counted", total, used)
			}
			return files
		}
	}
	t.Fatal("downloads never finished")
	return nil
}

// sizes serves /<size>/anything with that many bytes
func sizes() *fakeSource {
	return &fakeSource{get: func(_ int, path string) (*buffer.ReplayBuffer, bool) {
		size := 0
		_, _ = fmt.Sscanf(path, "/%d/", &size)
		return file(strings.Repeat("x", size)), false
	}}
}

func forEachMode(t *testing.T, test func(t *testing.T, hosts bool)) {
	for name, hosts := range map[string]bool{"indexed": false, "hosts": true} {
		t.Run(name, func(t *testing.T) {
			test(t, hosts)
		})
	}
}

func limitedCache(t *testing.T, src *fakeSource, hosts bool, limit string, paths ...string) *HashMapCache {
	setViper(t, "max-memory", limit)
	c, err := NewHashMapCache(src, hosts)
	if err != nil {
		t.Fatal(err)
	}
	if !hosts {
		for _, path := range paths {
			c.Store(path, nil, &commonInstance{Instance: &CachedInstance{RelativePath: path, AbsolutePath: path}})
		}
	}
	return c
}

func mustRead(t *testing.T, c *HashMapCache, path string, size int) {
	t.Helper()
	if got, err := read(c, path, "host"); err != nil || len(got) != size {
		t.Errorf("%s: got %d bytes, %v", path, len(got), err)
	}
	c.cached(t)
}

func TestMemoryLimitEvictsOldest(t *testing.T) {
	forEachMode(t, func(t *testing.T, hosts bool) {
		src := sizes()
		c := limitedCache(t, src, hosts, "1000", "/300/a", "/300/b", "/300/c", "/300/d", "/5000/big")
		prefix := ""
		if hosts {
			prefix = "host"
		}

		for _, path := range []string{"/300/a", "/300/b", "/300/c"} {
			mustRead(t, c, path, 300)
		}
		// Pretend a was used again a while later
		instance, _ := c.data.Get(prefix + "/300/a")
		instance.current.Load().lastUsed.Store(time.Now().UnixNano())

		mustRead(t, c, "/300/d", 300)
		files := c.cached(t)
		if _, ok := files[prefix+"/300/b"]; ok || len(files) != 3 {
			t.Errorf("b should be evicted, cached: %v", files)
		}

		// Loads again, and nothing else is lost for a file that never fits
		mustRead(t, c, "/300/b", 300)
		before := c.cached(t)
		mustRead(t, c, "/5000/big", 5000)
		if after := c.cached(t); len(after) != len(before) || c.used() > 1000 {
			t.Errorf("cached %v before the big file, and %v after it", before, after)
		}
	})
}

func TestTouchKeepsFilesInMemory(t *testing.T) {
	c := limitedCache(t, sizes(), false, "1000", "/300/a", "/300/b", "/300/c", "/300/d")
	for _, path := range []string{"/300/a", "/300/b", "/300/c"} {
		mustRead(t, c, path, 300)
	}
	for keyVal := range c.Iter() {
		if current := keyVal.Value.current.Load(); current != nil {
			current.lastUsed.Add(-int64(time.Minute))
		}
	}
	mustRead(t, c, "/300/a", 300)
	mustRead(t, c, "/300/d", 300)
	if _, ok := c.cached(t)["/300/a"]; !ok {
		t.Error("the file that was just used got evicted")
	}
}

func TestMemoryLimitValues(t *testing.T) {
	for text, limit := range map[string]int64{"": 0, "0": 0, "100": 100, "512MB": 512 << 20, "2 GB": 2 << 30, "64kb": 64 << 10, "lots": -1, "1.5GB": -1, "-5MB": -1, "512MiB": -1, "512M": -1} {
		setViper(t, "max-memory", text)
		c, err := NewHashMapCache(sizes(), false)
		if limit < 0 {
			if err == nil {
				t.Errorf("%q: accepted as %d", text, c.memoryLimit)
			}
		} else if err != nil || c.memoryLimit != limit {
			t.Errorf("%q: got %v, want %d", text, err, limit)
		}
	}
}

func TestMemoryCounterStaysCorrect(t *testing.T) {
	forEachMode(t, func(t *testing.T, hosts bool) {
		var paths []string
		for i := 0; i < 12; i++ {
			paths = append(paths, fmt.Sprintf("/%d/%d", 100+i*10, i))
		}

		var requests atomic.Int64
		normal := sizes()
		src := &fakeSource{get: func(get int, path string) (*buffer.ReplayBuffer, bool) {
			time.Sleep(time.Duration(get%3) * 100 * time.Microsecond)
			if requests.Add(1)%5 == 0 {
				broken := io.MultiReader(strings.NewReader("x"), &failingReader{err: errors.New("reset")})
				return buffer.NewReplayBuffer(100, "text/plain", &fakeStream{Reader: broken}), false
			}
			return normal.get(get, path)
		}}
		c := limitedCache(t, src, hosts, "700", paths...)
		prefix := ""
		if hosts {
			prefix = "host"
		}

		var wg sync.WaitGroup
		for worker := 0; worker < 16; worker++ {
			wg.Add(1)
			go func(random *rand.Rand) {
				defer wg.Done()
				for i := 0; i < 300; i++ {
					path := paths[random.Intn(len(paths))]
					switch random.Intn(20) {
					case 0:
						c.replace(prefix+path, &commonInstance{Instance: &CachedInstance{RelativePath: path, AbsolutePath: path}})
					case 1:
						c.expire(time.Now())
					case 2:
						c.remove(prefix + path)
						if !hosts {
							c.replace(path, &commonInstance{Instance: &CachedInstance{RelativePath: path, AbsolutePath: path}})
						}
					default:
						_, _ = read(c, path, "host")
					}
				}
			}(rand.New(rand.NewSource(int64(worker))))
		}
		wg.Wait()

		c.cached(t)
		if used := c.used(); used > 700 || used < 0 {
			t.Errorf("%d bytes used with a limit of 700", used)
		}
		c.expire(time.Now().Add(time.Minute))
		if files := c.cached(t); len(files) != 0 || c.used() != 0 {
			t.Errorf("%v and %d bytes left after everything expired", files, c.used())
		}
	})
}
