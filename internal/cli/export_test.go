package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
)

type fakeSource struct {
	sessions []chat.SessionInfo
	events   map[string][]chat.Event
	failFor  string
}

func (s *fakeSource) ListSessions() ([]chat.SessionInfo, error) { return s.sessions, nil }

func (s *fakeSource) History(id string, _ int) ([]chat.Event, error) {
	if id == s.failFor {
		return nil, errors.New("boom")
	}
	return s.events[id], nil
}

func evt(role, text, created string) chat.Event {
	return chat.Event{ID: role + text, Role: role, Text: text, Raw: map[string]any{"created_at": created}}
}

func newFake() *fakeSource {
	return &fakeSource{
		sessions: []chat.SessionInfo{
			{SessionID: "aaaaaaaa-1111-4222-8333-444444444444", Title: "Plan the trip", UpdatedAt: "2026-03-02T10:00:00Z"},
			{SessionID: "bbbbbbbb-1111-4222-8333-444444444444", Title: "../../CON", UpdatedAt: "2026-03-03T10:00:00Z"},
			{SessionID: "cccccccc-1111-4222-8333-444444444444", Title: "Empty"},
		},
		events: map[string][]chat.Event{
			"aaaaaaaa-1111-4222-8333-444444444444": {
				evt("user", "Where to go?", "2026-03-01T09:30:00Z"),
				evt("assistant", "Lisbon.\x1b[31m", "2026-03-01T09:31:00Z"),
			},
			"bbbbbbbb-1111-4222-8333-444444444444": {evt("user", "hi", "2026-03-03T09:00:00Z")},
		},
	}
}

func exportTo(t *testing.T, src chatSource, dir, format, session string) []exportedFile {
	t.Helper()
	files, err := runExport(src, exportOptions{dir: dir, format: format, session: session, progress: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestExportMarkdown(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	files := exportTo(t, newFake(), dir, "md", "")
	if len(files) != 2 {
		t.Fatalf("files = %+v (empty chat must be skipped)", files)
	}
	data, err := os.ReadFile(files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"---\nid: \"aaaaaaaa-1111-4222-8333-444444444444\"\n", "title: \"Plan the trip\"\n",
		"created: \"2026-03-01T09:30:00Z\"\n", "updated: \"2026-03-02T10:00:00Z\"\n", "source: musechat\n---",
		"**You** (2026-03-01T09:30:00Z)\n\nWhere to go?", "**Muse** (2026-03-01T09:31:00Z)\n\nLisbon.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "\x1b") {
		t.Error("control characters leaked")
	}
	if got := filepath.Base(files[0].Path); got != "2026-03-01-plan-the-trip-"+shortID("aaaaaaaa-1111-4222-8333-444444444444")+".md" {
		t.Errorf("file name = %q", got)
	}
}

func TestExportNamesAreSafe(t *testing.T) {
	dir := t.TempDir()
	for _, file := range exportTo(t, newFake(), dir, "md", "") {
		if filepath.Dir(file.Path) != dir {
			t.Errorf("%q escaped %q", file.Path, dir)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "..", "..", "CON")); err == nil {
		t.Error("wrote outside the export directory")
	}
}

func TestExportIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	src := newFake()
	exportTo(t, src, dir, "md", "")
	src.sessions[0].Title = "Renamed trip"
	src.sessions[0].UpdatedAt = "2026-04-01T00:00:00Z"
	src.events["aaaaaaaa-1111-4222-8333-444444444444"] = append(src.events["aaaaaaaa-1111-4222-8333-444444444444"], evt("user", "thanks", "2026-04-01T00:00:00Z"))
	files := exportTo(t, src, dir, "md", "")
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("re-export left %d files, want 2", len(entries))
	}
	data, _ := os.ReadFile(files[0].Path)
	if !strings.Contains(string(data), "Renamed trip") || !strings.Contains(string(data), "thanks") {
		t.Fatalf("file was not refreshed:\n%s", data)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Errorf("temporary file left behind: %s", entry.Name())
		}
	}
}

func TestExportJSONAndSingleSession(t *testing.T) {
	dir := t.TempDir()
	files := exportTo(t, newFake(), dir, "json", "aaaaaaaa-1111-4222-8333-444444444444")
	if len(files) != 1 || !strings.HasSuffix(files[0].Path, ".json") {
		t.Fatalf("files = %+v", files)
	}
	var parsed transcript
	data, _ := os.ReadFile(files[0].Path)
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Source != "musechat" || len(parsed.Messages) != 2 || parsed.Messages[1].Role != "assistant" {
		t.Fatalf("parsed = %+v", parsed)
	}
	if strings.Contains(string(data), "cookie") {
		t.Error("export mentions credentials")
	}
}

func TestExportReportsFailuresButKeepsGoing(t *testing.T) {
	src := newFake()
	src.failFor = "aaaaaaaa-1111-4222-8333-444444444444"
	var progress bytes.Buffer
	files, err := runExport(src, exportOptions{dir: t.TempDir(), format: "md", progress: &progress})
	if err == nil || len(files) != 1 || !strings.Contains(progress.String(), "skipped") {
		t.Fatalf("files=%d err=%v progress=%q", len(files), err, progress.String())
	}
	if !strings.Contains(progress.String(), "[2/3]") {
		t.Errorf("progress lacks counters: %q", progress.String())
	}
}

func TestExportOptionsValidation(t *testing.T) {
	cases := [][]string{{"--format", "xml"}, {"--all", "--session", "x"}}
	for _, argv := range cases {
		f, err := parseArgs(append([]string{"export"}, argv...))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := exportOptionsFrom(f); err == nil {
			t.Errorf("%v accepted", argv)
		} else if code, _ := classify(err); code != exitUsage {
			t.Errorf("%v: code %d", argv, code)
		}
	}
	f, _ := parseArgs([]string{"export"})
	opts, err := exportOptionsFrom(f)
	if err != nil || opts.dir != "muse-export" || opts.format != "md" {
		t.Fatalf("defaults = %+v err=%v", opts, err)
	}
}

func TestExportStopsOnAuthError(t *testing.T) {
	src := &authFailSource{fakeSource: *newFake()}
	_, err := runExport(src, exportOptions{dir: t.TempDir(), format: "md", progress: &bytes.Buffer{}})
	if code, _ := classify(err); code != exitAuth {
		t.Fatalf("err = %v", err)
	}
}

type authFailSource struct{ fakeSource }

func (s *authFailSource) History(string, int) ([]chat.Event, error) {
	return nil, hatch.ErrSessionInvalid
}

func TestExportShortIDIsHashOfFullID(t *testing.T) {
	a, b := "aaaaaaaa-1111-4222-8333-444444444444", "aaaaaaaa-2222-4222-8333-444444444444"
	if len(shortID(a)) != 12 || shortID(a) == shortID(b) {
		t.Fatalf("short ids %q %q", shortID(a), shortID(b))
	}
	src := &fakeSource{
		sessions: []chat.SessionInfo{{SessionID: a, Title: "Same"}, {SessionID: b, Title: "Same"}},
		events: map[string][]chat.Event{
			a: {evt("user", "first", "2026-03-01T09:30:00Z")},
			b: {evt("user", "second", "2026-03-01T09:30:00Z")},
		},
	}
	dir := t.TempDir()
	files := exportTo(t, src, dir, "md", "")
	if len(files) != 2 || files[0].Path == files[1].Path {
		t.Fatalf("chats sharing an 8-char prefix collided: %+v", files)
	}
	for _, f := range files {
		if !strings.Contains(f.Path, shortID(f.SessionID)) {
			t.Errorf("%s lacks the hash id", f.Path)
		}
	}
}

func TestExportKeepsUnrelatedFiles(t *testing.T) {
	id := "aaaaaaaa-1111-4222-8333-444444444444"
	src := &fakeSource{
		sessions: []chat.SessionInfo{{SessionID: id, Title: "Plan"}},
		events:   map[string][]chat.Event{id: {evt("user", "hi", "2026-03-01T09:30:00Z")}},
	}
	for _, format := range []string{"md", "json"} {
		dir := t.TempDir()
		target := exportPath(dir, transcript{ID: id, Title: "Plan", Created: "2026-03-01T09:30:00Z"}, format, map[string]bool{})
		for _, content := range []string{"my own notes\n", "---\nid: \"someone-else\"\n---\n", `{"id":"someone-else"}`} {
			if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			files := exportTo(t, src, dir, format, "")
			if len(files) != 1 || files[0].Path == target || !strings.HasSuffix(files[0].Path, "-2."+format) {
				t.Fatalf("%s/%q: files = %+v", format, content, files)
			}
			if got, _ := os.ReadFile(target); string(got) != content {
				t.Fatalf("unrelated file replaced: %q", got)
			}
			// the suffixed file is ours, so a re-export reuses it instead of adding -3
			again := exportTo(t, src, dir, format, "")
			if len(again) != 1 || again[0].Path != files[0].Path {
				t.Fatalf("re-export moved: %+v then %+v", files, again)
			}
			_ = os.Remove(files[0].Path)
		}
	}
}

func TestExportReusesFileOfSameChatEvenIfRetitled(t *testing.T) {
	id := "aaaaaaaa-1111-4222-8333-444444444444"
	src := &fakeSource{
		sessions: []chat.SessionInfo{{SessionID: id, Title: "Old title"}},
		events:   map[string][]chat.Event{id: {evt("user", "hi", "2026-03-01T09:30:00Z")}},
	}
	for _, format := range []string{"md", "json"} {
		dir := t.TempDir()
		first := exportTo(t, src, dir, format, "")
		src.sessions[0].Title = "New title"
		second := exportTo(t, src, dir, format, "")
		src.sessions[0].Title = "Old title"
		entries, _ := os.ReadDir(dir)
		if len(first) != 1 || len(second) != 1 || first[0].Path != second[0].Path || len(entries) != 1 {
			t.Fatalf("%s: first %+v second %+v entries %d", format, first, second, len(entries))
		}
	}
}

func TestExportPathReservesNamesWithinRun(t *testing.T) {
	dir := t.TempDir()
	tr := transcript{ID: "x-1", Title: "T", Created: "2026-03-01T09:30:00Z"}
	written := map[string]bool{}
	first := exportPath(dir, tr, "md", written)
	second := exportPath(dir, tr, "md", written)
	if first == second || !strings.HasSuffix(second, "-2.md") {
		t.Fatalf("first %q second %q", first, second)
	}
}

func TestExportHTMLIsEscapedAndIndexed(t *testing.T) {
	src := &fakeSource{
		sessions: []chat.SessionInfo{{SessionID: "html-chat", Title: "Code <test>", UpdatedAt: "2026-04-01T10:00:00Z"}},
		events: map[string][]chat.Event{"html-chat": {
			evt("user", "show me", "2026-04-01T09:59:00Z"),
			evt("assistant", "Sure:\n```go\nif a < b {\n}\n```\n<script>alert(1)</script>", "2026-04-01T10:00:00Z"),
		}},
	}
	dir := t.TempDir()
	files := exportTo(t, src, dir, "html", "")
	if len(files) != 1 {
		t.Fatalf("files = %+v", files)
	}
	data, err := os.ReadFile(files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	for _, want := range []string{
		`<meta name="muse-chat-id" content="html-chat">`,
		`class="language-go"`,
		`if a &lt; b {`,
		`&lt;script&gt;alert(1)&lt;/script&gt;`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q in page", want)
		}
	}
	if strings.Contains(page, "<script>alert") {
		t.Fatal("HTML injection survived")
	}
	index, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(index), filepath.Base(files[0].Path)) || !strings.Contains(string(index), "Code &lt;test&gt;") {
		t.Fatalf("index = %s", index)
	}
	// A re-export reuses the same file instead of making a copy.
	again := exportTo(t, src, dir, "html", "")
	if again[0].Path != files[0].Path {
		t.Fatalf("re-export path = %q, want %q", again[0].Path, files[0].Path)
	}
}

func TestExportAllFlagExportsAllChatsWithFlags(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	f, err := parseArgs([]string{"export", "--all", "--format", "json", "--out", dir})
	if err != nil {
		t.Fatal(err)
	}
	opts, err := exportOptionsFrom(f)
	if err != nil {
		t.Fatal(err)
	}
	if opts.dir != dir || opts.format != "json" || opts.session != "" {
		t.Fatalf("options = %+v", opts)
	}
	opts.progress = &bytes.Buffer{}
	files, err := runExport(newFake(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("files = %+v, want both non-empty chats", files)
	}
	for _, file := range files {
		if filepath.Dir(file.Path) != dir || !strings.HasSuffix(file.Path, ".json") {
			t.Errorf("file = %+v", file)
		}
	}
}

func TestExportDirIsAliasForOut(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	f, err := parseArgs([]string{"export", "--dir", dir})
	if err != nil {
		t.Fatal(err)
	}
	opts, err := exportOptionsFrom(f)
	if err != nil {
		t.Fatal(err)
	}
	if opts.dir != dir || opts.format != "md" || opts.session != "" {
		t.Fatalf("options = %+v", opts)
	}
}

func TestPickSessionFindsKnownAndFallsBackToBareID(t *testing.T) {
	sessions := []chat.SessionInfo{
		{SessionID: "s-1", Title: "First"},
		{SessionID: "s-2", Title: "Second"},
	}

	known := pickSession(sessions, "s-2")
	if known.SessionID != "s-2" || known.Title != "Second" {
		t.Fatalf("known = %+v", known)
	}
	unknown := pickSession(sessions, "s-new")
	if unknown.SessionID != "s-new" || unknown.Title != "" {
		t.Fatalf("unknown = %+v", unknown)
	}
}

func TestSafeLanguageAcceptsSimpleLanguageTags(t *testing.T) {
	cases := map[string]string{
		"":          "",
		"EN":        "en",
		"pt-BR":     "pt-br",
		"zh_Hans+1": "zh_hans+1",
		"en/us":     "",
		"english!":  "",
		"a b":       "",
	}
	for input, want := range cases {
		if got := safeLanguage(input); got != want {
			t.Errorf("safeLanguage(%q) = %q, want %q", input, got, want)
		}
	}
}
