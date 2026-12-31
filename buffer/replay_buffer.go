package buffer

import (
	"bytes"
	"io"
	"net/http"
	"sync"

	"github.com/pkg/errors"
)

// http.DetectContentType looks at no more than this
const sniffLen = 512

var ErrTooLong = errors.New("upstream is longer than expected")

var _ io.Reader = (*ReplayBufferView)(nil)

// Meta holds response headers that come from the upstream, empty if unknown
type Meta struct {
	ETag         string
	LastModified string
	CacheControl string
	// ContentEncoding is how the content itself is stored, for example gzip
	ContentEncoding string
}

type ReplayBuffer struct {
	// Meta and Encoded may only be changed before the buffer is shared
	Meta

	// Encoded returns a compressed copy, or nil if there is none yet, and if the file is
	// of a type that gets compressed at all. It is not set if compression is not possible.
	Encoded func(encoding string) (*ReplayBuffer, bool)

	upstream io.ReadCloser
	buffer   []byte
	allowed  int
	wait     chan interface{}
	err      error
	done     bool
	lock     sync.RWMutex
	fileType string
	size     int
}

type ReplayBufferView struct {
	*ReplayBuffer
	offset int
}

func NewReplayBuffer(size int, fileType string, upstream io.ReadCloser) *ReplayBuffer {
	return &ReplayBuffer{
		upstream: upstream,
		// The extra byte reveals an upstream that is longer than expected
		buffer:   make([]byte, size+1),
		wait:     make(chan interface{}),
		fileType: fileType,
		size:     size,
	}
}

// NewFinishedBuffer needs no upstream and no processing
func NewFinishedBuffer(content []byte, fileType string) *ReplayBuffer {
	return &ReplayBuffer{
		buffer:   content,
		allowed:  len(content),
		done:     true,
		fileType: fileType,
		size:     len(content),
	}
}

// Bytes is the whole content, it must not be used before Process was successful
func (r *ReplayBuffer) Bytes() []byte {
	return r.buffer[:r.size]
}

func (r *ReplayBuffer) Size() int {
	return r.size
}

func (r *ReplayBuffer) Process() error {
	defer func() {
		// Ignore error on closing
		_ = r.upstream.Close()
	}()

	for {
		// Views never look past allowed, so this part needs no lock
		n, err := r.upstream.Read(r.buffer[r.allowed:])

		if r.advance(n, err) {
			return r.err
		}
	}
}

// advance publishes n new bytes and reports whether the upstream is finished
func (r *ReplayBuffer) advance(n int, err error) bool {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.allowed += n

	switch {
	case r.allowed > r.size:
		r.allowed = r.size
		err = ErrTooLong
	case err == io.EOF && r.allowed < r.size:
		err = io.ErrUnexpectedEOF
	}

	r.done = err != nil
	if err != io.EOF {
		r.err = err
	}

	if r.fileType == "" && (r.done || r.allowed >= sniffLen) {
		r.fileType = http.DetectContentType(r.buffer[:r.allowed])
	}

	// Wake up everyone waiting for new bytes
	close(r.wait)
	if !r.done {
		r.wait = make(chan interface{})
	}

	return r.done
}

func (r *ReplayBuffer) View() io.Reader {
	r.lock.RLock()
	defer r.lock.RUnlock()

	if r.done && r.err == nil {
		return bytes.NewReader(r.buffer[:r.size])
	}

	return &ReplayBufferView{
		ReplayBuffer: r,
	}
}

// ViewRange is a view of a part of the content, which must be within the size
func (r *ReplayBuffer) ViewRange(start int, length int) io.Reader {
	r.lock.RLock()
	defer r.lock.RUnlock()

	if r.done && r.err == nil {
		return bytes.NewReader(r.buffer[start : start+length])
	}

	return io.LimitReader(&ReplayBufferView{
		ReplayBuffer: r,
		offset:       start,
	}, int64(length))
}

func (r *ReplayBuffer) FileType() string {
	for {
		r.lock.RLock()
		fileType, waiter := r.fileType, r.wait
		r.lock.RUnlock()

		if fileType != "" {
			return fileType
		}

		<-waiter
	}
}

func (r *ReplayBufferView) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	for {
		r.lock.RLock()
		n := 0
		if r.offset < r.allowed {
			n = copy(p, r.buffer[r.offset:r.allowed])
		}
		done, err, waiter := r.done, r.err, r.wait
		r.lock.RUnlock()

		if n > 0 {
			r.offset += n
			return n, nil
		}

		if done {
			if err == nil {
				err = io.EOF
			}
			return 0, err
		}

		<-waiter
	}
}
