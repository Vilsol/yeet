package cache

import (
	"bytes"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/errors"
	"github.com/valyala/fasthttp"
	"github.com/valyala/fasthttp/fasthttputil"

	"github.com/Vilsol/yeet/buffer"
	"github.com/Vilsol/yeet/source"
)

type fakeSource struct {
	lock sync.Mutex
	gets int
	get  func(get int, path string) (*buffer.ReplayBuffer, bool)
}

func (f *fakeSource) Get(path string, _ []byte) (*buffer.ReplayBuffer, bool) {
	f.lock.Lock()
	f.gets++
	get := f.gets
	f.lock.Unlock()
	return f.get(get, path)
}

func (f *fakeSource) IndexPath(string, source.IndexFunc) (int64, int64, error) {
	return 0, 0, nil
}

func (f *fakeSource) Watch() (<-chan source.WatchEvent, error) {
	return nil, nil
}

type fakeStream struct {
	io.Reader
	release <-chan struct{}
}

func (f *fakeStream) Read(p []byte) (int, error) {
	if f.release != nil {
		<-f.release
	}
	return f.Reader.Read(p)
}

func (f *fakeStream) Close() error {
	return nil
}

func file(content string) *buffer.ReplayBuffer {
	return buffer.NewReplayBuffer(len(content), "text/plain", &fakeStream{Reader: strings.NewReader(content)})
}

func newTestCache(t *testing.T, src source.Source, hosts bool) *HashMapCache {
	c, err := NewHashMapCache(src, hosts)
	if err != nil {
		t.Fatal(err)
	}
	if !hosts {
		c.Store("/a", nil, &commonInstance{Instance: &CachedInstance{RelativePath: "/a", AbsolutePath: "/a"}})
	}
	return c
}

func read(c *HashMapCache, path string, host string) (string, error) {
	file, _ := c.Get([]byte(path), []byte(host))
	if file == nil {
		return "", errors.New("no file")
	}
	all, err := io.ReadAll(file.View())
	return string(all), err
}

func TestSimultaneousRequestsShareDownload(t *testing.T) {
	for name, hosts := range map[string]bool{"indexed": false, "hosts": true} {
		t.Run(name, func(t *testing.T) {
			src := &fakeSource{get: func(int, string) (*buffer.ReplayBuffer, bool) {
				time.Sleep(20 * time.Millisecond)
				return file("hello"), false
			}}
			c := newTestCache(t, src, hosts)

			wg := sync.WaitGroup{}
			for i := 0; i < 50; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if got, err := read(c, "/a", "host"); got != "hello" || err != nil {
						t.Errorf("got %q, %v", got, err)
					}
				}()
			}
			wg.Wait()

			if src.gets != 1 {
				t.Errorf("downloaded %d times", src.gets)
			}
		})
	}
}

func TestFailedDownloadIsRetried(t *testing.T) {
	reset := errors.New("connection reset")
	src := &fakeSource{get: func(get int, _ string) (*buffer.ReplayBuffer, bool) {
		if get == 1 {
			broken := io.MultiReader(strings.NewReader("he"), &failingReader{err: reset})
			return buffer.NewReplayBuffer(5, "text/plain", &fakeStream{Reader: broken}), false
		}
		return file("hello"), false
	}}
	c := newTestCache(t, src, false)

	if got, err := read(c, "/a", ""); got != "he" || !errors.Is(err, reset) {
		t.Errorf("first request: got %q, %v", got, err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := read(c, "/a", "")
		if got == "hello" && err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("never recovered: got %q, %v", got, err)
		}
		time.Sleep(time.Millisecond)
	}
}

type failingReader struct {
	err error
}

func (f *failingReader) Read([]byte) (int, error) {
	return 0, f.err
}

func TestReplaceDuringDownload(t *testing.T) {
	release := make(chan struct{})
	src := &fakeSource{get: func(get int, _ string) (*buffer.ReplayBuffer, bool) {
		if get == 1 {
			return buffer.NewReplayBuffer(3, "text/plain", &fakeStream{Reader: strings.NewReader("old"), release: release}), false
		}
		return file("new"), false
	}}
	c := newTestCache(t, src, false)

	old, _ := c.Get([]byte("/a"), nil)
	oldView := old.View()
	c.expire(time.Now().Add(time.Minute))
	close(release)

	if got, err := io.ReadAll(oldView); string(got) != "old" || err != nil {
		t.Errorf("running request: got %q, %v", got, err)
	}
	if got, err := read(c, "/a", ""); got != "new" || err != nil {
		t.Errorf("next request: got %q, %v", got, err)
	}
}

func TestReusedRequestMemory(t *testing.T) {
	for length := 4; length <= 80; length++ {
		src := &fakeSource{get: func(_ int, path string) (*buffer.ReplayBuffer, bool) {
			return file(path), false
		}}
		c := newTestCache(t, src, true)

		ln := fasthttputil.NewInmemoryListener()
		go func() {
			_ = fasthttp.Serve(ln, func(ctx *fasthttp.RequestCtx) {
				file, _ := c.Get(ctx.Path(), ctx.Host())
				ctx.SetBodyStream(file.View(), file.Size())
			})
		}()

		client := &fasthttp.Client{MaxConnsPerHost: 1, Dial: func(string) (net.Conn, error) {
			return ln.Dial()
		}}
		host := strings.Repeat("h", length)
		for _, path := range []string{"/aaaa", "/bbbb"} {
			if _, body, err := client.Get(nil, "http://"+host+path); err != nil || !bytes.Equal(body, []byte(path)) {
				t.Fatalf("host length %d: asked for %s, got %q, %v", length, path, body, err)
			}
		}

		for keyVal := range c.Iter() {
			if keyVal.Key != host+keyVal.Value.Instance.AbsolutePath {
				t.Fatalf("host length %d: key %q points at %q", length, keyVal.Key, keyVal.Value.Instance.AbsolutePath)
			}
		}

		c.expire(time.Now().Add(time.Minute))
		if c.data.Len() != 0 {
			t.Fatalf("host length %d: %d entries left after expiry", length, c.data.Len())
		}
		if got, err := read(c, "/aaaa", host); got != "/aaaa" || err != nil {
			t.Fatalf("host length %d: asked for /aaaa after expiry, got %q, %v", length, got, err)
		}
		_ = ln.Close()
	}
}

func TestMissingFilesAreNotStored(t *testing.T) {
	src := &fakeSource{get: func(int, string) (*buffer.ReplayBuffer, bool) {
		return nil, false
	}}
	c := newTestCache(t, src, true)

	for _, path := range []string{"/x", "/y", "/z"} {
		if _, err := read(c, path, "host"); err == nil {
			t.Errorf("%s: got a file", path)
		}
	}
	if c.data.Len() != 0 {
		t.Errorf("%d entries stored", c.data.Len())
	}
}
