package stable

import (
	"errors"
	"fmt"
	"os"
	"time"
)

// ExclusiveOpener tries to open a file exclusively. Injected for tests / Windows.
type ExclusiveOpener func(path string) error

// ErrTimeout means the file never stayed still long enough before the deadline.
var ErrTimeout = errors.New("stable wait timeout")

type Options struct {
	Wait      time.Duration
	Poll      time.Duration
	Timeout   time.Duration
	Exclusive ExclusiveOpener
}

func WaitReady(path string, opt Options) error {
	if opt.Wait <= 0 {
		opt.Wait = time.Minute
	}
	if opt.Poll <= 0 {
		opt.Poll = 500 * time.Millisecond
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 2 * time.Minute
	}
	deadline := time.Now().Add(opt.Timeout)
	var lastSize int64 = -1
	var lastMod time.Time
	stableSince := time.Time{}

	for {
		fi, err := os.Stat(path)
		if err != nil {
			return err
		}
		if fi.IsDir() {
			return fmt.Errorf("is directory")
		}
		size := fi.Size()
		mod := fi.ModTime()
		now := time.Now()
		if size != lastSize || !mod.Equal(lastMod) {
			lastSize, lastMod, stableSince = size, mod, now
		}
		readyAt := stableSince.Add(opt.Wait)
		sleep := opt.Poll
		if now.Before(readyAt) {
			sleep = min(sleep, readyAt.Sub(now))
		} else if readyAt.Before(deadline) {
			if opt.Exclusive == nil || opt.Exclusive(path) == nil {
				return nil
			}
		}
		if !now.Before(deadline) {
			return ErrTimeout
		}
		time.Sleep(min(sleep, time.Until(deadline)))
	}
}
