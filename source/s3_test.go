package source

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewS3Endpoint(t *testing.T) {
	for endpoint, expected := range map[string]string{
		"s3.example.com":         "https://s3.example.com",
		"https://s3.example.com": "https://s3.example.com",
		"http://localhost:9000":  "http://localhost:9000",
	} {
		s, err := NewS3("bucket", "key", "secret", endpoint, "region")
		if err != nil {
			t.Fatal(err)
		}
		if got := *s.S3Client.Options().BaseEndpoint; got != expected {
			t.Errorf("%s: got %s, want %s", endpoint, got, expected)
		}
	}
}

func TestGetS3WithoutContentLength(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Flushing first makes the response chunked
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte("hello"))
	}))
	defer server.Close()

	s, err := NewS3("bucket", "key", "secret", server.URL, "region")
	if err != nil {
		t.Fatal(err)
	}
	if replayBuffer, failed := s.Get("/a.txt", nil); replayBuffer != nil || !failed {
		t.Errorf("got %v, %v", replayBuffer, failed)
	}
}
