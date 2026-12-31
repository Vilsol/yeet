package buffer

import (
	"io"
	"net/http"
	"sync"
)

var _ io.Reader = (*ReplayBufferView)(nil)

type ReplayBuffer struct {
	upstream io.ReadCloser
	buffer   []byte
	allowed  int
	wait     chan interface{}
	err      error
	done     bool
	lock     sync.RWMutex
	fileType string
	onDone   func(*ReplayBuffer)
	size     int
}

type ReplayBufferView struct {
	*ReplayBuffer
	offset int
}

func NewReplayBuffer(size int, fileType string, upstream io.ReadCloser) *ReplayBuffer {
	return &ReplayBuffer{
		upstream: upstream,
		buffer:   make([]byte, 0, 512),
		wait:     make(chan interface{}, 0),
		lock:     sync.RWMutex{},
		fileType: fileType,
		size:     size,
	}
}

func (r *ReplayBuffer) SetOnDone(onDone func(*ReplayBuffer)) {
	r.onDone = onDone
}

func (r *ReplayBuffer) Size() int {
	return r.size
}

func (r *ReplayBuffer) Buffer() []byte {
	return r.buffer
}

func (r *ReplayBuffer) Process() error {
	defer func() {
		// Ignore error on closing
		_ = r.upstream.Close()
	}()

	for {
		// Expand buffer if full
		r.lock.Lock()
		if len(r.buffer) == cap(r.buffer) {
			r.buffer = append(r.buffer, 0)[:len(r.buffer)]
		}
		r.lock.Unlock()

		// Read bytes from upstream
		n, err := r.upstream.Read(r.buffer[len(r.buffer):cap(r.buffer)])

		// Lock before start mutating values
		r.lock.Lock()

		r.buffer = r.buffer[:len(r.buffer)+n]
		r.allowed += n

		// Handle error case
		if err != nil {
			r.err = err
			if r.err == io.EOF {
				r.err = nil
			}

			// Try to detect filetype if we haven't already
			if r.fileType == "" {
				r.fileType = http.DetectContentType(r.buffer)
			}

			if r.err == nil && r.onDone != nil {
				r.onDone(r)
			}

			// Notify downstream of error
			r.done = true
			close(r.wait)

			r.lock.Unlock()

			return r.err
		}

		// Try to detect filetype if we haven't already
		if r.fileType == "" {
			r.fileType = http.DetectContentType(r.buffer)
		}

		// Notify downstream of new bytes available
		close(r.wait)
		r.wait = make(chan interface{})

		// Release lock
		r.lock.Unlock()
	}
}

func (r *ReplayBuffer) View() *ReplayBufferView {
	return &ReplayBufferView{
		ReplayBuffer: r,
	}
}

func (r *ReplayBuffer) FileType() string {
	if r.fileType == "" {
		r.lock.RLock()
		waiter := r.wait
		r.lock.RUnlock()
		<-waiter
	}

	return r.fileType
}

func (r *ReplayBufferView) Read(p []byte) (int, error) {
	r.lock.RLock()
	if r.err != nil {
		return 0, r.err
	}

	if r.done {
		n := copy(p, r.buffer[r.offset:r.allowed])
		r.offset += n

		if r.offset >= r.size {
			return n, io.EOF
		}

		return n, nil
	}

	atLimit := r.offset >= r.allowed
	waiter := r.wait

	r.lock.RUnlock()

	if atLimit {
		<-waiter
	}

	r.lock.RLock()
	n := copy(p, r.buffer[r.offset:r.allowed])
	r.offset += n

	if r.offset >= r.size && r.done {
		return n, io.EOF
	}

	err := r.err
	r.lock.RUnlock()

	return n, err
}
