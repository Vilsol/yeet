package server

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/valyala/fasthttp"

	"github.com/Vilsol/yeet/buffer"
)

// Names in the exact form fasthttp uses, so it does not have to normalize them for every request
var (
	headerAcceptRanges    = []byte("Accept-Ranges")
	headerCacheControl    = []byte("Cache-Control")
	headerContentRange    = []byte("Content-Range")
	headerETag            = []byte("Etag")
	headerIfModifiedSince = []byte("If-Modified-Since")
	headerIfNoneMatch     = []byte("If-None-Match")
	headerIfRange         = []byte("If-Range")
	headerLastModified    = []byte("Last-Modified")
	headerRange           = []byte("Range")
	headerVary            = []byte("Vary")

	valueAcceptEncoding = []byte("Accept-Encoding")
	valueBytes          = []byte("bytes")
)

func serveFile(ctx *fasthttp.RequestCtx, file *buffer.ReplayBuffer, cacheControl string) {
	file, varies := negotiate(ctx, file)

	header := &ctx.Response.Header
	if cacheControl != "" {
		header.SetCanonical(headerCacheControl, []byte(cacheControl))
	}
	if file.ETag != "" {
		header.SetCanonical(headerETag, []byte(file.ETag))
	}
	if file.LastModified != "" {
		header.SetCanonical(headerLastModified, []byte(file.LastModified))
	}

	if file.ContentEncoding != "" {
		header.SetContentEncoding(file.ContentEncoding)
	}
	if varies {
		header.SetCanonical(headerVary, valueAcceptEncoding)
	}

	if notModified(ctx, file) {
		ctx.NotModified()
		return
	}

	header.SetCanonical(headerAcceptRanges, valueBytes)

	if wantsRange(ctx, file) {
		start, end, err := fasthttp.ParseByteRange(ctx.Request.Header.PeekCanonical(headerRange), file.Size())
		if err != nil {
			header.SetCanonical(headerContentRange, []byte("bytes */"+strconv.Itoa(file.Size())))
			ctx.SetStatusCode(fasthttp.StatusRequestedRangeNotSatisfiable)
			return
		}

		header.SetContentRange(start, end, file.Size())
		ctx.SetStatusCode(fasthttp.StatusPartialContent)
		ctx.SetContentType(file.FileType())
		ctx.SetBodyStream(file.ViewRange(start, end-start+1), end-start+1)
		return
	}

	ctx.SetContentType(file.FileType())
	ctx.SetBodyStream(file.View(), file.Size())
}

// negotiate picks a compressed copy if the client accepts it, and reports if the
// response depends on what the client accepts
func negotiate(ctx *fasthttp.RequestCtx, file *buffer.ReplayBuffer) (*buffer.ReplayBuffer, bool) {
	if file.Encoded == nil {
		return file, file.ContentEncoding != ""
	}

	encoding := ""
	switch header := &ctx.Request.Header; {
	case len(header.PeekCanonical(headerRange)) > 0:
		// Ranges are always from the original
	case header.HasAcceptEncoding("br"):
		encoding = "br"
	case header.HasAcceptEncoding("gzip"):
		encoding = "gzip"
	}

	compressed, possible := file.Encoded(encoding)
	if compressed != nil {
		return compressed, true
	}
	return file, possible
}

func notModified(ctx *fasthttp.RequestCtx, file *buffer.ReplayBuffer) bool {
	if !ctx.IsGet() && !ctx.IsHead() {
		return false
	}

	if tags := ctx.Request.Header.PeekCanonical(headerIfNoneMatch); len(tags) > 0 {
		return matchesETag(string(tags), file.ETag)
	}

	if file.LastModified == "" || len(ctx.Request.Header.PeekCanonical(headerIfModifiedSince)) == 0 {
		return false
	}

	lastModified, err := fasthttp.ParseHTTPDate([]byte(file.LastModified))
	return err == nil && !ctx.IfModifiedSince(lastModified)
}

func matchesETag(tags string, etag string) bool {
	if etag == "" {
		return false
	}

	for _, tag := range strings.Split(tags, ",") {
		tag = strings.TrimSpace(tag)
		if tag == "*" || strings.TrimPrefix(tag, "W/") == strings.TrimPrefix(etag, "W/") {
			return true
		}
	}

	return false
}

// wantsRange is false for everything that is answered with the full file instead
func wantsRange(ctx *fasthttp.RequestCtx, file *buffer.ReplayBuffer) bool {
	requested := ctx.Request.Header.PeekCanonical(headerRange)
	if len(requested) == 0 || !ctx.IsGet() || file.Size() == 0 || !bytes.HasPrefix(requested, []byte("bytes=")) || bytes.IndexByte(requested, ',') >= 0 {
		return false
	}

	// Resuming only works if the file is still the same
	condition := string(ctx.Request.Header.PeekCanonical(headerIfRange))
	return condition == "" ||
		condition == file.ETag && !strings.HasPrefix(condition, "W/") ||
		condition == file.LastModified
}
