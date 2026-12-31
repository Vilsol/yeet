package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/valyala/fasthttp"
)

var testLimits = limits{read: 300 * time.Millisecond, idle: 300 * time.Millisecond, write: 300 * time.Millisecond, shutdown: 5 * time.Second}

type testServer struct {
	address string
	secure  bool
	stop    context.CancelFunc
	stopped chan error
}

func (s *testServer) dial(t *testing.T) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", s.address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
	})
	if !s.secure {
		return conn
	}
	secure := tls.Client(conn, &tls.Config{InsecureSkipVerify: true})
	if err := secure.Handshake(); err != nil {
		t.Fatal(err)
	}
	return secure
}

func startServer(t *testing.T, secure bool, limits limits, handler fasthttp.RequestHandler) *testServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	cert, key := "", ""
	if secure {
		cert, key = writeCertificate(t)
	}

	ctx, stop := context.WithCancel(context.Background())
	s := &testServer{address: ln.Addr().String(), secure: secure, stop: stop, stopped: make(chan error, 1)}
	go func() {
		s.stopped <- serve(ctx, ln, handler, cert, key, limits)
	}()
	t.Cleanup(stop)
	return s
}

func writeCertificate(t *testing.T) (string, string) {
	t.Helper()
	other := httptest.NewTLSServer(http.NotFoundHandler())
	defer other.Close()
	certificate := other.TLS.Certificates[0]
	private, err := x509.MarshalPKCS8PrivateKey(certificate.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	for path, block := range map[string]*pem.Block{
		cert: {Type: "CERTIFICATE", Bytes: certificate.Certificate[0]},
		key:  {Type: "PRIVATE KEY", Bytes: private},
	} {
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return cert, key
}

func forEachProtocol(t *testing.T, test func(t *testing.T, secure bool)) {
	t.Run("http", func(t *testing.T) {
		t.Parallel()
		test(t, false)
	})
	t.Run("tls", func(t *testing.T) {
		t.Parallel()
		test(t, true)
	})
}

type closingBody struct {
	*bytes.Reader
	closed chan struct{}
}

func (c *closingBody) Close() error {
	close(c.closed)
	return nil
}

const request = "GET / HTTP/1.1\r\nHost: localhost\r\n\r\n"

func TestHalfSentRequestIsClosed(t *testing.T) {
	forEachProtocol(t, func(t *testing.T, secure bool) {
		conn := startServer(t, secure, testLimits, func(*fasthttp.RequestCtx) {}).dial(t)
		if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: loc")); err != nil {
			t.Fatal(err)
		}

		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.Copy(io.Discard, conn); err != nil && os.IsTimeout(err) {
			t.Error("connection is still open")
		}
	})
}

func TestStalledReaderIsClosed(t *testing.T) {
	forEachProtocol(t, func(t *testing.T, secure bool) {
		body := &closingBody{Reader: bytes.NewReader(make([]byte, 50_000_000)), closed: make(chan struct{})}
		conn := startServer(t, secure, testLimits, func(ctx *fasthttp.RequestCtx) {
			ctx.SetBodyStream(body, body.Len())
		}).dial(t)
		if _, err := conn.Write([]byte(request)); err != nil {
			t.Fatal(err)
		}

		select {
		case <-body.closed:
		case <-time.After(5 * time.Second):
			t.Error("still sending to a client that does not read")
		}
	})
}

func TestSlowReaderGetsEverything(t *testing.T) {
	forEachProtocol(t, func(t *testing.T, secure bool) {
		const size = 20_000_000
		conn := startServer(t, secure, testLimits, func(ctx *fasthttp.RequestCtx) {
			ctx.SetBodyStream(bytes.NewReader(make([]byte, size)), size)
		}).dial(t)
		if _, err := conn.Write([]byte(request)); err != nil {
			t.Fatal(err)
		}

		received := 0
		started := time.Now()
		chunk := make([]byte, 128*1024)
		for received < size {
			n, err := io.ReadFull(conn, chunk[:min(len(chunk), size-received)])
			received += n
			if err != nil {
				t.Fatalf("stopped after %d of %d bytes: %v", received, size, err)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if took := time.Since(started); took < 2*testLimits.write {
			t.Errorf("only took %s, which does not test the limit", took)
		}
	})
}

// slowBody needs about 400ms
type slowBody struct {
	left int
}

func (s *slowBody) Read(p []byte) (int, error) {
	if s.left == 0 {
		return 0, io.EOF
	}
	time.Sleep(20 * time.Millisecond)
	s.left--
	p[0] = 'x'
	return 1, nil
}

func TestShutdownFinishesResponses(t *testing.T) {
	forEachProtocol(t, func(t *testing.T, secure bool) {
		started := make(chan struct{})
		s := startServer(t, secure, testLimits, func(ctx *fasthttp.RequestCtx) {
			ctx.SetBodyStream(&slowBody{left: 20}, 20)
			close(started)
		})
		conn := s.dial(t)
		if _, err := conn.Write([]byte(request)); err != nil {
			t.Fatal(err)
		}
		<-started
		s.stop()

		response, err := io.ReadAll(conn)
		if err != nil || !bytes.HasSuffix(response, bytes.Repeat([]byte("x"), 20)) {
			t.Errorf("got %q, %v", response, err)
		}
		select {
		case err := <-s.stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("server did not stop")
		}
		if conn, err := net.Dial("tcp", s.address); err == nil {
			_ = conn.Close()
			t.Error("still accepts connections")
		}
	})
}

func TestShutdownGivesUp(t *testing.T) {
	limits := testLimits
	limits.shutdown = 200 * time.Millisecond
	started := make(chan struct{})
	s := startServer(t, false, limits, func(ctx *fasthttp.RequestCtx) {
		ctx.SetBodyStream(&slowBody{left: 200}, 200)
		close(started)
	})
	if _, err := s.dial(t).Write([]byte(request)); err != nil {
		t.Fatal(err)
	}
	<-started
	s.stop()

	select {
	case err := <-s.stopped:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		t.Error("server did not stop")
	}
}
