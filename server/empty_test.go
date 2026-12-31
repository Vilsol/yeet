package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/valyala/fasthttp"

	"github.com/Vilsol/yeet/cache"
	"github.com/Vilsol/yeet/source"
)

func TestEmptyFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "empty.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}

	viper.Set("paths", []string{dir})
	c, err := cache.NewHashMapCache(source.Local{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Index(); err != nil {
		t.Fatal(err)
	}

	for name, test := range map[string]struct {
		fallback []byte
		path     string
		status   int
	}{
		"empty":          {nil, "/empty.txt", 200},
		"missing":        {nil, "/missing.txt", 404},
		"empty fallback": {[]byte("/empty.txt"), "/missing.txt", 200},
	} {
		ws := &Webserver{Cache: c, Index404: test.fallback}
		var ctx fasthttp.RequestCtx
		ctx.Request.SetRequestURI(test.path)
		ws.HandleFastHTTP(&ctx)
		if status := ctx.Response.StatusCode(); status != test.status {
			t.Errorf("%s: status %d, want %d", name, status, test.status)
		}
		if body := ctx.Response.Body(); len(body) != 0 {
			t.Errorf("%s: body %q", name, body)
		}
	}
}
