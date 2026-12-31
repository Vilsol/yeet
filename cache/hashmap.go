package cache

import (
	"bytes"
	"strings"
	"sync"
	"time"

	"github.com/cornelk/hashmap"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"
	"golang.org/x/sync/singleflight"

	"github.com/Vilsol/yeet/buffer"
	"github.com/Vilsol/yeet/source"
	"github.com/Vilsol/yeet/utils"
)

var _ Cache = (*HashMapCache)(nil)

type HashMapCache struct {
	data   *hashmap.Map[string, *commonInstance]
	source source.Source
	hosts  bool
	loads  singleflight.Group

	indexFile   string
	memoryLimit int64

	compression bool
	// compressions limits how many files are compressed at the same time
	compressions chan struct{}

	// lock is for changing which downloads are in the cache, reading needs no lock
	lock       sync.Mutex
	memoryUsed int64
}

type loadResult struct {
	buffer *buffer.ReplayBuffer
	failed bool
}

func NewHashMapCache(source source.Source, hosts bool) (*HashMapCache, error) {
	memoryLimit, err := parseMemoryLimit()
	if err != nil {
		return nil, err
	}

	c := &HashMapCache{
		compression:  viper.GetBool("compression"),
		compressions: newCompressionSlots(),

		data:   hashmap.New[string, *commonInstance](),
		source: source,
		hosts:  hosts,

		indexFile:   viper.GetString("index.file"),
		memoryLimit: memoryLimit,
	}

	if viper.GetBool("expiry") {
		c.expiry()
	}

	return c, nil
}

func (c *HashMapCache) Index() (int64, error) {
	totalCount, err := indexBase(c)

	if viper.GetBool("watch") {
		events, err := c.source.Watch()
		if err != nil {
			return 0, err
		}

		warmup := viper.GetBool("warmup")

		go func(c *HashMapCache, events <-chan source.WatchEvent) {
			for event := range events {
				switch event.Op {
				case source.WatchRename:
					fallthrough
				case source.WatchDelete:
					c.remove(event.CleanPath)
					log.Trace().Msgf("Removed from cache: %s", event.CleanPath)
				case source.WatchCreate:
					instance := &commonInstance{
						Instance: &CachedInstance{
							RelativePath: event.CleanPath,
							AbsolutePath: event.AbsPath,
						},
					}

					c.replace(event.CleanPath, instance)

					if warmup {
						c.Get([]byte(event.CleanPath), nil)
					}

					log.Trace().Msgf("Added to cache: %s", event.CleanPath)
				case source.WatchModify:
					instance, ok := c.data.Get(event.CleanPath)
					if ok {
						c.replace(event.CleanPath, &commonInstance{Instance: instance.Instance})
						log.Trace().Msgf("Evicted from cache: %s", event.CleanPath)
					}
				}
			}
		}(c, events)
	}

	return totalCount, err
}

func (c *HashMapCache) Store(path string, host []byte, instance *commonInstance) {
	if !c.hosts {
		c.data.Set(path, instance)
	} else {
		c.data.Set(string(host)+path, instance)
	}
}

func (c *HashMapCache) Get(path []byte, host []byte) (*buffer.ReplayBuffer, bool) {
	file, failed := c.get(path, host)
	if file != nil || failed || c.indexFile == "" {
		return file, failed
	}

	index := make([]byte, 0, len(path)+1+len(c.indexFile))
	index = append(index, bytes.TrimSuffix(path, []byte("/"))...)
	index = append(index, '/')
	index = append(index, c.indexFile...)
	return c.get(index, host)
}

func (c *HashMapCache) get(path []byte, host []byte) (*buffer.ReplayBuffer, bool) {
	key := path
	if c.hosts {
		key = append(host, path...)
	}

	if instance, ok := c.data.Get(utils.ByteSliceToString(key)); ok {
		if current := instance.current.Load(); current != nil {
			if c.memoryLimit > 0 {
				current.touch()
			}
			return current.ReplayBuffer, false
		}
	} else if !c.hosts {
		return nil, false
	}

	// Path and host are reused by fasthttp after the request, so anything kept must be a copy
	result := c.load(string(key), string(path), host)
	return result.buffer, result.failed
}

// load starts a download, or joins the one that is already being started
func (c *HashMapCache) load(key string, path string, host []byte) loadResult {
	result, _, _ := c.loads.Do(key, func() (interface{}, error) {
		instance, exists := c.data.Get(key)
		if !exists {
			if !c.hosts {
				return loadResult{}, nil
			}

			instance = &commonInstance{
				Instance: &CachedInstance{
					RelativePath: path,
					AbsolutePath: path,
				},
			}
		}

		if current := instance.current.Load(); current != nil {
			return loadResult{buffer: current.ReplayBuffer}, nil
		}

		replayBuffer, failed := c.source.Get(instance.Instance.AbsolutePath, host)
		if replayBuffer == nil {
			return loadResult{failed: failed}, nil
		}

		current := &download{ReplayBuffer: replayBuffer, started: time.Now(), loaded: make(chan struct{})}
		current.lastUsed.Store(current.started.UnixNano())
		if c.compression {
			c.allowCompression(current)
		}
		c.attach(key, instance, current)

		go func() {
			defer close(current.loaded)

			if err := replayBuffer.Process(); err != nil {
				log.Err(err).Msgf("failed to load: %s", instance.Instance.AbsolutePath)
				// Let the next request try again
				c.detach(instance, current)
				return
			}

			log.Debug().Msgf("Loaded file [%d][%s]: %s", replayBuffer.Size(), replayBuffer.FileType(), instance.Instance.AbsolutePath)
			c.finish(key, current)
		}()

		return loadResult{buffer: replayBuffer}, nil
	})

	return result.(loadResult)
}

// replace swaps the whole entry, so a download still running for the old one cannot affect it
func (c *HashMapCache) replace(key string, instance *commonInstance) {
	c.lock.Lock()
	defer c.lock.Unlock()

	c.swap(key, instance)
}

// remove drops a file, or everything below the path if it is not a known file
func (c *HashMapCache) remove(path string) {
	c.lock.Lock()
	defer c.lock.Unlock()

	if c.drop(path) {
		return
	}

	for keyVal := range c.Iter() {
		if strings.HasPrefix(keyVal.Key, path+"/") {
			c.drop(keyVal.Key)
		}
	}
}

func (c *HashMapCache) expiry() {
	go func() {
		ticker := time.NewTicker(viper.GetDuration("expiry.interval"))
		defer ticker.Stop()
		for range ticker.C {
			c.expire(time.Now().Add(viper.GetDuration("expiry.time") * -1))
		}
	}()
}

func (c *HashMapCache) expire(cleanBefore time.Time) {
	c.lock.Lock()
	defer c.lock.Unlock()

	for keyVal := range c.Iter() {
		current := keyVal.Value.current.Load()
		if current == nil || !current.started.Before(cleanBefore) {
			continue
		}

		c.evict(keyVal.Key, keyVal.Value)
	}
}

func (c *HashMapCache) Source() source.Source {
	return c.source
}

func (c *HashMapCache) Iter() <-chan KeyValue {
	ch := make(chan KeyValue)
	go func(c *HashMapCache, ch chan KeyValue) {
		c.data.Range(func(k string, v *commonInstance) bool {
			ch <- KeyValue{
				Key:   k,
				Value: v,
			}
			return true
		})
		close(ch)
	}(c, ch)
	return ch
}
