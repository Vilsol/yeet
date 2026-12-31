package server

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/valyala/fasthttp"

	"github.com/Vilsol/yeet/buffer"
)

func serveFile(ctx *fasthttp.RequestCtx, file *buffer.ReplayBuffer, cacheControl string) {
	header := &ctx.Response.Header
	if cacheControl != "" {
		header.Set("Cache-Control", cacheControl)
	}
	if file.ETag != "" {
		header.Set("ETag", file.ETag)
	}
	if file.LastModified != "" {
		header.Set("Last-Modified", file.LastModified)
	}

	if notModified(ctx, file) {
		ctx.NotModified()
		return
	}

	header.Set("Accept-Ranges", "bytes")

	if wantsRange(ctx, file) {
		start, end, err := fasthttp.ParseByteRange(ctx.Request.Header.Peek("Range"), file.Size())
		if err != nil {
			header.Set("Content-Range", "bytes */"+strconv.Itoa(file.Size()))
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

func notModified(ctx *fasthttp.RequestCtx, file *buffer.ReplayBuffer) bool {
	if !ctx.IsGet() && !ctx.IsHead() {
		return false
	}

	if tags := ctx.Request.Header.Peek("If-None-Match"); len(tags) > 0 {
		return matchesETag(string(tags), file.ETag)
	}

	if file.LastModified == "" || len(ctx.Request.Header.Peek("If-Modified-Since")) == 0 {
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
	requested := ctx.Request.Header.Peek("Range")
	if !ctx.IsGet() || file.Size() == 0 || !bytes.HasPrefix(requested, []byte("bytes=")) || bytes.IndexByte(requested, ',') >= 0 {
		return false
	}

	// Resuming only works if the file is still the same
	condition := string(ctx.Request.Header.Peek("If-Range"))
	return condition == "" ||
		condition == file.ETag && !strings.HasPrefix(condition, "W/") ||
		condition == file.LastModified
}
