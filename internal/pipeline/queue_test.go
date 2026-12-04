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
	// Let stabilize goroutines finish before TempDir cleanup closes the log file.
	deadline = time.After(2 * time.Second)
	for {
		n := 0
		pipe.stabilizing.Range(func(any, any) bool { n++; return true })
		if n == 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("stabilizers did not finish")
		case <-time.After(20 * time.Millisecond):
		}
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
	pipe.flushHeld()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		pipe.pendingMu.Lock()
		_, held := pipe.pending[path]
		pipe.pendingMu.Unlock()
		_, stabilizing := pipe.stabilizing.Load(path)
		_, working := pipe.working.Load(path)
		if !held && (stabilizing || working || len(pipe.ready) > 0) {
			return
		}
		if !held && !stabilizing && !working && len(pipe.ready) == 0 {
			// stabilize may have finished instantly into ready/default drop without loop running
			rows, err = store.HeldJobs()
			if err == nil && len(rows) == 0 {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected AI-held job to resume once key and Zotero were ready")
}
