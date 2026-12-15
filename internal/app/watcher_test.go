package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/index"
	"pdf-watcher/internal/logx"
	"pdf-watcher/internal/pipeline"
)

func TestWatchFolderEventsAndRestart(t *testing.T) {
	dir := t.TempDir()
	log, err := logx.New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	db, err := index.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := config.Default()
	cfg.WatchDirs = []config.WatchDir{{Path: dir, Enable: true, IgnoreNames: []string{"ignore.pdf"}}}
	pipe := pipeline.New(func() config.Config { return cfg }, log, db, nil, nil)
	hub := NewWatcherHub(log, pipe)
	defer hub.Close()
	for _, name := range []string{"first.pdf", "second.pdf"} {
		hub.Rebuild(cfg)
		if !hub.IsWatching(dir) {
			t.Fatal("folder was not watched")
		}
		write := func(file string) {
			if err := os.WriteFile(filepath.Join(dir, file), []byte("%PDF-1.4"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		write("IGNORE.pdf")
		write("paper.part")
		if err := os.Rename(filepath.Join(dir, "paper.part"), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			rows, err := db.HeldJobs()
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) > 0 {
				if len(rows) != 1 || filepath.Base(rows[0].Path) != name {
					t.Fatalf("unexpected queue %+v", rows)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("missing file event for %s", name)
			}
			time.Sleep(10 * time.Millisecond)
		}
		hub.Close()
		if hub.ActiveCount() != 0 {
			t.Fatal("closed watcher reports active folders")
		}
		if err := db.DeleteHeldJob(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}
