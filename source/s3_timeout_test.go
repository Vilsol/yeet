package source

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Vilsol/yeet/buffer"
)

func getFile(t *testing.T, url string) *buffer.ReplayBuffer {
	t.Helper()
	s, err := NewS3("bucket", "key", "secret", url, "region")
	if err != nil {
		t.Fatal(err)
	}
	replayBuffer, _ := s.Get("/a.txt", nil)
	if replayBuffer == nil {
		t.Fatal("no file")
	}
	return replayBuffer
}

func withReadTimeout(t *testing.T, timeout time.Duration) {
	old := httpClient
	httpClient = newHTTPClient(timeout)
	t.Cleanup(func() {
		httpClient = old
	})
}

func TestStalledDownloadFails(t *testing.T) {
	withReadTimeout(t, 200*time.Millisecond)

	var requests atomic.Int32
	stop := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = w.Write([]byte("hello"))
		if requests.Add(1) == 1 {
			w.(http.Flusher).Flush()
			<-stop
			return
		}
		_, _ = w.Write([]byte("world"))
	}))
	defer server.Close()
	defer close(stop)

	stalled := getFile(t, server.URL)
	results := make(chan error, 3)
	for i := 0; i < cap(results); i++ {
		go func() {
			_, err := io.ReadAll(stalled.View())
			results <- err
		}()
	}
	go func() {
		_ = stalled.Process()
	}()
	for i := 0; i < cap(results); i++ {
		select {
		case err := <-results:
			if err == nil {
				t.Error("stalled download looked complete")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("still waiting for a stalled download")
		}
	}

	next := getFile(t, server.URL)
	if err := next.Process(); err != nil {
		t.Fatal(err)
	}
	if content, err := io.ReadAll(next.View()); string(content) != "helloworld" || err != nil {
		t.Errorf("got %q, %v", content, err)
	}
}

func TestSlowDownloadCompletes(t *testing.T) {
	withReadTimeout(t, 400*time.Millisecond)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "8")
		for i := 0; i < 8; i++ {
			_, _ = w.Write([]byte("x"))
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	}))
	defer server.Close()

	if err := getFile(t, server.URL).Process(); err != nil {
		t.Error(err)
	}
}

func TestClientsShareConnections(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("hello"))
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.Start()
	defer server.Close()

	for i := 0; i < 5; i++ {
		if err := getFile(t, server.URL).Process(); err != nil {
			t.Fatal(err)
		}
	}
	if got := connections.Load(); got != 1 {
		t.Errorf("5 clients opened %d connections", got)
	}
}
