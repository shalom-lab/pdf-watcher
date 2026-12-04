package stable

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWaitReadyTimeout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "growing.pdf")
	if err := os.WriteFile(path, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- WaitReady(path, Options{Wait: 200 * time.Millisecond, Poll: 20 * time.Millisecond, Timeout: 80 * time.Millisecond})
	}()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case err := <-done:
			if !errors.Is(err, ErrTimeout) {
				t.Fatalf("got %v, want ErrTimeout", err)
			}
			return
		case <-ticker.C:
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(mustRead(t, path), 'x'), 0o644); err != nil {
				t.Fatal(err)
			}
			_ = info
		case <-deadline:
			t.Fatal("WaitReady did not return")
		}
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
