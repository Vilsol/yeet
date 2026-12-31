package cache

import (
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

	// These are protected by the lock of the cache
	bytes    int64
	attached bool
	finished bool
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
