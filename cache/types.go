package cache

import (
	"io"
	"time"

	"github.com/Vilsol/yeet/source"
)

type CachedInstance struct {
	RelativePath string
	AbsolutePath string
	Data         []byte
	ContentType  string
	LoadTime     time.Time
}

type commonInstance struct {
	Instance *CachedInstance
	Get      func(instance *commonInstance, host []byte) (string, io.Reader, int, bool)
}

type KeyValue struct {
	Key   string
	Value *commonInstance
}

type Cache interface {
	Index() (int64, error)
	Get(path []byte, host []byte) (string, io.Reader, int, bool)
	Source() source.Source
	Iter() <-chan KeyValue
	Store(path string, host []byte, instance *commonInstance)
}
