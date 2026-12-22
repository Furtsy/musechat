package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Furtsy/musechat/internal/state"
)

const (
	historyFileName   = "tui-history"
	maxHistoryEntries = 200
)

// historyDisabledByEnv reports the privacy opt-out: MUSECHAT_NO_HISTORY=1 or
// true (case-insensitive) disables persisted input history.
func historyDisabledByEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MUSECHAT_NO_HISTORY"))) {
	case "1", "true":
		return true
	}
	return false
}

// defaultHistoryPath returns the shared input-history file in the state
// directory, or "" when no state directory can be determined or history is
// disabled with MUSECHAT_NO_HISTORY.
func defaultHistoryPath() string {
	if historyDisabledByEnv() {
		return ""
	}
	dir := state.Dir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, historyFileName)
}

// readHistoryFile loads JSON-lines input history and returns the newest max
// entries (all when max <= 0). Missing or unreadable files and malformed lines
// are ignored so history can never block the REPL.
func readHistoryFile(path string, max int) []string {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var items []string
	for _, raw := range bytes.Split(data, []byte("\n")) {
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			continue
		}
		var item string
		if json.Unmarshal(raw, &item) != nil || item == "" {
			continue
		}
		items = append(items, item)
	}
	if max > 0 && len(items) > max {
		items = items[len(items)-max:]
	}
	return items
}

// writeHistoryFile replaces path atomically with items, one JSON string per
// line, through the state package's 0600 private-file helper.
func writeHistoryFile(path string, items []string) error {
	var buf bytes.Buffer
	for _, item := range items {
		if item == "" {
			continue
		}
		line, err := json.Marshal(item)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := ensureHistoryDir(path); err != nil {
		return err
	}
	return state.WriteFileAtomic(path, buf.Bytes())
}

// appendHistoryFile appends text as one JSON line to path and compacts the
// file to the newest max entries when it grows past max. Several REPLs may
// append at once, so the append and possible compaction happen under the
// state package's cross-process lock; without it two processes could compact
// from the same old snapshot and drop each other's entries.
func appendHistoryFile(path, text string, max int) error {
	if path == "" || text == "" {
		return nil
	}
	if err := ensureHistoryDir(path); err != nil {
		return err
	}
	line, err := json.Marshal(text)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	unlock, err := state.LockFile(path)
	if err != nil {
		return err
	}
	defer unlock()
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("history file %s is a symlink", path)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(line)
	if runtime.GOOS != "windows" {
		// Enforce the private mode on a pre-existing file too.
		if err := file.Chmod(0o600); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if max <= 0 {
		return nil
	}
	if items := readHistoryFile(path, 0); len(items) > max {
		return writeHistoryFile(path, items[len(items)-max:])
	}
	return nil
}

// ensureHistoryDir creates the history file's parent directory with the
// state package's private permissions when it does not exist yet.
func ensureHistoryDir(path string) error {
	dir := filepath.Dir(path)
	if dir == "" || dir == "." || strings.TrimSpace(dir) == "" {
		return nil
	}
	if _, err := os.Stat(dir); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return state.EnsureDir(dir)
}
