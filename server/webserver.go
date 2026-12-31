package server

import (
	"net"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"

	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
	"github.com/savsgio/atreugo/v11"
	"github.com/spf13/viper"
	"github.com/valyala/fasthttp"
	"github.com/valyala/fasthttp/fasthttpadaptor"

	"github.com/Vilsol/yeet/cache"
	"time"
)

func Run(c cache.Cache) error {
	ws := &Webserver{
		Cache: c,
	}

	if viper.GetString("404-fallback") != "" {
		ws.Index404 = []byte("/" + viper.GetString("404-fallback"))
	} else if viper.GetBool("404-index") {
		ws.Index404 = []byte("/" + viper.GetString("index-file"))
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

	if viper.GetString("tls.cert") != "" && viper.GetString("tls.key") != "" {
		log.Info().Msgf("Starting webserver with TLS on %s", address)
		return fasthttp.ServeTLS(ln, viper.GetString("tls.cert"), viper.GetString("tls.key"), handler)
	}

	log.Info().Msgf("Starting webserver on %s", address)

	server := atreugo.New(atreugo.Config{
		Addr: address,
	})

	server.GET("/{path:*}", func(ctx *atreugo.RequestCtx) error {
		handler(ctx.RequestCtx)
		return nil
	})

	return server.Serve(ln)
}

type Webserver struct {
	Cache    cache.Cache
	Index404 []byte

	// Exclude404 matches paths that never get the fallback
	Exclude404 *regexp.Regexp
}

func (h *Webserver) HandleFastHTTP(ctx *fasthttp.RequestCtx) {
	fileType, stream, size, failed := h.Cache.Get(ctx.Path(), ctx.Host())
	if size > 0 {
		ctx.SetContentType(fileType)
		ctx.SetBodyStream(stream, size)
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
		fileType, stream, size, failed := h.Cache.Get(h.Index404, ctx.Host())
		if size > 0 {
			ctx.SetContentType(fileType)
			ctx.SetBodyStream(stream, size)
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
