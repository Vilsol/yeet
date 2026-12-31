package server

import (
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/Vilsol/yeet/cache"
	"github.com/Vilsol/yeet/source"
)

func TestRunAcceptsMethods(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := ln.Addr().(*net.TCPAddr)
	_ = ln.Close()

	viper.Set("host", "127.0.0.1")
	viper.Set("port", address.Port)
	viper.Set("paths", []string{"."})

	c, err := cache.NewHashMapCache(source.Local{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Index(); err != nil {
		t.Fatal(err)
	}

	failed := make(chan error, 1)
	go func() {
		failed <- Run(c)
	}()

	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		conn, err := net.Dial("tcp", address.String())
		if err == nil {
			_ = conn.Close()
			break
		}
		select {
		case err := <-failed:
			t.Fatal(err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}

	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
		req, err := http.NewRequest(method, "http://"+address.String()+"/webserver.go", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d", method, resp.StatusCode)
		}
	}
}
