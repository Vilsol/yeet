package source

import (
	"mime"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/rs/zerolog/log"

	"github.com/Vilsol/yeet/buffer"
)

func GetS3(client *s3.S3, bucket string, path string) (*buffer.ReplayBuffer, bool) {
	cleanedKey := strings.TrimPrefix(path, "/")

	object, err := client.GetObject(&s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(cleanedKey),
	})

	if err != nil {
		log.Err(err).Msg("failed to get object")
		return nil, true
	}

	fileType := mime.TypeByExtension(filepath.Ext(filepath.Base(path)))

	return buffer.NewReplayBuffer(int(*object.ContentLength), fileType, object.Body), false
}
