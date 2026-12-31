package source

import (
	"path/filepath"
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

func TestLocalMissingFile(t *testing.T) {
	if replayBuffer, failed := (Local{}).Get(filepath.Join(t.TempDir(), "gone.txt"), nil); replayBuffer != nil || failed {
		t.Errorf("got %v, failed %v", replayBuffer, failed)
	}
}
