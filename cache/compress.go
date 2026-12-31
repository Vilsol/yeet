package cache

import (
	"bytes"
	"mime"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/rs/zerolog/log"
	"github.com/valyala/fasthttp"

	"github.com/Vilsol/yeet/buffer"
)

const (
	minCompressedSize = 1000
	maxCompressedSize = 10_000_000

	// Higher than usual, as every file is only compressed once
	brotliLevel = 6
	gzipLevel   = fasthttp.CompressBestCompression
)

// compressedCopy is empty until the copy is ready, and stays empty if it is not worth it
type compressedCopy struct {
	started atomic.Bool
	file    atomic.Pointer[buffer.ReplayBuffer]
}

type compressedCopies struct {
	brotli compressedCopy
	gzip   compressedCopy
}

func newCompressionSlots() chan struct{} {
	return make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))
}

func compressible(fileType string) bool {
	mediaType, _, err := mime.ParseMediaType(fileType)
	if err != nil {
		return false
	}

	switch mediaType {
	case "application/json", "application/javascript", "application/x-javascript", "application/xml", "application/wasm":
		return true
	}

	return strings.HasPrefix(mediaType, "text/") || strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml")
}

// allowCompression must be called before the download is shared
func (c *HashMapCache) allowCompression(current *download) {
	if current.ContentEncoding != "" || current.Size() < minCompressedSize || current.Size() > maxCompressedSize {
		return
	}

	copies := &compressedCopies{}
	current.Encoded = func(encoding string) (*buffer.ReplayBuffer, bool) {
		current.compressibleOnce.Do(func() {
			current.compressible = compressible(current.FileType())
		})
		if !current.compressible {
			return nil, false
		}

		var compressed *compressedCopy
		switch encoding {
		case "br":
			compressed = &copies.brotli
		case "gzip":
			compressed = &copies.gzip
		default:
			return nil, true
		}

		if file := compressed.file.Load(); file != nil {
			return file, true
		}
		if compressed.started.CompareAndSwap(false, true) {
			go c.compress(current, compressed, encoding)
		}
		return nil, true
	}
}

func (c *HashMapCache) compress(current *download, compressed *compressedCopy, encoding string) {
	<-current.loaded
	if !current.finished.Load() {
		return
	}

	c.compressions <- struct{}{}
	defer func() {
		<-c.compressions
	}()

	var content []byte
	if encoding == "gzip" {
		content = fasthttp.AppendGzipBytesLevel(nil, current.Bytes(), gzipLevel)
	} else {
		content = fasthttp.AppendBrotliBytesLevel(nil, current.Bytes(), brotliLevel)
	}

	if len(content) > current.Size()/10*9 {
		return
	}

	// The clone has no unused capacity
	file := buffer.NewFinishedBuffer(bytes.Clone(content), current.FileType())
	file.Meta = current.Meta
	file.ContentEncoding = encoding
	if strings.HasSuffix(file.ETag, `"`) {
		file.ETag = strings.TrimSuffix(file.ETag, `"`) + "-" + encoding + `"`
	}

	c.lock.Lock()
	defer c.lock.Unlock()

	if !current.attached {
		return
	}

	c.count(current, int64(file.Size()))
	compressed.file.Store(file)
	log.Debug().Msgf("Compressed file [%s][%d -> %d]", encoding, current.Size(), file.Size())
	c.enforceLimit()
}
