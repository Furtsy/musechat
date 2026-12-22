package tui

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestHistoryFileRoundTripCapAndCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "state", historyFileName)
	for _, item := range []string{"one", "two", "three", "four"} {
		if err := appendHistoryFile(path, item, 3); err != nil {
			t.Fatal(err)
		}
	}
	got := readHistoryFile(path, 0)
	if strings.Join(got, "|") != "two|three|four" {
		t.Fatalf("capped history = %q", got)
	}
	if got := readHistoryFile(path, 2); strings.Join(got, "|") != "three|four" {
		t.Fatalf("limited history = %q", got)
	}

	if err := appendHistoryFile(path, "line a\nline b", 10); err != nil {
		t.Fatal(err)
	}
	got = readHistoryFile(path, 0)
	if len(got) != 4 || got[3] != "line a\nline b" {
		t.Fatalf("multi-line history = %q", got)
	}

	if got := readHistoryFile(filepath.Join(t.TempDir(), "missing"), 5); got != nil {
		t.Fatalf("missing history = %q", got)
	}

	corrupt := filepath.Join(t.TempDir(), historyFileName)
	if err := os.WriteFile(corrupt, []byte("not json\n\"ok\"\n\n{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readHistoryFile(corrupt, 0); strings.Join(got, "|") != "ok" {
		t.Fatalf("corrupt history = %q", got)
	}
}

func TestHistoryFilePrivatePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows ignores POSIX permission bits")
	}
	path := filepath.Join(t.TempDir(), "state", historyFileName)
	if err := appendHistoryFile(path, "secret", 10); err != nil {
		t.Fatal(err)
	}
	check := func(label string) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("%s: mode = %o, want 600", label, perm)
		}
	}
	check("append")
	if err := appendHistoryFile(path, "second", 1); err != nil {
		t.Fatal(err)
	}
	check("compact")
}

func TestHistoryFileRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, historyFileName)
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := appendHistoryFile(path, "injected", 10); err == nil {
		t.Fatal("appendHistoryFile followed a symlink")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "keep\n" {
		t.Fatalf("history symlink target changed: %q, %v", data, err)
	}
}

func TestDefaultHistoryPathUsesStateDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSE_STATE_DIR", dir)
	t.Setenv("MUSECHAT_NO_HISTORY", "")
	want, err := filepath.Abs(filepath.Join(dir, historyFileName))
	if err != nil {
		t.Fatal(err)
	}
	if got := defaultHistoryPath(); got != want {
		t.Fatalf("default history path = %q, want %q", got, want)
	}
}

func TestHistoryOptOutByEnvironmentAndOptions(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSE_STATE_DIR", dir)

	t.Setenv("MUSECHAT_NO_HISTORY", "1")
	if got := defaultHistoryPath(); got != "" {
		t.Fatalf("MUSECHAT_NO_HISTORY=1 still enables history at %q", got)
	}
	t.Setenv("MUSECHAT_NO_HISTORY", "true")
	be := &plainFakeBackend{}
	var out, errOut bytes.Buffer
	repl := NewPlainREPL(be, &Theme{}, &out, &errOut)
	repl.HandleSlash("/status")
	repl.RecordInput("private prompt")
	if entries, err := os.ReadDir(dir); err == nil {
		for _, entry := range entries {
			if entry.Name() == historyFileName {
				t.Fatal("MUSECHAT_NO_HISTORY=true still wrote persisted history")
			}
		}
	}
	m := NewModel(Options{Backend: NewDemoBackend(fixedNow), Demo: true, HistoryPath: filepath.Join(dir, "explicit"), Now: func() time.Time { return fixedNow }})
	if m.historyPath != "" {
		t.Fatalf("model honoured explicit HistoryPath despite env opt-out: %q", m.historyPath)
	}

	t.Setenv("MUSECHAT_NO_HISTORY", "")
	explicit := filepath.Join(dir, "explicit")
	m = NewModel(Options{Backend: NewDemoBackend(fixedNow), Demo: true, HistoryPath: explicit, NoHistory: true, Now: func() time.Time { return fixedNow }})
	if m.historyPath != "" {
		t.Fatalf("model NoHistory option ignored explicit path: %q", m.historyPath)
	}
	repl = NewPlainREPL(be, &Theme{}, &out, &errOut)
	repl.HistoryPath = explicit
	repl.NoHistory = true
	repl.RecordInput("not persisted")
	if _, err := os.Stat(explicit); !os.IsNotExist(err) {
		t.Fatalf("PlainREPL NoHistory wrote history (stat err=%v)", err)
	}
}

func TestConcurrentHistoryAppendsDoNotLoseEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	const workers, perWorker, max = 8, 5, 20
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for worker := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range perWorker {
				if err := appendHistoryFile(path, fmt.Sprintf("w%d-line%d", worker, n), max); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	items := readHistoryFile(path, 0)
	if len(items) != max {
		t.Fatalf("history kept %d entries, want %d: %q", len(items), max, items)
	}
	seen := map[string]bool{}
	for _, item := range items {
		if item == "" || seen[item] {
			t.Fatalf("corrupt or duplicate history entry %q in %q", item, items)
		}
		seen[item] = true
	}
}

func TestDemoModelDoesNotPersistHistoryByDefault(t *testing.T) {
	m := NewModel(Options{Backend: NewDemoBackend(fixedNow), Demo: true})
	if m.historyPath != "" {
		t.Fatalf("demo model persists history at %q", m.historyPath)
	}
}

func TestModelPersistsInputHistoryAcrossSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	newModel := func() *Model {
		m := NewModel(Options{
			Backend:     NewDemoBackend(fixedNow),
			Demo:        true,
			HistoryPath: path,
			Now:         func() time.Time { return fixedNow },
		})
		m.SetSize(100, 30)
		m.Update(m.loadInitial()())
		return m
	}

	m := newModel()
	typeText(m, "/help")
	press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if got := readHistoryFile(path, 0); len(got) != 1 || got[0] != "/help" {
		t.Fatalf("persisted history = %q", got)
	}

	// Submitting the same line again must not duplicate it.
	typeText(m, "/help")
	press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if got := readHistoryFile(path, 0); len(got) != 1 {
		t.Fatalf("duplicate persisted: %q", got)
	}

	m2 := newModel()
	if len(m2.history.items) != 1 || m2.history.items[0] != "/help" {
		t.Fatalf("loaded history = %q", m2.history.items)
	}
	press(m2, tea.KeyMsg{Type: tea.KeyUp})
	if m2.input.Value() != "/help" {
		t.Fatalf("recalled input = %q, want /help", m2.input.Value())
	}
}

func TestHistorySharedBetweenPlainREPLAndModel(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	be := &plainFakeBackend{}
	var out, errOut bytes.Buffer
	repl := NewPlainREPL(be, &Theme{}, &out, &errOut)
	repl.HistoryPath = path

	repl.HandleSlash("/status")
	repl.RecordInput("hello")
	repl.RecordInput("hello") // consecutive duplicate is ignored

	got := readHistoryFile(path, 0)
	if strings.Join(got, "|") != "/status|hello" {
		t.Fatalf("plain persisted history = %q", got)
	}

	m := NewModel(Options{
		Backend:     NewDemoBackend(fixedNow),
		Demo:        true,
		HistoryPath: path,
		Now:         func() time.Time { return fixedNow },
	})
	if strings.Join(m.history.items, "|") != "/status|hello" {
		t.Fatalf("model loaded history = %q", m.history.items)
	}
}
