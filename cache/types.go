package cache

import (
	"io"
	"sync/atomic"
	"time"

	"github.com/Vilsol/yeet/buffer"
	"github.com/Vilsol/yeet/source"
)

type CachedInstance struct {
	RelativePath string
	AbsolutePath string
}

type download struct {
	*buffer.ReplayBuffer
	started time.Time
}

type commonInstance struct {
	Instance *CachedInstance
	current  atomic.Pointer[download]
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
