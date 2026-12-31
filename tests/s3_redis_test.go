package tests

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"github.com/MarvinJWendt/testza"
	"github.com/Vilsol/yeet/cache"
	"github.com/Vilsol/yeet/flat/yeet"
	"github.com/Vilsol/yeet/server"
	"github.com/Vilsol/yeet/source"
	"github.com/Vilsol/yeet/utils"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	flatbuffers "github.com/google/flatbuffers/go"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	cuckoo "github.com/seiflotfy/cuckoofilter"
	"github.com/spf13/viper"
	"github.com/valyala/fasthttp"
	"io"
	"os"
	"strings"
	"testing"
)

const host = "localhost:8080"

func init() {
	viper.Set("paths", []string{"."})
	zerolog.SetGlobalLevel(zerolog.FatalLevel)
}

var indexFiles = map[string]string{
	"site/index.html":       "root page",
	"site/guide/index.html": "guide page",
	"site/deleted.txt":      "deleted later",
	"index.html":            "bucket page",
	".well-known/a":         "well known",
}

var hiddenFiles = map[string]string{
	".env":      "secret",
	"site/.env": "secret",
}

func BuildSample() []byte {
	dir, _ := os.ReadDir("../docs/")
	filterSize := utils.EstimateCuckooFilter(int64(len(dir) + len(indexFiles) + len(hiddenFiles)))
	filter := cuckoo.NewFilter(filterSize)

	for _, entry := range dir {
		filter.InsertUnique([]byte("/" + entry.Name()))
	}

	for _, names := range []map[string]string{indexFiles, hiddenFiles} {
		for name := range names {
			filter.InsertUnique([]byte("/" + name))
		}
	}

	builder := flatbuffers.NewBuilder(1024)
	bucket := builder.CreateString("yeet")
	endpoint := builder.CreateString("http://localhost:9000")
	accessKey := builder.CreateString("minio")
	secretKey := builder.CreateString("minio123")
	region := builder.CreateString("us-west-002")
	encodedFilter := builder.CreateByteString(filter.Encode())

	yeet.S3Start(builder)
	yeet.S3AddBucket(builder, bucket)
	yeet.S3AddEndpoint(builder, endpoint)
	yeet.S3AddKey(builder, accessKey)
	yeet.S3AddSecret(builder, secretKey)
	yeet.S3AddRegion(builder, region)
	yeet.S3AddFilter(builder, encodedFilter)
	root := yeet.S3End(builder)
	builder.Finish(root)

	return builder.FinishedBytes()
}

func gzipped(content string) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, _ = w.Write([]byte(content))
	_ = w.Close()
	return out.Bytes()
}

func TestStoredTypeAndEncoding(t *testing.T) {
	bucket, err := source.NewS3("yeet", "minio", "minio123", "http://localhost:9000", "us-west-002")
	testza.AssertNil(t, err)
	testza.AssertNil(t, UploadDocs())

	for _, object := range []*s3.PutObjectInput{
		{Key: aws.String("stored/page.html"), Body: bytes.NewReader(gzipped("<h1>hi</h1>")), ContentEncoding: aws.String("gzip")},
		{Key: aws.String("stored/data"), Body: strings.NewReader("{}"), ContentType: aws.String("application/json")},
	} {
		object.Bucket = aws.String("yeet")
		_, err := bucket.S3Client.PutObject(context.Background(), object)
		testza.AssertNil(t, err)
		// Other tests count the objects
		defer bucket.S3Client.DeleteObject(context.Background(), &s3.DeleteObjectInput{Bucket: object.Bucket, Key: object.Key})
	}

	viper.Set("paths", []string{"stored"})
	c, err := cache.NewHashMapCache(bucket, false)
	testza.AssertNil(t, err)
	_, err = c.Index()
	testza.AssertNil(t, err)
	ws := &server.Webserver{Cache: c}

	var page fasthttp.RequestCtx
	page.Request.SetRequestURI("/page.html")
	ws.HandleFastHTTP(&page)
	testza.AssertEqual(t, "gzip", string(page.Response.Header.ContentEncoding()))
	testza.AssertEqual(t, "Accept-Encoding", string(page.Response.Header.Peek("Vary")))
	body, err := page.Response.BodyGunzip()
	testza.AssertNil(t, err)
	testza.AssertEqual(t, "<h1>hi</h1>", string(body))

	var data fasthttp.RequestCtx
	data.Request.SetRequestURI("/data")
	ws.HandleFastHTTP(&data)
	testza.AssertEqual(t, "application/json", string(data.Response.Header.ContentType()))
	testza.AssertEqual(t, "", string(data.Response.Header.ContentEncoding()))
	testza.AssertEqual(t, "", string(data.Response.Header.Peek("Vary")))
}

func UploadDocs() error {
	s, err := source.NewS3("yeet", "minio", "minio123", "http://localhost:9000", "us-west-002")
	if err != nil {
		return err
	}

	_, err = s.S3Client.CreateBucket(context.Background(), &s3.CreateBucketInput{Bucket: aws.String("yeet")})
	var alreadyOwned *types.BucketAlreadyOwnedByYou
	if err != nil && !errors.As(err, &alreadyOwned) {
		return err
	}

	dir, err := os.ReadDir("../docs/")
	if err != nil {
		return err
	}

	files := map[string][]byte{}
	for _, contents := range []map[string]string{indexFiles, hiddenFiles} {
		for name, content := range contents {
			files[name] = []byte(content)
		}
	}
	for _, entry := range dir {
		file, err := os.ReadFile("../docs/" + entry.Name())
		if err != nil {
			return err
		}
		files[entry.Name()] = file
	}

	for name, file := range files {
		if _, err := s.S3Client.PutObject(context.Background(), &s3.PutObjectInput{
			Bucket: aws.String("yeet"),
			Key:    aws.String(name),
			Body:   bytes.NewReader(file),

			CacheControl: aws.String("max-age=60"),
		}); err != nil {
			return err
		}
	}

	return nil
}

func GetRedis() (*source.S3Redis, error) {
	if err := UploadDocs(); err != nil {
		return nil, err
	}

	s, err := source.NewS3Redis("tcp", "localhost:6379", "", "", 0)
	if err != nil {
		return nil, err
	}

	err = s.RedisClient.Set(context.Background(), "yeet:"+host, BuildSample(), 0).Err()
	if err != nil {
		return nil, err
	}

	return s, nil
}

func TestS3(t *testing.T) {
	testza.AssertNil(t, UploadDocs())

	s, err := source.NewS3("yeet", "minio", "minio123", "http://localhost:9000", "us-west-002")
	testza.AssertNil(t, err)

	found := map[string]string{}
	_, count, err := s.IndexPath("", func(absolutePath string, cleanedPath string) int64 {
		found[cleanedPath] = absolutePath
		return 0
	})
	testza.AssertNil(t, err)

	dir, _ := os.ReadDir("../docs/")
	testza.AssertEqual(t, int64(len(dir)+len(indexFiles)), count)
	for _, entry := range dir {
		file, _ := os.ReadFile("../docs/" + entry.Name())

		replayBuffer, failed := s.Get(found["/"+entry.Name()], nil)
		if replayBuffer == nil || failed {
			t.Fatalf("%s: not found", entry.Name())
		}
		testza.AssertNil(t, replayBuffer.Process())

		content, err := io.ReadAll(replayBuffer.View())
		testza.AssertNil(t, err)
		testza.AssertEqual(t, file, content)
	}
}

func get(ws *server.Webserver, path string) (int, string) {
	var ctx fasthttp.RequestCtx
	ctx.Request.SetRequestURI(path)
	ctx.Request.SetHost(host)
	ws.HandleFastHTTP(&ctx)
	return ctx.Response.StatusCode(), string(ctx.Response.Body())
}

func TestWebsite(t *testing.T) {
	viper.Set("index.file", "index.html")
	viper.Set("paths", []string{"./site"})
	defer viper.Set("index.file", "")

	redis, err := GetRedis()
	testza.AssertNil(t, err)
	hosts, err := cache.NewHashMapCache(redis, true)
	testza.AssertNil(t, err)

	bucket, err := source.NewS3("yeet", "minio", "minio123", "http://localhost:9000", "us-west-002")
	testza.AssertNil(t, err)
	indexed, err := cache.NewHashMapCache(bucket, false)
	testza.AssertNil(t, err)
	_, err = indexed.Index()
	testza.AssertNil(t, err)

	for _, test := range []struct {
		name    string
		cache   cache.Cache
		path    string
		status  int
		content string
	}{
		{"s3", indexed, "/", 200, "root page"},
		{"s3", indexed, "/guide", 200, "guide page"},
		{"s3", indexed, "/guide/", 200, "guide page"},
		{"s3", indexed, "/yeet.md", 404, ""},
		{"s3", indexed, "/.env", 404, ""},
		{"s3-redis", hosts, "/.env", 404, ""},
		{"s3-redis", hosts, "/site/.env", 404, ""},
		{"s3-redis", hosts, "/.well-known/a", 200, "well known"},
		{"s3-redis", hosts, "/", 200, "bucket page"},
		{"s3-redis", hosts, "/site", 200, "root page"},
		{"s3-redis", hosts, "/site/guide/", 200, "guide page"},
		{"s3-redis", hosts, "/nope/", 404, ""},
	} {
		status, content := get(&server.Webserver{Cache: test.cache}, test.path)
		if status != test.status || content != test.content {
			t.Errorf("%s %s: got %d %q, want %d %q", test.name, test.path, status, content, test.status, test.content)
		}
	}

	// Values that came with the object
	var ctx fasthttp.RequestCtx
	ctx.Request.SetRequestURI("/")
	(&server.Webserver{Cache: indexed, CacheControl: "no-cache"}).HandleFastHTTP(&ctx)
	testza.AssertEqual(t, "max-age=60", string(ctx.Response.Header.Peek("Cache-Control")))

	// Deleted after it was indexed
	_, err = bucket.S3Client.DeleteObject(context.Background(), &s3.DeleteObjectInput{
		Bucket: aws.String("yeet"),
		Key:    aws.String("site/deleted.txt"),
	})
	testza.AssertNil(t, err)

	if status, _ := get(&server.Webserver{Cache: indexed}, "/deleted.txt"); status != 404 {
		t.Errorf("deleted file: got %d", status)
	}

	fallback := &server.Webserver{Cache: indexed, Index404: []byte("/index.html")}
	for _, path := range []string{"/some/page", "/deleted.txt"} {
		if status, content := get(fallback, path); status != 200 || content != "root page" {
			t.Errorf("fallback for %s: got %d %q", path, status, content)
		}
	}
}

func TestUnknownHost(t *testing.T) {
	s, err := GetRedis()
	testza.AssertNil(t, err)
	c, err := cache.NewHashMapCache(s, true)
	testza.AssertNil(t, err)

	var ctx fasthttp.RequestCtx
	ctx.Request.SetRequestURI("/yeet.md")
	ctx.Request.SetHost("unknown.example.com")
	(&server.Webserver{Cache: c}).HandleFastHTTP(&ctx)
	if status := ctx.Response.StatusCode(); status != 404 {
		t.Errorf("got %d", status)
	}
}

func TestS3Redis(t *testing.T) {
	s, err := GetRedis()
	testza.AssertNil(t, err)

	c, err := cache.NewHashMapCache(s, true)
	testza.AssertNil(t, err)

	dir, _ := os.ReadDir("../docs/")
	for _, entry := range dir {
		file, _ := os.ReadFile("../docs/" + entry.Name())

		cached, _ := c.Get([]byte("/"+entry.Name()), []byte(host))
		if cached == nil {
			t.Fatalf("%s: not found", entry.Name())
		}

		testza.AssertEqual(t, "text/markdown; charset=utf-8", cached.FileType())
		testza.AssertEqual(t, len(file), cached.Size())
		testza.AssertTrue(t, strings.HasPrefix(cached.ETag, "\""))
		testza.AssertTrue(t, strings.HasSuffix(cached.LastModified, " GMT"))

		responseBody, err := io.ReadAll(cached.View())

		testza.AssertNil(t, err)
		testza.AssertEqual(t, file, responseBody)
	}

	cached, failed := c.Get([]byte("/does-not-exist.md"), []byte(host))
	testza.AssertTrue(t, cached == nil && !failed)

	cached, failed = c.Get([]byte("/yeet.md"), []byte("does-not-exist"))
	testza.AssertTrue(t, cached == nil && !failed)
}

// fasthttp reuses the memory behind the host for later requests
func TestS3RedisHostReuse(t *testing.T) {
	s, err := GetRedis()
	testza.AssertNil(t, err)

	reused := []byte(host)
	first, _ := s.Get("/yeet.md", reused)
	if first == nil {
		t.Fatal("known host got no file")
	}
	testza.AssertNil(t, first.Process())

	// A stale key only matches when its hash happens to be similar, so try many
	for i := 0; i < 1000; i++ {
		copy(reused, fmt.Sprintf("evil-%04d:8080", i))
		if other, _ := s.Get("/yeet.md", reused); other != nil {
			_ = other.Process()
			t.Fatalf("unknown host %s got a file from the bucket of %s", reused, host)
		}
	}
}

func BenchmarkS3Redis(b *testing.B) {
	s, err := GetRedis()
	testza.AssertNil(b, err)

	c, err := cache.NewHashMapCache(s, true)
	testza.AssertNil(b, err)

	hostBytes := []byte(host)
	path := []byte("/yeet.md")

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			cached, _ := c.Get(path, hostBytes)
			io.ReadAll(cached.View())
		}
	})
}
