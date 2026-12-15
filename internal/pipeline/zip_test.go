package pipeline

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/index"
	"pdf-watcher/internal/logx"
	"pdf-watcher/internal/zotero"
)

func TestProcessZipQueuesExtractedDocuments(t *testing.T) {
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
	cfg.System.StableWaitMs = 20
	cfg.System.StablePollMs = 5
	cfg.System.StableTimeoutMs = 2000
	cfg.AI.Profiles[0].APIKey = "test-key"
	pipe := New(func() config.Config { return cfg }, logger, store, zotero.New("http://127.0.0.1:9/api"), nil)
	pipe.zoteroOK.Store(true)
	pipe.Exclusive = func(string) error { return nil }

	zipPath := filepath.Join(dir, "bundle.zip")
	writeTestZip(t, zipPath, map[string]string{
		"a.pdf":         "%PDF-1.4",
		"nested/b.docx": "docx-bytes",
		"skip.txt":      "ignore",
	})

	seen := make(chan string, 4)
	go func() {
		for job := range pipe.ready {
			seen <- job.Path
			pipe.working.Delete(job.Path)
		}
	}()

	pipe.processZip(Job{Path: zipPath, WatchDir: dir})

	want := map[string]bool{
		filepath.Join(dir, "a.pdf"):               true,
		filepath.Join(dir, "nested", "b.docx"):    true,
	}
	deadline := time.After(3 * time.Second)
	for len(want) > 0 {
		select {
		case path := <-seen:
			if !want[path] {
				t.Fatalf("unexpected queued path %s", path)
			}
			delete(want, path)
		case <-deadline:
			t.Fatalf("missing queued paths: %v", want)
		}
	}
}

func writeTestZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
