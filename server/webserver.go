package server

import (
	"context"
	"net"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"syscall"
	"time"

	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"
	"github.com/valyala/fasthttp"
	"github.com/valyala/fasthttp/fasthttpadaptor"

	"github.com/Vilsol/yeet/cache"
)

func Run(c cache.Cache) error {
	ws := &Webserver{
		Cache:        c,
		CacheControl: viper.GetString("cache-control"),
	}

	if viper.GetString("404-fallback") != "" {
		ws.Index404 = []byte("/" + viper.GetString("404-fallback"))
	} else if viper.GetBool("404-index") {
		ws.Index404 = []byte("/" + viper.GetString("index.file"))
	}

	if exclude := viper.GetString("404-exclude"); exclude != "" {
		r, err := regexp.Compile(exclude)
		if err != nil {
			return errors.Wrap(err, "failed to compile 404 exclude regex")
		}
		ws.Exclude404 = r
	}

	address := viper.GetString("host") + ":" + strconv.Itoa(viper.GetInt("port"))

	ln, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}

	handler := ws.HandleFastHTTP
	if viper.GetString("bot.proxy") != "" {
		r, err := regexp.Compile(`(?i)` + viper.GetString("bot.agents"))
		if err != nil {
			return errors.Wrap(err, "failed to compile bot proxy regex")
		}

		proxy, err := url.Parse(viper.GetString("bot.proxy"))
		if err != nil {
			return errors.Wrap(err, "failed to parse bot proxy url")
		}

		reverseProxy := httputil.NewSingleHostReverseProxy(proxy)
		proxyHandler := fasthttpadaptor.NewFastHTTPHandler(reverseProxy)
		timeoutHandler := fasthttp.TimeoutHandler(proxyHandler, time.Minute, "connection timed out")

		handler = ws.HandleFastHTTPWithBotProxy(r, timeoutHandler)
	}

	cert, key := viper.GetString("tls.cert"), viper.GetString("tls.key")
	if cert != "" && key != "" {
		log.Info().Msgf("Starting webserver with TLS on %s", address)
	} else {
		log.Info().Msgf("Starting webserver on %s", address)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A second signal stops immediately
	context.AfterFunc(ctx, stop)

	return serve(ctx, ln, handler, cert, key, defaultLimits)
}

type Webserver struct {
	Cache    cache.Cache
	Index404 []byte

	// CacheControl is the header for files that do not bring their own
	CacheControl string

	// Exclude404 matches paths that never get the fallback
	Exclude404 *regexp.Regexp
}

func (h *Webserver) HandleFastHTTP(ctx *fasthttp.RequestCtx) {
	file, failed := h.Cache.Get(ctx.Path(), ctx.Host())
	if file != nil {
		cacheControl := file.CacheControl
		if cacheControl == "" {
			cacheControl = h.CacheControl
		}
		serveFile(ctx, file, cacheControl)
		return
	}

	if failed {
		ctx.SetStatusCode(500)
		return
	}

	if h.Exclude404 != nil && h.Exclude404.Match(ctx.Path()) {
		// The file may exist once a newer version is deployed
		ctx.Response.Header.Set("Cache-Control", "no-store")
		ctx.SetStatusCode(404)
		return
	}

	if h.Index404 != nil {
		file, failed := h.Cache.Get(h.Index404, ctx.Host())
		if file != nil {
			// The real file may exist later, so the fallback must not stick
			serveFile(ctx, file, "no-cache")
			return
		} else if failed {
			ctx.SetStatusCode(500)
			return
		}
	}

	ctx.SetStatusCode(404)
}

func (h *Webserver) HandleFastHTTPWithBotProxy(botHeaderRegex *regexp.Regexp, proxy fasthttp.RequestHandler) func(ctx *fasthttp.RequestCtx) {
	return func(ctx *fasthttp.RequestCtx) {
		if ctx.UserAgent() == nil || !botHeaderRegex.Match(ctx.UserAgent()) {
			h.HandleFastHTTP(ctx)
		} else {
			proxy(ctx)
		}
	}
}
