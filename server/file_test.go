package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/valyala/fasthttp"

	"github.com/Vilsol/yeet/cache"
	"github.com/Vilsol/yeet/source"
)

func TestCachingAndRanges(t *testing.T) {
	dir := t.TempDir()
	changed := time.Date(2026, 5, 4, 3, 2, 1, 500, time.UTC)
	for name, content := range map[string]string{"a.txt": "0123456789", "empty.txt": ""} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, changed, changed); err != nil {
			t.Fatal(err)
		}
	}

	viper.Set("paths", []string{dir})
	c, err := cache.NewHashMapCache(source.Local{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Index(); err != nil {
		t.Fatal(err)
	}
	ws := &Webserver{Cache: c, CacheControl: "max-age=5", Index404: []byte("/a.txt")}

	do := func(method string, path string, headers map[string]string) *fasthttp.Response {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(method)
		ctx.Request.SetRequestURI(path)
		for key, value := range headers {
			ctx.Request.Header.Set(key, value)
		}
		ws.HandleFastHTTP(&ctx)
		return &ctx.Response
	}

	first := do("GET", "/a.txt", nil)
	etag := string(first.Header.Peek("ETag"))
	const modified = "Mon, 04 May 2026 03:02:01 GMT"
	for key, expected := range map[string]string{
		"Last-Modified": modified,
		"Cache-Control": "max-age=5",
		"Accept-Ranges": "bytes",
	} {
		if got := string(first.Header.Peek(key)); got != expected {
			t.Errorf("%s: got %q, want %q", key, got, expected)
		}
	}
	if len(etag) < 4 || etag[0] != '"' {
		t.Fatalf("ETag: got %q", etag)
	}

	const earlier = "Mon, 04 May 2026 03:02:00 GMT"
	const full = "0123456789"
	for name, test := range map[string]struct {
		method       string
		path         string
		headers      map[string]string
		status       int
		body         string
		contentRange string
	}{
		"same etag":            {"GET", "/a.txt", map[string]string{"If-None-Match": etag}, 304, "", ""},
		"same etag, HEAD":      {"HEAD", "/a.txt", map[string]string{"If-None-Match": etag}, 304, "", ""},
		"weak etag in a list":  {"GET", "/a.txt", map[string]string{"If-None-Match": `"x", W/` + etag}, 304, "", ""},
		"any etag":             {"GET", "/a.txt", map[string]string{"If-None-Match": "*"}, 304, "", ""},
		"other etag":           {"GET", "/a.txt", map[string]string{"If-None-Match": `"x"`}, 200, full, ""},
		"etag beats date":      {"GET", "/a.txt", map[string]string{"If-None-Match": `"x"`, "If-Modified-Since": modified}, 200, full, ""},
		"not modified":         {"GET", "/a.txt", map[string]string{"If-Modified-Since": modified}, 304, "", ""},
		"modified":             {"GET", "/a.txt", map[string]string{"If-Modified-Since": earlier}, 200, full, ""},
		"invalid date":         {"GET", "/a.txt", map[string]string{"If-Modified-Since": "yesterday"}, 200, full, ""},
		"POST is never cached": {"POST", "/a.txt", map[string]string{"If-None-Match": etag}, 200, full, ""},

		"range":                 {"GET", "/a.txt", map[string]string{"Range": "bytes=2-4"}, 206, "234", "bytes 2-4/10"},
		"range to the end":      {"GET", "/a.txt", map[string]string{"Range": "bytes=7-"}, 206, "789", "bytes 7-9/10"},
		"last bytes":            {"GET", "/a.txt", map[string]string{"Range": "bytes=-2"}, 206, "89", "bytes 8-9/10"},
		"range past the end":    {"GET", "/a.txt", map[string]string{"Range": "bytes=8-99"}, 206, "89", "bytes 8-9/10"},
		"outside":               {"GET", "/a.txt", map[string]string{"Range": "bytes=10-"}, 416, "", "bytes */10"},
		"several ranges":        {"GET", "/a.txt", map[string]string{"Range": "bytes=0-1,4-5"}, 200, full, ""},
		"other unit":            {"GET", "/a.txt", map[string]string{"Range": "lines=0-1"}, 200, full, ""},
		"range of empty file":   {"GET", "/empty.txt", map[string]string{"Range": "bytes=0-"}, 200, "", ""},
		"resume, same etag":     {"GET", "/a.txt", map[string]string{"Range": "bytes=7-", "If-Range": etag}, 206, "789", "bytes 7-9/10"},
		"resume, same date":     {"GET", "/a.txt", map[string]string{"Range": "bytes=7-", "If-Range": modified}, 206, "789", "bytes 7-9/10"},
		"resume, changed":       {"GET", "/a.txt", map[string]string{"Range": "bytes=7-", "If-Range": `"x"`}, 200, full, ""},
		"unchanged beats range": {"GET", "/a.txt", map[string]string{"Range": "bytes=7-", "If-None-Match": etag}, 304, "", ""},
	} {
		response := do(test.method, test.path, test.headers)
		if response.StatusCode() != test.status || string(response.Body()) != test.body {
			t.Errorf("%s: got %d %q, want %d %q", name, response.StatusCode(), response.Body(), test.status, test.body)
		}
		if got := string(response.Header.Peek("Content-Range")); got != test.contentRange {
			t.Errorf("%s: Content-Range %q, want %q", name, got, test.contentRange)
		}
		if test.status == 304 && string(response.Header.Peek("ETag")) != etag {
			t.Errorf("%s: 304 without ETag", name)
		}
	}

	if got := string(do("GET", "/missing", nil).Header.Peek("Cache-Control")); got != "no-cache" {
		t.Errorf("fallback: Cache-Control %q", got)
	}
	ws.CacheControl = ""
	if got := do("GET", "/a.txt", nil).Header.Peek("Cache-Control"); len(got) != 0 {
		t.Errorf("empty flag: Cache-Control %q", got)
	}
}
