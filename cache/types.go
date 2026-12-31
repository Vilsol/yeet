package cache

import (
	"sync"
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
	started  time.Time
	lastUsed atomic.Int64

	// loaded is closed once the download is over, finished is only set if the file
	// is complete and in the cache
	loaded   chan struct{}
	finished atomic.Bool

	compressibleOnce sync.Once
	compressible     bool

	// These are protected by the lock of the cache
	bytes    int64
	attached bool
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
	Get(path []byte, host []byte) (*buffer.ReplayBuffer, bool)
	Source() source.Source
	Iter() <-chan KeyValue
	Store(path string, host []byte, instance *commonInstance)
}
