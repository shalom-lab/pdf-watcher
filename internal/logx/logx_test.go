package logx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDailyRetentionOnlyRemovesOldDatedLogs(t *testing.T) {
	dir := t.TempDir()
	today := time.Now()
	old := today.AddDate(0, 0, -2).Format("2006-01-02.log")
	yesterday := today.AddDate(0, 0, -1).Format("2006-01-02.log")
	for _, name := range []string{old, yesterday, "notes.log", "index.db"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	logger, err := New(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	if _, err := os.Stat(filepath.Join(dir, old)); !os.IsNotExist(err) {
		t.Fatalf("old daily log was not removed: %v", err)
	}
	for _, name := range []string{yesterday, "notes.log", "index.db"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("removed unrelated or retained file %q: %v", name, err)
		}
	}
	if err := logger.SetRetentionDays(1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, yesterday)); !os.IsNotExist(err) {
		t.Fatalf("new retention did not apply immediately: %v", err)
	}
}

func TestTodayIsBoundedAndOneLinePerEvent(t *testing.T) {
	logger, err := New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	for i := 0; i < 205; i++ {
		logger.Info("paper.pdf", "read", "entry")
	}
	logger.Warn("paper.pdf", "model", "one\ninjected\tline")
	view, err := logger.Today(200)
	if err != nil {
		t.Fatal(err)
	}
	if view.Date != time.Now().Format("2006-01-02") || len(view.Entries) != 200 {
		t.Fatalf("unexpected tail: date=%q entries=%d", view.Date, len(view.Entries))
	}
	last := view.Entries[len(view.Entries)-1]
	if last.Level != "WARN" || last.Stage != "model" || strings.ContainsAny(last.Message, "\t\r\n") {
		t.Fatalf("malformed log entry: %+v", last)
	}
}
