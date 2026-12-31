package cache

import (
	"os"
	"regexp"
	"runtime/debug"
	"sort"
	"time"

	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"

	"github.com/Vilsol/yeet/utils"
)

var validSize = regexp.MustCompile(`(?i)^\d+ ?[kmg]?b?$`)

func parseMemoryLimit() (int64, error) {
	text := viper.GetString("max-memory")
	if text == "" || text == "0" {
		return 0, nil
	}

	// Viper turns 1.5GB into 1GB, and everything it does not understand into 0
	limit := int64(viper.GetSizeInBytes("max-memory"))
	if limit <= 0 || !validSize.MatchString(text) {
		return 0, errors.Errorf("invalid max-memory %q, use a whole number like 512MB or 2GB", text)
	}

	// Otherwise evicted files can stay around until the memory use has doubled. The extra
	// room is for everything that is not a cached file.
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(limit + limit/4 + 64<<20)
	}

	log.Info().Msgf("Keeping up to %s of files in memory", utils.ByteCountToHuman(limit))
	return limit, nil
}

// touch remembers when a file was last used. Once a second is precise enough,
// and saves requests for the same file from fighting over it.
func (d *download) touch() {
	now := time.Now().UnixNano()
	if now-d.lastUsed.Load() > int64(time.Second) {
		d.lastUsed.Store(now)
	}
}

// attach makes a download available to other requests. If the entry was replaced
// in the meantime, only the requests that are already waiting get to see it.
func (c *HashMapCache) attach(key string, instance *commonInstance, current *download) {
	c.lock.Lock()
	defer c.lock.Unlock()

	if instance.current.Load() != nil {
		return
	}

	stored, exists := c.data.Get(key)
	if !exists && c.hosts {
		c.data.Set(key, instance)
	} else if stored != instance {
		return
	}

	instance.current.Store(current)
	current.attached = true
	c.count(current, int64(current.Size()))
}

// detach forgets a failed download, but keeps the entry
func (c *HashMapCache) detach(instance *commonInstance, current *download) {
	c.lock.Lock()
	defer c.lock.Unlock()

	instance.current.CompareAndSwap(current, nil)
	c.release(current)
}

// finish allows a download to be evicted from now on
func (c *HashMapCache) finish(key string, current *download) {
	c.lock.Lock()
	defer c.lock.Unlock()

	if !current.attached {
		return
	}

	current.finished.Store(true)
	if c.memoryLimit > 0 && current.bytes > c.memoryLimit {
		// Must not push out everything else first
		if instance, ok := c.data.Get(key); ok {
			c.evict(key, instance)
		}
		return
	}

	c.enforceLimit()
}

// The functions below need the lock

func (c *HashMapCache) count(current *download, bytes int64) {
	current.bytes += bytes
	c.memoryUsed += bytes
}

func (c *HashMapCache) release(current *download) {
	if current != nil && current.attached {
		current.attached = false
		c.memoryUsed -= current.bytes
	}
}

// swap never leaves a moment without an entry, as that would be a 404
func (c *HashMapCache) swap(key string, instance *commonInstance) {
	old, ok := c.data.Get(key)
	c.data.Set(key, instance)
	c.loads.Forget(key)
	if ok {
		c.release(old.current.Load())
	}
}

func (c *HashMapCache) drop(key string) bool {
	instance, ok := c.data.Get(key)
	if !ok {
		return false
	}

	c.data.Del(key)
	c.loads.Forget(key)
	c.release(instance.current.Load())
	return true
}

// evict frees the memory of a file that can be loaded again
func (c *HashMapCache) evict(key string, instance *commonInstance) {
	if c.hosts {
		c.drop(key)
	} else {
		c.swap(key, &commonInstance{Instance: instance.Instance})
	}

	log.Trace().Msgf("Evicted from cache: %s", key)
}

func (c *HashMapCache) enforceLimit() {
	if c.memoryLimit == 0 || c.memoryUsed <= c.memoryLimit {
		return
	}

	type candidate struct {
		KeyValue
		lastUsed int64
	}
	var candidates []candidate
	for keyVal := range c.Iter() {
		if current := keyVal.Value.current.Load(); current != nil && current.finished.Load() {
			candidates = append(candidates, candidate{KeyValue: keyVal, lastUsed: current.lastUsed.Load()})
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].lastUsed < candidates[j].lastUsed
	})

	// Going a bit lower avoids doing this for every new file
	target := c.memoryLimit / 10 * 9
	for _, oldest := range candidates {
		if c.memoryUsed <= target {
			return
		}
		c.evict(oldest.Key, oldest.Value)
	}
}
