package pipeline

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/index"
	"pdf-watcher/internal/logx"
	"pdf-watcher/internal/zotero"
)

func TestStabilizeDoesNotOccupyWorker(t *testing.T) {
	dir := t.TempDir()
	logger, err := logx.New(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	store, err := index.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	cfg := config.Default()
	cfg.System.StableWaitMs = 40
	cfg.System.StablePollMs = 10
	cfg.System.StableTimeoutMs = 5000
	cfg.AI.Profiles[0].APIKey = "test-key"

	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	pipe := New(func() config.Config { return cfg }, logger, store, zotero.New("http://127.0.0.1:9/api"), nil)
	pipe.zoteroOK.Store(true)
	pipe.Exclusive = func(string) error {
		entered <- struct{}{}
		<-release
		return nil
	}
	// Intentionally no process loop: this test only checks stable-wait concurrency.

	for i := 0; i < 4; i++ {
		path := filepath.Join(dir, "paper"+string(rune('a'+i))+".pdf")
		if err := os.WriteFile(path, []byte("%PDF-1.4"), 0o644); err != nil {
			t.Fatal(err)
		}
		pipe.admit(Job{Path: path, WatchDir: dir})
	}

	deadline := time.After(2 * time.Second)
	for i := 0; i < 4; i++ {
		select {
		case <-entered:
		case <-deadline:
			t.Fatal("expected all files to enter exclusive wait without waiting for process workers")
		}
	}
	if got := len(pipe.workers); got != 0 {
		t.Fatalf("process workers should be free during stable wait, busy=%d", got)
	}
	close(release)
	for range 4 {
		select {
		case <-pipe.ready:
		case <-time.After(2 * time.Second):
			t.Fatal("stabilizers did not finish")
		}
	}
	if rows, err := store.HeldJobs(); err != nil || len(rows) != 4 {
		t.Fatalf("active files must survive a restart: %v %v", rows, err)
	}
}

func TestHeldRestartCapacityAndFolderChanges(t *testing.T) {
	dir := t.TempDir()
	logger, err := logx.New(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	store, err := index.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := config.Default()
	cfg.WatchDirs = []config.WatchDir{{Path: dir, Enable: true, CollectionID: "CURRENT", IgnoreNames: []string{"ignored.pdf"}}}
	cfg.System.MaxQueue = 1
	cfg.System.StableWaitMs = 10
	cfg.System.StablePollMs = 5
	cfg.AI.Profiles[0].APIKey = "test"
	reset := func() *Pipeline {
		client := zotero.New("http://127.0.0.1:9/api")
		client.ServerID = "library"
		return New(func() config.Config { return cfg }, logger, store, client, nil)
	}
	p := reset()
	job := Job{Path: filepath.Join(dir, "paper.pdf"), WatchDir: dir, CollectionID: "OLD"}
	if err := os.WriteFile(job.Path, []byte("new content"), 0600); err != nil {
		t.Fatal(err)
	}
	p.hold(job, holdZotero, time.Time{})
	p.hold(Job{Path: filepath.Join(dir, "ignored.pdf"), WatchDir: dir}, holdAI, time.Time{})
	p.hold(Job{Path: filepath.Join(dir, "gone", "removed.pdf"), WatchDir: filepath.Join(dir, "gone")}, holdAI, time.Time{})
	p = reset()
	p.zoteroOK.Store(true)
	p.restoreHeld()
	select {
	case resumed := <-p.ready:
		if resumed.Path != job.Path || resumed.CollectionID != "CURRENT" {
			t.Fatalf("unexpected resume %+v", resumed)
		}
		if rows, err := store.HeldJobs(); err != nil || len(rows) != 1 || rows[0].Path != job.Path {
			t.Fatalf("only the running file should survive another restart: %+v %v", rows, err)
		}
		p.runBatch(dir, []prepared{{Job: resumed, ServerID: "library", Hash: "old hash"}})
		if rows, err := store.HeldJobs(); err != nil || len(rows) != 1 || rows[0].Reason != holdRetry {
			t.Fatalf("changed file was not deferred: %+v %v", rows, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queue did not resume")
	}
}

func TestHoldAIPersistsUntilKeyConfigured(t *testing.T) {
	dir := t.TempDir()
	logger, err := logx.New(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	store, err := index.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	cfg := config.Default()
	cfg.AI.Profiles[0].APIKey = ""
	pipe := New(func() config.Config { return cfg }, logger, store, zotero.New("http://127.0.0.1:9/api"), nil)
	pipe.zoteroOK.Store(true)

	path := filepath.Join(dir, "a.pdf")
	cfg.WatchDirs = []config.WatchDir{{Path: dir, Enable: true}}
	pipe.hold(Job{Path: path, WatchDir: dir}, holdAI, time.Time{})
	pipe.flushHeld()

	rows, err := store.HeldJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Reason != holdAI {
		t.Fatalf("expected persisted AI hold, got %+v", rows)
	}

	cfg.AI.Profiles[0].APIKey = "k"
	pipe.getCfg = func() config.Config { return cfg }
	pipe.zoteroOK.Store(false)
	pipe.flushHeld()
	rows, err = store.HeldJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Reason != holdAI {
		t.Fatalf("AI hold should require Zotero before release, got %+v", rows)
	}

	pipe.zoteroOK.Store(true)
	cfg.System.StableWaitMs = 40
	cfg.System.StablePollMs = 10
	cfg.System.StableTimeoutMs = 2000
	if err := os.WriteFile(path, []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}
	pipe.Exclusive = func(string) error { return nil }
	pipe.SetPaused(true)
	pipe.flushHeld()
	if rows, err := store.HeldJobs(); err != nil || len(rows) != 1 {
		t.Fatalf("global pause released queued file: %v %v", rows, err)
	}
	cfg.WatchDirs[0].Enable = false
	pipe.SetPaused(false)
	pipe.flushHeld()
	if rows, err := store.HeldJobs(); err != nil || len(rows) != 1 {
		t.Fatalf("disabled folder released queued file: %v %v", rows, err)
	}
	cfg.WatchDirs[0].Enable = true
	pipe.flushHeld()

	select {
	case job := <-pipe.ready:
		if job.Path != path {
			t.Fatalf("resumed %s", job.Path)
		}
		pipe.finish(job)
	case <-time.After(2 * time.Second):
		t.Fatal("AI-held job did not resume")
	}
	if rows, err := store.HeldJobs(); err != nil || len(rows) != 0 {
		t.Fatalf("completed job still held: %v %v", rows, err)
	}
}
