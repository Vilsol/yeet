package cache

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Vilsol/yeet/buffer"
)

func TestCompressedCopiesAreCounted(t *testing.T) {
	setViper(t, "compression", true)
	src := &fakeSource{get: func(int, string) (*buffer.ReplayBuffer, bool) {
		return file(strings.Repeat("hello ", 2000)), false
	}}
	c := limitedCache(t, src, false, "", "/a")
	mustRead(t, c, "/a", 12000)
	cached, _ := c.Get([]byte("/a"), nil)

	copies := sync.Map{}
	wg := sync.WaitGroup{}
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
				if compressed, _ := cached.Encoded("gzip"); compressed != nil {
					copies.Store(compressed, compressed.Size())
					return
				}
			}
			t.Error("never compressed")
		}()
	}
	wg.Wait()

	count, size := 0, 0
	copies.Range(func(_, value interface{}) bool {
		count++
		size = value.(int)
		return true
	})
	if count != 1 {
		t.Errorf("compressed %d times", count)
	}
	if used := c.used(); used != int64(12000+size) {
		t.Errorf("%d bytes counted, want %d", used, 12000+size)
	}
	c.cached(t)

	c.replace("/a", &commonInstance{Instance: &CachedInstance{AbsolutePath: "/a"}})
	if used := c.used(); used != 0 {
		t.Errorf("%d bytes counted after the file was replaced", used)
	}

	// The old file must not come back through a late copy
	if compressed, _ := cached.Encoded("br"); compressed != nil {
		t.Error("br was never requested before")
	}
	time.Sleep(50 * time.Millisecond)
	if used := c.used(); used != 0 {
		t.Errorf("%d bytes counted for a copy of a replaced file", used)
	}
}
