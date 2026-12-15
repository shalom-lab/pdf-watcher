package app

import (
	"path/filepath"
	"sync"

	"github.com/fsnotify/fsnotify"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/filter"
	"pdf-watcher/internal/logx"
	"pdf-watcher/internal/pipeline"
	"pdf-watcher/internal/win"
)

type WatcherHub struct {
	log  *logx.Logger
	pipe *pipeline.Pipeline
	mu   sync.Mutex
	w    *fsnotify.Watcher
	dirs map[string]config.WatchDir
}

func NewWatcherHub(log *logx.Logger, pipe *pipeline.Pipeline) *WatcherHub {
	return &WatcherHub{log: log, pipe: pipe, dirs: map[string]config.WatchDir{}}
}

func (h *WatcherHub) Rebuild(cfg config.Config) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.w == nil {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			h.log.Error("-", "watch", err.Error())
			return
		}
		h.w = w
		go h.loop(w)
	}
	dirs := make(map[string]config.WatchDir)
	for _, d := range cfg.WatchDirs {
		if d.Path == "" || !d.Enable {
			continue
		}
		abs, err := filepath.Abs(d.Path)
		if err != nil {
			continue
		}
		if _, exists := h.dirs[abs]; !exists {
			if err := h.w.Add(abs); err != nil {
				h.log.Warn(abs, "watch", err.Error())
				continue
			}
			h.log.Info(abs, "watch", "added")
		}
		dirs[abs] = d
	}
	for path := range h.dirs {
		if _, keep := dirs[path]; !keep {
			_ = h.w.Remove(path)
		}
	}
	h.dirs = dirs
}

func (h *WatcherHub) loop(w *fsnotify.Watcher) {
	for {
		select {
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			// Rename names the old path. The destination arrives as Create.
			if ev.Op&(fsnotify.Create|fsnotify.Write) == 0 {
				continue
			}
			path := ev.Name
			if win.IsHiddenOrSystem(path) {
				continue
			}
			h.mu.Lock()
			if h.w != w {
				h.mu.Unlock()
				return
			}
			watchAbs, dirCfg, ok := h.matchDir(path)
			h.mu.Unlock()
			if !ok {
				continue
			}
			if !filter.ShouldProcess(path, dirCfg.IgnoreNames) {
				continue
			}
			h.pipe.Enqueue(pipeline.Job{
				Path:         path,
				WatchDir:     watchAbs,
				CollectionID: dirCfg.CollectionID,
			})
		case err, ok := <-w.Errors:
			if !ok {
				return
			}
			h.log.Warn("-", "watch", err.Error())
		}
	}
}

func (h *WatcherHub) matchDir(path string) (watchAbs string, d config.WatchDir, ok bool) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", config.WatchDir{}, false
	}
	dir := filepath.Dir(abs)
	d, ok = h.dirs[dir]
	return dir, d, ok
}

func (h *WatcherHub) Close() {
	h.mu.Lock()
	w := h.w
	h.w = nil
	clear(h.dirs)
	h.mu.Unlock()
	if w != nil {
		_ = w.Close()
	}
}

func (h *WatcherHub) ActiveCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.dirs)
}

func (h *WatcherHub) IsWatching(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.dirs[abs]
	return ok
}
