package buffer

import (
	"bytes"
	"crypto/rand"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/MarvinJWendt/testza"
	"github.com/pkg/errors"
)

type StreamThrottler struct {
	upstream io.Reader
}

func (r *StreamThrottler) Read(p []byte) (int, error) {
	time.Sleep(time.Duration(len(p) * int(time.Nanosecond) * 10))
	return r.upstream.Read(p)
}

func (r *StreamThrottler) Close() error {
	return nil
}

func TestReplayBuffer(t *testing.T) {
	randomBuffer := make([]byte, 10_000_000) // ~10MB

	_, err := rand.Read(randomBuffer)
	testza.AssertNoError(t, err)

	upstream := bytes.NewReader(randomBuffer)
	throttler := &StreamThrottler{upstream: upstream}

	buffer := NewReplayBuffer(len(randomBuffer), "text/plain", throttler)

	wg := sync.WaitGroup{}

	// Start reader before the processor
	wg.Add(1)
	go func() {
		defer wg.Done()
		all, err := io.ReadAll(buffer.View())
		testza.AssertNoError(t, err)
		testza.AssertEqual(t, randomBuffer, all)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		testza.AssertNoError(t, buffer.Process())
	}()

	// Start reader right after processor
	wg.Add(1)
	go func() {
		defer wg.Done()
		all, err := io.ReadAll(buffer.View())
		testza.AssertNoError(t, err)
		testza.AssertEqual(t, randomBuffer, all)
	}()

	// Start reader 10ms after processor
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(time.Millisecond * 10)
		all, err := io.ReadAll(buffer.View())
		testza.AssertNoError(t, err)
		testza.AssertEqual(t, randomBuffer, all)
	}()

	wg.Wait()

	// Start reader after processing is done
	all, err := io.ReadAll(buffer.View())
	testza.AssertNoError(t, err)
	testza.AssertEqual(t, randomBuffer, all)
}

type ErroringStream struct {
	err error
}

func (e ErroringStream) Read(_ []byte) (n int, err error) {
	return 0, e.err
}

func (e ErroringStream) Close() error {
	return nil
}

func TestReplayBufferErroring(t *testing.T) {
	expectedError := errors.New("sample_error")
	erroring := &ErroringStream{err: expectedError}

	buffer := NewReplayBuffer(0, "text/plain", erroring)

	wg := sync.WaitGroup{}

	// Start reader before the processor
	wg.Add(1)
	go func() {
		defer wg.Done()
		all, err := io.ReadAll(buffer.View())
		testza.AssertLen(t, all, 0)
		testza.AssertErrorIs(t, err, expectedError)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		testza.AssertErrorIs(t, buffer.Process(), expectedError)
	}()

	// Start reader right after processor
	wg.Add(1)
	go func() {
		defer wg.Done()
		all, err := io.ReadAll(buffer.View())
		testza.AssertLen(t, all, 0)
		testza.AssertErrorIs(t, err, expectedError)
	}()

	// Start reader 10ms after processor
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(time.Millisecond * 10)
		all, err := io.ReadAll(buffer.View())
		testza.AssertLen(t, all, 0)
		testza.AssertErrorIs(t, err, expectedError)
	}()

	wg.Wait()

	// Start reader after processing is done
	all, err := io.ReadAll(buffer.View())
	testza.AssertLen(t, all, 0)
	testza.AssertErrorIs(t, err, expectedError)
}

type ChunkedStream struct {
	chunks [][]byte
	err    error
}

func (c *ChunkedStream) Read(p []byte) (int, error) {
	if len(c.chunks) == 0 {
		return 0, c.err
	}
	n := copy(p, c.chunks[0])
	c.chunks[0] = c.chunks[0][n:]
	if len(c.chunks[0]) == 0 {
		c.chunks = c.chunks[1:]
	}
	return n, nil
}

func (c *ChunkedStream) Close() error {
	return nil
}

func TestReplayBufferFailures(t *testing.T) {
	reset := errors.New("connection reset")

	for name, test := range map[string]struct {
		size     int
		err      error
		data     string
		expected error
	}{
		"short upstream":     {size: 10, err: io.EOF, data: "hello", expected: io.ErrUnexpectedEOF},
		"long upstream":      {size: 5, err: io.EOF, data: "hello", expected: ErrTooLong},
		"error after a part": {size: 10, err: reset, data: "hello", expected: reset},
	} {
		t.Run(name, func(t *testing.T) {
			chunks := [][]byte{[]byte("hel"), []byte("lo")}
			if test.expected == ErrTooLong {
				chunks = append(chunks, []byte(" world"))
			}
			buffer := NewReplayBuffer(test.size, "text/plain", &ChunkedStream{chunks: chunks, err: test.err})

			early := buffer.View()
			if err := buffer.Process(); !errors.Is(err, test.expected) {
				t.Errorf("process: got %v, want %v", err, test.expected)
			}

			for when, view := range map[string]io.Reader{"early": early, "late": buffer.View()} {
				all, err := io.ReadAll(view)
				if string(all) != test.data || !errors.Is(err, test.expected) {
					t.Errorf("%s view: got %q, %v, want %q, %v", when, all, err, test.data, test.expected)
				}
			}
		})
	}
}

func TestReplayBufferDetectsTypeFromSmallChunks(t *testing.T) {
	chunks := [][]byte{[]byte("<"), []byte("ht"), []byte("ml><body>hi</body></html>")}
	size := 0
	for _, chunk := range chunks {
		size += len(chunk)
	}

	buffer := NewReplayBuffer(size, "", &ChunkedStream{chunks: chunks, err: io.EOF})
	go func() {
		_ = buffer.Process()
	}()

	testza.AssertEqual(t, "text/html; charset=utf-8", buffer.FileType())
}

func TestReplayBufferRange(t *testing.T) {
	reset := errors.New("connection reset")
	chunks := func() [][]byte {
		return [][]byte{[]byte("012"), []byte("345"), []byte("6789")}
	}

	buffer := NewReplayBuffer(10, "text/plain", &ChunkedStream{chunks: chunks(), err: io.EOF})
	early := map[string]io.Reader{"234": buffer.ViewRange(2, 3), "789": buffer.ViewRange(7, 3)}

	// Waits for bytes that have not been downloaded yet
	waiting := make(chan string)
	go func() {
		all, _ := io.ReadAll(buffer.ViewRange(8, 2))
		waiting <- string(all)
	}()
	time.Sleep(10 * time.Millisecond)

	testza.AssertNoError(t, buffer.Process())
	testza.AssertEqual(t, "89", <-waiting)
	early["0123456789"] = buffer.ViewRange(0, 10)
	early["5"] = buffer.ViewRange(5, 1)
	for expected, view := range early {
		all, err := io.ReadAll(view)
		testza.AssertNoError(t, err)
		testza.AssertEqual(t, expected, string(all))
	}

	broken := NewReplayBuffer(20, "text/plain", &ChunkedStream{chunks: chunks(), err: reset})
	view := broken.ViewRange(15, 5)
	_ = broken.Process()
	if all, err := io.ReadAll(view); len(all) != 0 || !errors.Is(err, reset) {
		t.Errorf("got %q, %v", all, err)
	}
}
