package stable

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWaitReadyLongPollAndTemporaryLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "paper.pdf")
	if err := os.WriteFile(path, []byte("paper"), 0600); err != nil {
		t.Fatal(err)
	}
	tries := 0
	err := WaitReady(path, Options{Wait: 40 * time.Millisecond, Poll: 60 * time.Millisecond, Timeout: 150 * time.Millisecond, Exclusive: func(string) error {
		tries++
		if tries == 1 {
			return os.ErrPermission
		}
		return nil
	}})
	if err != nil || tries != 2 {
		t.Fatalf("tries=%d err=%v", tries, err)
	}
}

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
