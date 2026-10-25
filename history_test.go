package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// withTempState points sx state at a temp dir so history tests never touch the
// user's real history file, and restores environment + config afterwards.
func withTempState(t *testing.T) string {
	t.Helper()
	prevState := os.Getenv("XDG_STATE_HOME")
	prevConfig := config
	t.Cleanup(func() {
		if prevState == "" {
			os.Unsetenv("XDG_STATE_HOME")
		} else {
			os.Setenv("XDG_STATE_HOME", prevState)
		}
		config = prevConfig
	})

	dir := t.TempDir()
	os.Setenv("XDG_STATE_HOME", dir)

	cfg := *fallbackTestConfig()
	cfg.HistoryEnabled = true
	cfg.MaxHistory = 100
	config = &cfg
	return dir
}

func historyPathAfter(t *testing.T, dir string) string {
	t.Helper()
	hist := filepath.Join(dir, appName, "history")
	if _, err := os.Stat(hist); err != nil {
		t.Fatalf("history file missing at %s: %v", hist, err)
	}
	return hist
}

func readLinesAt(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	out := make([]string, 0)
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func TestHistory_ConcurrentAppendsAllRetainedBelowCap(t *testing.T) {
	dir := withTempState(t)
	hist := filepath.Join(dir, appName, "history")

	var wg sync.WaitGroup
	for i := 1; i <= 10; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if err := appendHistory("concurrent " + strings.Repeat(" ", n) + "query"); err != nil {
				t.Errorf("appendHistory: %v", err)
			}
		}(i)
	}
	wg.Wait()

	lines := readLinesAt(t, hist)
	if len(lines) != 10 {
		t.Fatalf("lines = %d, want 10 (each append exactly once)", len(lines))
	}
	for i := 1; i <= 10; i++ {
		want := "concurrent " + strings.Repeat(" ", i) + "query"
		count := 0
		for _, line := range lines {
			if strings.HasSuffix(line, want) {
				count++
			}
		}
		if count != 1 {
			t.Errorf("query %q appears %d times, want exactly 1", want, count)
		}
	}
}

func TestHistory_TrimRaceKeepsNewestAndNewEntries(t *testing.T) {
	// Seed a full 100-line history so every append exercises the trim path, the
	// exact case that used to lose entries and destroy seed lines.
	dir := withTempState(t)
	appDirPath := filepath.Join(dir, appName)
	if err := os.MkdirAll(appDirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	hist := filepath.Join(appDirPath, "history")

	var seeded strings.Builder
	for i := 1; i <= 100; i++ {
		seeded.WriteString("2026-01-01T00:00:00Z\tseed " + itoa(i) + "\n")
	}
	if err := os.WriteFile(hist, []byte(seeded.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 1; i <= 10; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if err := appendHistory("new " + itoa(n)); err != nil {
				t.Errorf("appendHistory: %v", err)
			}
		}(i)
	}
	wg.Wait()

	lines := readLinesAt(t, hist)
	if len(lines) != config.MaxHistory {
		t.Fatalf("lines = %d, want exactly %d", len(lines), config.MaxHistory)
	}
	// Ten appends into a cap of 100 evict exactly the ten oldest seeds (1-10).
	for i := 1; i <= 10; i++ {
		for _, line := range lines {
			if strings.HasSuffix(line, "seed "+itoa(i)) {
				t.Errorf("seed %d should have been evicted", i)
			}
		}
	}
	for i := 1; i <= 10; i++ {
		count := 0
		for _, line := range lines {
			if strings.HasSuffix(line, "new "+itoa(i)) {
				count++
			}
		}
		if count != 1 {
			t.Errorf("new entry %d appears %d times, want 1", i, count)
		}
	}
	// Newest entries survive and oldest seeds are evicted; assert by set, since
	// append interleaving decides which of the 10 newest seeds or 10 new entries
	// lands last, not that all 100 newest seeds survived as a contiguous suffix.
	retainedSeeds := map[string]bool{}
	for _, line := range lines {
		if idx := strings.Index(line, "\tseed "); idx >= 0 {
			retainedSeeds[line[idx+6:]] = true
		}
	}
	if len(retainedSeeds) != 90 {
		t.Errorf("retained seed count = %d, want 90 (100 seed minus 10 evicted)", len(retainedSeeds))
	}
}

func TestHistory_LockSerializesContenders(t *testing.T) {
	dir := withTempState(t)
	appDirPath := filepath.Join(dir, appName)
	if err := os.MkdirAll(appDirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(appDirPath, "history.lock")

	release1, err := acquireFileLock(lockPath)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}

	acquired := make(chan time.Time, 1)
	go func() {
		release2, err := acquireFileLock(lockPath)
		if err != nil {
			t.Errorf("second lock: %v", err)
			close(acquired)
			return
		}
		acquired <- time.Now()
		release2()
	}()

	// While the first lock is held, the contender must not succeed.
	select {
	case <-acquired:
		t.Error("second lock acquired while first was held")
	case <-time.After(50 * time.Millisecond):
	}

	holdStart := time.Now()
	release1()
	select {
	case t2 := <-acquired:
		if t2.Sub(holdStart) > time.Second {
			t.Errorf("second lock took %s after release, want prompt acquisition", t2.Sub(holdStart))
		}
	case <-time.After(2 * time.Second):
		t.Error("second lock never acquired after release")
	}
}

func TestHistory_TrimAtomicRename(t *testing.T) {
	dir := withTempState(t)
	appDirPath := filepath.Join(dir, appName)
	if err := os.MkdirAll(appDirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	hist := filepath.Join(appDirPath, "history")

	cfg := *config
	cfg.MaxHistory = 3
	config = &cfg

	// Five appends with cap 3: the three newest survive, no tmp file remains.
	for i := 1; i <= 5; i++ {
		if err := appendHistory("n" + itoa(i)); err != nil {
			t.Fatalf("appendHistory: %v", err)
		}
	}

	lines := readLinesAt(t, hist)
	if len(lines) != 3 {
		t.Fatalf("lines = %d, want 3", len(lines))
	}
	for _, want := range []string{"n3", "n4", "n5"} {
		found := false
		for _, line := range lines {
			if strings.HasSuffix(line, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("expected %q retained, got %v", want, lines)
		}
	}
	if _, err := os.Stat(hist + ".tmp"); err == nil {
		t.Error("trim left a .tmp file behind")
	}
}

// itoa avoids fmt in assertions that inspect exact suffixes.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
