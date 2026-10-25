package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func getStateDir() string {
	return appDir(baseState)
}

func getHistoryFile() string {
	return filepath.Join(getStateDir(), "history")
}

// lockFile is the advisory lock guarding history mutations across processes.
func lockFile() string {
	return filepath.Join(getStateDir(), "history.lock")
}

// acquireHistoryLock serializes append/trim across sx processes.
func acquireHistoryLock() (func(), error) {
	return acquireFileLock(lockFile())
}

// appendHistory records one query and trims history while holding the
// cross-process history lock. Agents, batch mode and interactive sessions all
// run several sx processes against the same state dir, so trimHistory's
// read-modify-write used to race: 10 concurrent appends lost entries and
// destroyed the newest seed lines.
func appendHistory(query string) error {
	if !config.HistoryEnabled || query == "" {
		return nil
	}

	stateDir := getStateDir()
	if stateDir == "" {
		return nil
	}

	if err := os.MkdirAll(stateDir, 0755); err != nil {
		return err
	}

	historyFile := getHistoryFile()

	release, err := acquireHistoryLock()
	if err != nil {
		return err
	}
	defer release()

	f, err := os.OpenFile(historyFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()

	entry := fmt.Sprintf("%s\t%s\n", time.Now().Format(time.RFC3339), query)
	if _, err = f.WriteString(entry); err != nil {
		return err
	}

	return trimHistory()
}

func trimHistory() error {
	maxHistory := config.MaxHistory
	if maxHistory <= 0 {
		maxHistory = defaultMaxHistory
	}

	historyFile := getHistoryFile()
	lines, err := readHistoryLines()
	if err != nil {
		return err
	}

	if len(lines) <= maxHistory {
		return nil
	}

	// Keep only the last maxHistory entries
	lines = lines[len(lines)-maxHistory:]

	// Rewrite via a temp file and rename so a crash mid-write cannot truncate
	// entries. The caller already holds the history lock.
	tmpFile := historyFile + ".tmp"
	f, err := os.Create(tmpFile)
	if err != nil {
		return err
	}
	for _, line := range lines {
		if _, err = fmt.Fprintln(f, line); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(tmpFile, historyFile)
}

func readHistoryLines() ([]string, error) {
	historyFile := getHistoryFile()

	f, err := os.Open(historyFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var lines []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			lines = append(lines, line)
		}
	}

	return lines, scanner.Err()
}

type HistoryEntry struct {
	Timestamp time.Time
	Query     string
}

func loadHistory() ([]HistoryEntry, error) {
	lines, err := readHistoryLines()
	if err != nil {
		return nil, err
	}

	var entries []HistoryEntry
	for _, line := range lines {
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}

		ts, err := time.Parse(time.RFC3339, parts[0])
		if err != nil {
			continue
		}

		entries = append(entries, HistoryEntry{
			Timestamp: ts,
			Query:     parts[1],
		})
	}

	return entries, nil
}

func printHistory(limit int) error {
	entries, err := loadHistory()
	if err != nil {
		return fmt.Errorf("failed to load history: %v", err)
	}

	if len(entries) == 0 {
		fmt.Println("No search history.")
		return nil
	}

	// Show most recent first
	start := 0
	if limit > 0 && limit < len(entries) {
		start = len(entries) - limit
	}

	for _, entry := range entries[start:] {
		fmt.Printf("  %s  %s\n", entry.Timestamp.Format("2006-01-02 15:04"), entry.Query)
	}

	return nil
}

func clearHistory() error {
	historyFile := getHistoryFile()
	if err := os.Remove(historyFile); err != nil && !os.IsNotExist(err) {
		return err
	}
	fmt.Println("History cleared.")
	return nil
}
