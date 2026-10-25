//go:build unix

package main

import (
	"fmt"
	"os"
	"syscall"
	"time"
)

// lockWaitLimit bounds how long acquiring the history lock may wait. Lock
// holders only rewrite or append the history file, so the limit is generous
// while still failing visibly instead of hanging forever.
const lockWaitLimit = 10 * time.Second

// acquireFileLock takes an exclusive advisory lock on path.
// The returned release func unlocks and closes the lock file; callers must
// call it exactly once. flock releases the lock automatically if the holder
// crashes, so no stale-lock bookkeeping is needed here.
func acquireFileLock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}

	deadline := time.Now().Add(lockWaitLimit)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: timed out after %s", path, lockWaitLimit)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
