package cache

import (
	"io"

	"github.com/cornelk/hashmap"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"

	"github.com/Vilsol/yeet/source"
	"github.com/Vilsol/yeet/utils"
)

var _ Cache = (*HashMapCache)(nil)

type HashMapCache struct {
	data   *hashmap.Map[string, *commonInstance]
	source source.Source
	hosts  bool
}

func NewHashMapCache(source source.Source, hosts bool) (*HashMapCache, error) {
	c := &HashMapCache{
		data:   hashmap.New[string, *commonInstance](),
		source: source,
		hosts:  hosts,
	}

	if viper.GetBool("expiry") {
		expiry(c)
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

		go func(c *HashMapCache, events <-chan source.WatchEvent) {
			for event := range events {
				switch event.Op {
				case source.WatchRename:
					fallthrough
				case source.WatchDelete:
					c.data.Del(event.CleanPath)
					log.Trace().Msgf("Removed from cache: %s", event.CleanPath)
				case source.WatchCreate:
					instance := &commonInstance{
						Instance: &CachedInstance{
							RelativePath: event.CleanPath,
							AbsolutePath: event.AbsPath,
						},
						Get: load(c),
					}

					c.data.Set(event.CleanPath, instance)

					if viper.GetBool("warmup") {
						instance.Get(instance, nil)
					}

					log.Trace().Msgf("Added to cache: %s", event.CleanPath)
				case source.WatchModify:
					instance, ok := c.data.Get(event.CleanPath)
					if ok {
						instance.Get = load(c)
						instance.Instance.Data = nil
						instance.Instance.ContentType = ""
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

func (c *HashMapCache) Get(path []byte, host []byte) (string, io.Reader, int, bool) {
	if !c.hosts {
		if instance, ok := c.data.Get(utils.ByteSliceToString(path)); ok {
			return instance.Get(instance, nil)
		}
	} else {
		key := append(host, path...)
		instance, ok := c.data.Get(utils.ByteSliceToString(key))
		if !ok {
			pathStr := utils.ByteSliceToString(path)
			instance = &commonInstance{
				Instance: &CachedInstance{
					RelativePath: pathStr,
					AbsolutePath: pathStr,
				},
				Get: load(c),
			}
			c.data.Set(utils.ByteSliceToString(key), instance)
		}

		if instance != nil {
			return instance.Get(instance, host)
		}
	}

	return "", nil, 0, false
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
