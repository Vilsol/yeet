package server

import (
	"regexp"
	"testing"

	"github.com/spf13/viper"
	"github.com/valyala/fasthttp"

	"github.com/Vilsol/yeet/cache"
	"github.com/Vilsol/yeet/source"
)

func TestFallbackExclude(t *testing.T) {
	viper.Set("paths", []string{"."})
	c, err := cache.NewHashMapCache(source.Local{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Index(); err != nil {
		t.Fatal(err)
	}

	ws := &Webserver{Cache: c, Index404: []byte("/webserver.go"), Exclude404: regexp.MustCompile("^/_app/")}
	for path, want := range map[string]struct {
		status       int
		cacheControl string
	}{
		"/webserver_test.go":   {200, ""},
		"/some/page":           {200, "no-cache"},
		"/_app/entry/start.js": {404, "no-store"},
		"/other/_app/start.js": {200, "no-cache"},
	} {
		var ctx fasthttp.RequestCtx
		ctx.Request.SetRequestURI(path)
		ws.HandleFastHTTP(&ctx)
		if status := ctx.Response.StatusCode(); status != want.status {
			t.Errorf("%s: status %d, want %d", path, status, want.status)
		}
		if got := string(ctx.Response.Header.Peek("Cache-Control")); got != want.cacheControl {
			t.Errorf("%s: Cache-Control %q, want %q", path, got, want.cacheControl)
		}
	}
}
