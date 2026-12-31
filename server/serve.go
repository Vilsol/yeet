package server

import (
	"context"
	"net"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/valyala/fasthttp"
)

type limits struct {
	// read is for receiving a whole request
	read time.Duration
	// idle is for waiting between requests, load balancers often use 60 seconds and should close first
	idle time.Duration
	// write is for sending without any progress
	write time.Duration
	// shutdown is for finishing running responses
	shutdown time.Duration
}

var defaultLimits = limits{
	read:     30 * time.Second,
	idle:     75 * time.Second,
	write:    30 * time.Second,
	shutdown: 30 * time.Second,
}

// serve runs until the context is done, and then finishes the running responses
func serve(ctx context.Context, ln net.Listener, handler fasthttp.RequestHandler, cert string, key string, limits limits) error {
	server := &fasthttp.Server{
		Handler:         handler,
		ReadTimeout:     limits.read,
		IdleTimeout:     limits.idle,
		CloseOnShutdown: true,
	}
	ln = &progressListener{Listener: ln, timeout: limits.write}

	stopped := make(chan error, 1)
	go func() {
		if cert != "" && key != "" {
			stopped <- server.ServeTLS(ln, cert, key)
		} else {
			stopped <- server.Serve(ln)
		}
	}()

	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
	}

	log.Info().Msgf("Shutting down, waiting up to %s for running requests", limits.shutdown)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), limits.shutdown)
	defer cancel()
	if err := server.ShutdownWithContext(shutdownCtx); err != nil {
		log.Warn().Err(err).Msg("some requests did not finish in time")
	}

	return nil
}

type progressListener struct {
	net.Listener
	timeout time.Duration
}

func (l *progressListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}

	return &progressConn{Conn: conn, timeout: l.timeout}, nil
}

const progressSize = 64 * 1024

// progressConn fails once the client stops reading. The write timeout of fasthttp is for
// the whole response instead, which would cut off large files on slow connections.
type progressConn struct {
	net.Conn
	timeout time.Duration
	renewed time.Time
}

func (c *progressConn) Write(p []byte) (int, error) {
	written := 0
	for {
		// Renewing it for every small response would be noticeable, and an earlier
		// deadline still leaves three quarters of the time
		if now := time.Now(); now.Sub(c.renewed) > c.timeout/4 {
			if err := c.Conn.SetWriteDeadline(now.Add(c.timeout)); err != nil {
				return written, err
			}
			c.renewed = now
		}

		n, err := c.Conn.Write(p[written:min(written+progressSize, len(p))])
		written += n
		if err != nil || written == len(p) {
			return written, err
		}
	}
}
