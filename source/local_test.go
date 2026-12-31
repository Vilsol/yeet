package source

import (
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/pkg/errors"
)

func TestWatcherSurvivesErrors(t *testing.T) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()

	w := &localWatcher{Watcher: watcher, events: make(chan WatchEvent), folders: map[string]struct{}{}}
	go w.run()

	for i := 0; i < 3; i++ {
		select {
		case watcher.Errors <- errors.New("queue overflow"):
		case <-time.After(3 * time.Second):
			t.Fatal("nobody reads the errors")
		}
	}
}
