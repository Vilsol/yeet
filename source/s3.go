package source

import (
	"context"
	"path"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"

	"github.com/Vilsol/yeet/buffer"
)

var _ Source = (*S3)(nil)

// readTimeout is how long S3 may send nothing at all, a slow download is fine
const readTimeout = 30 * time.Second

var httpClient = newHTTPClient(readTimeout)

// newHTTPClient freezes the client, otherwise every S3 client copies it and gets its own connections
func newHTTPClient(readTimeout time.Duration) aws.HTTPClient {
	return awshttp.NewBuildableClient().WithReadTimeout(readTimeout).Freeze()
}

type S3 struct {
	S3Client *s3.Client
	Bucket   string
}

func NewS3(bucket string, key string, secret string, endpoint string, region string) (*S3, error) {
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}

	s3Client := s3.New(s3.Options{
		HTTPClient:   httpClient,
		Credentials:  credentials.NewStaticCredentialsProvider(key, secret, ""),
		BaseEndpoint: aws.String(endpoint),
		Region:       region,
		UsePathStyle: true,
		// Not every S3-compatible storage supports the newer checksums
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})

	return &S3{
		S3Client: s3Client,
		Bucket:   bucket,
	}, nil
}

func (s S3) Get(path string, _ []byte) (*buffer.ReplayBuffer, bool) {
	return GetS3(s.S3Client, s.Bucket, path)
}

func (s S3) IndexPath(dirPath string, f IndexFunc) (int64, int64, error) {
	totalSize := int64(0)
	totalCount := int64(0)

	// The slash keeps www from matching www2/
	prefix := strings.Trim(path.Clean(dirPath), "/")
	if prefix == "." {
		prefix = ""
	} else if prefix != "" {
		prefix += "/"
	}

	hiddenFiles := viper.GetBool("hidden-files")

	paginator := s3.NewListObjectsV2Paginator(s.S3Client, &s3.ListObjectsV2Input{
		Bucket: aws.String(s.Bucket),
		Prefix: aws.String(prefix),
	})

	for paginator.HasMorePages() {
		page, err := paginator.NextPage(context.TODO())
		if err != nil {
			return 0, 0, err
		}

		for _, object := range page.Contents {
			// Folder markers are not files
			if strings.HasSuffix(*object.Key, "/") {
				continue
			}

			cleanedPath := cleanPath(*object.Key, prefix)
			if !hiddenFiles && hidden(cleanedPath) {
				continue
			}

			totalSize += f(*object.Key, cleanedPath)
			totalCount++

			log.Trace().Msgf("Indexed: %s -> %s", cleanedPath, *object.Key)
		}
	}

	return totalSize, totalCount, nil
}

func (s S3) Watch() (<-chan WatchEvent, error) {
	// TODO Index bucket every N minutes
	return nil, errors.New("s3 does not support watching")
}
