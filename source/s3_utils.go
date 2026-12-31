package source

import (
	"context"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"

	"github.com/Vilsol/yeet/buffer"
)

func GetS3(client *s3.Client, bucket string, path string) (*buffer.ReplayBuffer, bool) {
	cleanedKey := strings.TrimPrefix(path, "/")

	object, err := client.GetObject(context.TODO(), &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(cleanedKey),
	})

	var noSuchKey *types.NoSuchKey
	if errors.As(err, &noSuchKey) {
		log.Warn().Msgf("object does not exist: %s", cleanedKey)
		return nil, false
	}

	if err != nil {
		log.Err(err).Msg("failed to get object")
		return nil, true
	}

	if object.ContentLength == nil {
		log.Error().Msgf("object has no content length: %s", cleanedKey)
		_ = object.Body.Close()
		return nil, true
	}

	fileType := s3FileType(path, aws.ToString(object.ContentType))

	replayBuffer := buffer.NewReplayBuffer(int(*object.ContentLength), fileType, object.Body)
	replayBuffer.ContentEncoding = s3Encoding(aws.ToString(object.ContentEncoding))
	replayBuffer.ETag = aws.ToString(object.ETag)
	replayBuffer.CacheControl = aws.ToString(object.CacheControl)
	if object.LastModified != nil {
		replayBuffer.LastModified = object.LastModified.UTC().Format(http.TimeFormat)
	}
	return replayBuffer, false
}

// s3FileType prefers the extension, as many tools upload everything with a generic type
func s3FileType(path string, stored string) string {
	if fileType := mime.TypeByExtension(filepath.Ext(filepath.Base(path))); fileType != "" {
		return fileType
	}

	if strings.HasSuffix(stored, "/octet-stream") {
		return ""
	}

	return stored
}

// s3Encoding drops the encodings that only describe how the object was uploaded
func s3Encoding(stored string) string {
	encodings := make([]string, 0, 1)
	for _, encoding := range strings.Split(stored, ",") {
		encoding = strings.TrimSpace(encoding)
		if encoding != "" && encoding != "aws-chunked" && encoding != "identity" {
			encodings = append(encodings, encoding)
		}
	}

	return strings.Join(encodings, ", ")
}
