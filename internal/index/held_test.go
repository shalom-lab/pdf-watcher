package index

import (
	"path/filepath"
	"testing"
)

func TestHeldJobsPersist(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	job := HeldJob{Path: `D:\sync\a.pdf`, WatchDir: `D:\sync`, CollectionID: "C1", Reason: "zotero", RetryAfter: 0}
	if err := store.UpsertHeldJob(job); err != nil {
		t.Fatal(err)
	}
	job.Reason = "ai"
	if err := store.UpsertHeldJob(job); err != nil {
		t.Fatal(err)
	}
	rows, err := store.HeldJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Reason != "ai" || rows[0].CollectionID != "C1" {
		t.Fatalf("unexpected held rows: %+v", rows)
	}
	if err := store.DeleteHeldJob(job.Path); err != nil {
		t.Fatal(err)
	}
	rows, err = store.HeldJobs()
	if err != nil || len(rows) != 0 {
		t.Fatalf("expected empty held jobs, got %+v err=%v", rows, err)
	}
}
