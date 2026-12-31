package source

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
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

// listing answers like a bucket that holds these keys
func listing(keys ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte("<ListBucketResult><IsTruncated>false</IsTruncated>"))
		for _, key := range keys {
			if strings.HasPrefix(key, r.URL.Query().Get("prefix")) {
				_, _ = w.Write([]byte("<Contents><Key>" + key + "</Key></Contents>"))
			}
		}
		_, _ = w.Write([]byte("</ListBucketResult>"))
	}
}

func TestS3IndexPath(t *testing.T) {
	server := httptest.NewServer(listing("root.txt", "www/", "www/a.txt", "www/docs/b.txt", "www2/secret.txt",
		"www/.env", "www/.git/config", "www/docs/.x", "www/.well-known/y"))
	defer server.Close()

	s, err := NewS3("bucket", "key", "secret", server.URL, "region")
	if err != nil {
		t.Fatal(err)
	}

	everything := []string{"/root.txt", "/www/a.txt", "/www/docs/b.txt", "/www2/secret.txt"}
	for dir, expected := range map[string][]string{
		"www":      {"/a.txt", "/docs/b.txt", "/.well-known/y"},
		"./www":    {"/a.txt", "/docs/b.txt", "/.well-known/y"},
		"/www/":    {"/a.txt", "/docs/b.txt", "/.well-known/y"},
		"www/docs": {"/b.txt"},
		".":        everything,
		"/":        everything,
		"":         everything,
	} {
		var found []string
		if _, _, err := s.IndexPath(dir, func(_ string, cleanedPath string) int64 {
			found = append(found, cleanedPath)
			return 0
		}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(found, expected) {
			t.Errorf("%q: indexed %v, want %v", dir, found, expected)
		}
	}
}

func TestGetS3Errors(t *testing.T) {
	for code, test := range map[string]struct {
		status int
		failed bool
	}{
		"NoSuchKey":    {404, false},
		"NoSuchBucket": {404, true},
		"AccessDenied": {403, true},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(test.status)
			_, _ = w.Write([]byte("<Error><Code>" + code + "</Code><Message>message</Message></Error>"))
		}))

		s, err := NewS3("bucket", "key", "secret", server.URL, "region")
		if err != nil {
			t.Fatal(err)
		}
		if replayBuffer, failed := s.Get("/a.txt", nil); replayBuffer != nil || failed != test.failed {
			t.Errorf("%s: got %v, failed %v, want %v", code, replayBuffer, failed, test.failed)
		}
		server.Close()
	}
}
