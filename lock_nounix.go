//go:build !unix

package main

import (
	"fmt"
	"os"
	"time"
)

// lockWaitLimit bounds how long acquiring the history lock may wait.
const lockWaitLimit = 10 * time.Second

// acquireFileLock takes an exclusive lock on path using an O_EXCL guard file,
// the portable primitive for systems without flock (Windows). A holder that
// crashes leaves the guard behind; an aged guard is removed so a dead process
// cannot wedge history permanently. The returned release func closes and
// removes the guard; callers must call it exactly once.
func acquireFileLock(path string) (func(), error) {
	deadline := time.Now().Add(lockWaitLimit)

	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
		if err == nil {
			return func() {
				_ = f.Close()
				_ = os.Remove(path)
			}, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}

		// A guard older than the wait limit was almost certainly left by a
		// crashed holder, not by a live one still working within the limit.
		if fi, serr := os.Stat(path); serr == nil && time.Since(fi.ModTime()) > lockWaitLimit {
			_ = os.Remove(path)
			continue
		}

		if time.Now().After(deadline) {
			return nil, fmt.Errorf("lock %s: timed out after %s", path, lockWaitLimit)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
