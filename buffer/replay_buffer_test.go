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
