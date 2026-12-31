package cache

import (
	"io"
	"path"

	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"

	"github.com/Vilsol/yeet/source"
	"github.com/Vilsol/yeet/utils"
)

func indexBase(c Cache) (int64, error) {
	return index(c.Source(), func(absolutePath string, cleanedPath string) int64 {
		instance := &commonInstance{
			Instance: &CachedInstance{
				RelativePath: cleanedPath,
				AbsolutePath: absolutePath,
			},
		}

		// Host is not used when indexing is supported
		c.Store(cleanedPath, nil, instance)

		if viper.GetBool("warmup") {
			// Host is not used when indexing is supported
			_, reader, _, _ := c.Get([]byte(cleanedPath), nil)
			if reader == nil {
				return 0
			}

			size, err := io.Copy(io.Discard, reader)
			if err != nil {
				log.Err(err).Msgf("failed to warm up: %s", cleanedPath)
			}
			return size
		}

		return 0
	})
}

func index(source source.Source, f source.IndexFunc) (int64, error) {
	totalSize := int64(0)
	totalCount := int64(0)
	for _, dirPath := range viper.GetStringSlice("paths") {
		cleanPath := path.Clean(dirPath)
		pathSize, pathCount, err := source.IndexPath(cleanPath, f)
		if err != nil {
			return 0, errors.Wrap(err, "error indexing path "+cleanPath)
		}
		totalSize += pathSize
		totalCount += pathCount
	}

	if viper.GetBool("warmup") {
		log.Info().Msgf("Indexed %d files with %s of memory usage", totalCount, utils.ByteCountToHuman(totalSize))
	} else {
		log.Info().Msgf("Indexed %d files", totalCount)
	}

	return totalSize, nil
}
