package source

import (
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/fsnotify/fsnotify"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"

	"github.com/Vilsol/yeet/buffer"
)

var _ Source = (*Local)(nil)

type Local struct {
}

func (l Local) Get(path string, host []byte) (*buffer.ReplayBuffer, bool) {
	file, err := os.OpenFile(path, os.O_RDONLY, 0664)
	if os.IsNotExist(err) {
		log.Warn().Msgf("file does not exist: %s", path)
		return nil, false
	}

	if err != nil {
		log.Err(err).Msg("error reading file")
		return nil, true
	}

	stat, err := file.Stat()
	if err != nil {
		log.Err(err).Msg("error reading file")
		return nil, true
	}

	fileType := mime.TypeByExtension(filepath.Ext(filepath.Base(path)))

	replayBuffer := buffer.NewReplayBuffer(int(stat.Size()), fileType, file)
	replayBuffer.ETag = fmt.Sprintf(`"%x-%x"`, stat.ModTime().UnixNano(), stat.Size())
	replayBuffer.LastModified = stat.ModTime().UTC().Format(http.TimeFormat)
	return replayBuffer, false
}

func (l Local) IndexPath(dir string, f IndexFunc) (int64, int64, error) {
	totalSize := int64(0)
	totalCount := int64(0)

	if err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.IsDir() {
			return nil
		}

		absPath, _ := filepath.Abs(path)
		cleanedPath := cleanPath(path, dir)
		totalSize += f(absPath, cleanedPath)
		totalCount++

		log.Trace().Msgf("Indexed: %s -> %s", cleanedPath, absPath)

		return nil
	}); err != nil {
		return 0, 0, err
	}

	return totalSize, totalCount, nil
}

func (l Local) Watch() (<-chan WatchEvent, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	w := &localWatcher{
		Watcher: watcher,
		events:  make(chan WatchEvent),
		paths:   viper.GetStringSlice("paths"),
		folders: make(map[string]struct{}),
	}

	for _, dirPath := range w.paths {
		log.Debug().Msgf("Watching path: %s", dirPath)
		if err := w.addFolder(filepath.Clean(dirPath), false); err != nil {
			_ = watcher.Close()
			return nil, err
		}
	}

	go w.run()

	return w.events, nil
}

type localWatcher struct {
	*fsnotify.Watcher
	events chan WatchEvent
	paths  []string
	// Only used by run once it has started
	folders map[string]struct{}
}

func (w *localWatcher) run() {
	for {
		select {
		case event, ok := <-w.Events:
			if !ok {
				return
			}
			w.handle(event)
		case err, ok := <-w.Errors:
			if !ok {
				return
			}
			log.Err(err).Msg("error watching files")
		}
	}
}

func (w *localWatcher) handle(event fsnotify.Event) {
	switch {
	case event.Has(fsnotify.Rename):
		w.removeFolder(event.Name)
		w.send(event.Name, WatchRename)
	case event.Has(fsnotify.Remove):
		w.removeFolder(event.Name)
		w.send(event.Name, WatchDelete)
	case event.Has(fsnotify.Create):
		if info, err := os.Lstat(event.Name); err == nil && info.IsDir() {
			if err := w.addFolder(event.Name, true); err != nil {
				log.Err(err).Msgf("failed to watch folder: %s", event.Name)
			}
			return
		}
		w.send(event.Name, WatchCreate)
	case event.Has(fsnotify.Write):
		w.send(event.Name, WatchModify)
	}
}

// addFolder watches a folder and everything below it. Files can be created before
// the watch is active, so those found in a new folder are reported here.
func (w *localWatcher) addFolder(dir string, report bool) error {
	return filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err == nil && (entry.IsDir() || path == dir) {
			if err = w.Add(path); err == nil {
				w.folders[path] = struct{}{}
			}
		} else if err == nil && report {
			w.send(path, WatchCreate)
		}

		if report && os.IsNotExist(err) {
			// Already gone again
			return nil
		}
		return err
	})
}

func (w *localWatcher) removeFolder(dir string) {
	if _, ok := w.folders[dir]; !ok {
		return
	}

	for folder := range w.folders {
		if folder == dir || strings.HasPrefix(folder, dir+string(filepath.Separator)) {
			delete(w.folders, folder)
			// Usually removed by the watcher itself
			_ = w.Remove(folder)
		}
	}
}

func (w *localWatcher) send(name string, op WatchOp) {
	clean := ""
	for _, dirPath := range w.paths {
		rel, err := filepath.Rel(dirPath, name)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			clean = "/" + filepath.ToSlash(rel)
		}
	}

	if clean == "" {
		log.Warn().Msgf("Received update about an unknown path: %s", name)
		return
	}

	log.Trace().Msgf("Received update %d: %s", op, clean)
	absPath, _ := filepath.Abs(name)
	w.events <- WatchEvent{
		CleanPath: clean,
		AbsPath:   absPath,
		Op:        op,
	}
}
