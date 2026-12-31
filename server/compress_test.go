package server

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/valyala/fasthttp"

	"github.com/Vilsol/yeet/cache"
	"github.com/Vilsol/yeet/source"
)

func TestCompression(t *testing.T) {
	dir := t.TempDir()
	page := strings.Repeat("<p>hello world</p>\n", 500)
	noise := make([]byte, 5000)
	for i := range noise {
		noise[i] = byte(rand.Intn(256))
	}
	for name, content := range map[string]string{
		"page.html":  page,
		"small.html": "<p>hi</p>",
		"image.png":  page,
		"noise.txt":  string(noise),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	viper.Set("paths", []string{dir})
	newServer := func(enabled bool) *Webserver {
		viper.Set("compression", enabled)
		defer viper.Set("compression", false)
		c, err := cache.NewHashMapCache(source.Local{}, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Index(); err != nil {
			t.Fatal(err)
		}
		return &Webserver{Cache: c, Index404: []byte("/page.html")}
	}
	ws := newServer(true)

	do := func(ws *Webserver, method string, path string, headers ...string) *fasthttp.Response {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(method)
		ctx.Request.SetRequestURI(path)
		for i := 0; i < len(headers); i += 2 {
			ctx.Request.Header.Set(headers[i], headers[i+1])
		}
		ws.HandleFastHTTP(&ctx)
		return &ctx.Response
	}
	encoded := func(accept string) *fasthttp.Response {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if response := do(ws, "GET", "/page.html", "Accept-Encoding", accept); len(response.Header.ContentEncoding()) > 0 {
				return response
			}
		}
		t.Fatalf("%s: never compressed", accept)
		return nil
	}

	first := do(ws, "GET", "/page.html", "Accept-Encoding", "gzip, br")
	if len(first.Header.ContentEncoding()) != 0 || string(first.Body()) != page {
		t.Error("the first request should not wait for the compression")
	}
	plainTag := string(first.Header.Peek("ETag"))

	// One request is enough, even if the file was still loading
	time.Sleep(200 * time.Millisecond)
	if response := do(ws, "GET", "/page.html", "Accept-Encoding", "br"); string(response.Header.ContentEncoding()) != "br" {
		t.Error("the first request did not start the compression")
	}

	tags := map[string]string{}
	for _, test := range []struct {
		accept   string
		encoding string
		decode   func(*fasthttp.Response) ([]byte, error)
	}{
		{"gzip, deflate, br, zstd", "br", (*fasthttp.Response).BodyUnbrotli},
		{"gzip", "gzip", (*fasthttp.Response).BodyGunzip},
		{"br;q=0, gzip", "gzip", (*fasthttp.Response).BodyGunzip},
	} {
		response := encoded(test.accept)
		if got := string(response.Header.ContentEncoding()); got != test.encoding {
			t.Fatalf("%s: got %s", test.accept, got)
		}
		if body, err := test.decode(response); err != nil || string(body) != page {
			t.Errorf("%s: wrong content, %v", test.accept, err)
		}
		if got := len(response.Body()); got > len(page)/5 {
			t.Errorf("%s: %d of %d bytes", test.accept, got, len(page))
		}
		if got := string(response.Header.ContentType()); got != "text/html; charset=utf-8" {
			t.Errorf("%s: type %s", test.accept, got)
		}
		if got := string(response.Header.Peek("Vary")); got != "Accept-Encoding" {
			t.Errorf("%s: Vary %q", test.accept, got)
		}
		tags[test.encoding] = string(response.Header.Peek("ETag"))
	}
	if tags["br"] != strings.TrimSuffix(plainTag, `"`)+`-br"` || tags["gzip"] == tags["br"] || tags["gzip"] == plainTag {
		t.Errorf("ETags must differ: %s, %v", plainTag, tags)
	}

	for name, test := range map[string]struct {
		method   string
		path     string
		headers  []string
		status   int
		encoding string
		vary     string
		length   int
	}{
		"no header":             {"GET", "/page.html", nil, 200, "", "Accept-Encoding", len(page)},
		"same copy":             {"GET", "/page.html", []string{"Accept-Encoding", "br", "If-None-Match", tags["br"]}, 304, "", "Accept-Encoding", 0},
		"other copy":            {"GET", "/page.html", []string{"Accept-Encoding", "br", "If-None-Match", plainTag}, 200, "br", "Accept-Encoding", -1},
		"head":                  {"HEAD", "/page.html", []string{"Accept-Encoding", "br"}, 200, "br", "Accept-Encoding", -1},
		"range":                 {"GET", "/page.html", []string{"Accept-Encoding", "br", "Range", "bytes=0-9"}, 206, "", "Accept-Encoding", 10},
		"resume of plain file":  {"GET", "/page.html", []string{"Accept-Encoding", "br", "Range", "bytes=10-", "If-Range", plainTag}, 206, "", "Accept-Encoding", len(page) - 10},
		"resume of copy":        {"GET", "/page.html", []string{"Accept-Encoding", "br", "Range", "bytes=10-", "If-Range", tags["br"]}, 200, "", "Accept-Encoding", len(page)},
		"fallback":              {"GET", "/missing", []string{"Accept-Encoding", "br"}, 200, "br", "Accept-Encoding", -1},
		"too small":             {"GET", "/small.html", []string{"Accept-Encoding", "br"}, 200, "", "", 9},
		"image":                 {"GET", "/image.png", []string{"Accept-Encoding", "br"}, 200, "", "", len(page)},
		"does not get smaller":  {"GET", "/noise.txt", []string{"Accept-Encoding", "gzip"}, 200, "", "Accept-Encoding", len(noise)},
		"only unknown encoding": {"GET", "/page.html", []string{"Accept-Encoding", "zstd"}, 200, "", "Accept-Encoding", len(page)},
	} {
		// Twice, as the first request may only start the compression
		do(ws, test.method, test.path, test.headers...)
		time.Sleep(10 * time.Millisecond)
		response := do(ws, test.method, test.path, test.headers...)
		if response.StatusCode() != test.status {
			t.Errorf("%s: status %d, want %d", name, response.StatusCode(), test.status)
		}
		if got := string(response.Header.ContentEncoding()); got != test.encoding {
			t.Errorf("%s: encoding %q, want %q", name, got, test.encoding)
		}
		if got := string(response.Header.Peek("Vary")); got != test.vary {
			t.Errorf("%s: Vary %q, want %q", name, got, test.vary)
		}
		if got := len(response.Body()); test.length >= 0 && got != test.length {
			t.Errorf("%s: %d bytes, want %d", name, got, test.length)
		}
	}

	off := newServer(false)
	for i := 0; i < 2; i++ {
		response := do(off, "GET", "/page.html", "Accept-Encoding", "br")
		if len(response.Header.ContentEncoding()) != 0 || len(response.Header.Peek("Vary")) != 0 {
			t.Error("compressed without the flag")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
