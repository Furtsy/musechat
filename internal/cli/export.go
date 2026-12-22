package cli

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	defaultExportDir = "muse-export"
	exportSource     = "musechat"
	shortIDLen       = 12
	undatedChat      = "undated"
)

// chatSource is the part of chat.Service that export needs.
type chatSource interface {
	ListSessions() ([]chat.SessionInfo, error)
	History(sessionID string, limit int) ([]chat.Event, error)
}

type exportOptions struct {
	dir      string
	format   string // "md", "json" or "html"
	session  string // one chat id; empty exports all chats (--all or no selection)
	progress io.Writer
	written  map[string]bool // lower-cased file names written in this run
	// ctx stops a multi-chat export between chats when set.
	ctx context.Context
}

// exportedFile describes one file written by an export.
type exportedFile struct {
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
	Path      string `json:"path"`
	Messages  int    `json:"messages"`
	Updated   string `json:"updated,omitempty"`
}

type transcript struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Created  string    `json:"created"`
	Updated  string    `json:"updated"`
	Source   string    `json:"source"`
	Messages []message `json:"messages"`
}

type message struct {
	ID   string `json:"id,omitempty"`
	Role string `json:"role"`
	Text string `json:"text"`
	Time string `json:"time,omitempty"`
}

func exportCommand(st *state.State, f flags, log func(string, string)) error {
	opts, err := exportOptionsFrom(f)
	if err != nil {
		return err
	}
	return withConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		// History selects a chat as a side effect; leave the user's current one alone.
		var files []exportedFile
		var err error
		withSideSession(st, func() { files, err = runExport(service, opts) })
		if err != nil {
			return err
		}
		if f.has("json") {
			if files == nil {
				files = []exportedFile{} // an empty list, not null
			}
			printJSON(map[string]any{"out": opts.dir, "format": opts.format, "count": len(files), "files": files})
		} else if len(files) > 0 {
			_, _ = fmt.Fprintf(os.Stdout, "Exported %d chat(s) to %s\n", len(files), opts.dir)
		}
		return nil
	})
}

func exportOptionsFrom(f flags) (exportOptions, error) {
	dir := cmp.Or(f.value("out"), f.value("dir"), defaultExportDir)
	opts := exportOptions{dir: dir, format: cmp.Or(f.value("format"), "md"), session: f.value("session"), progress: os.Stderr}
	if opts.format != "md" && opts.format != "json" && opts.format != "html" {
		return opts, usagef("--format must be md, json or html")
	}
	if f.has("all") && opts.session != "" {
		return opts, usagef("use either --session <id> or --all, not both")
	}
	return opts, nil
}

// runExport writes one file per chat and returns what it wrote. A chat whose
// history cannot be read is reported and skipped, except for auth failures.
func runExport(src chatSource, opts exportOptions) ([]exportedFile, error) {
	sessions, err := src.ListSessions()
	if err != nil {
		return nil, err
	}
	exportAll := opts.session == ""
	if !exportAll {
		sessions = []chat.SessionInfo{pickSession(sessions, opts.session)}
	}
	if err := os.MkdirAll(opts.dir, 0o700); err != nil {
		return nil, fmt.Errorf("cannot create %s: %w", opts.dir, err)
	}
	opts.written = map[string]bool{}
	var files []exportedFile
	failed := 0
	for i, session := range sessions {
		if opts.ctx != nil {
			if err := opts.ctx.Err(); err != nil {
				return files, err
			}
		}
		file, err := exportOne(src, session, opts)
		if opts.ctx != nil {
			if cerr := opts.ctx.Err(); cerr != nil {
				return files, cerr
			}
		}
		switch {
		case err != nil && hatch.IsAuth(err):
			return files, err
		case err != nil:
			failed++
			_, _ = fmt.Fprintf(opts.progress, "[%d/%d] skipped %s: %s\n", i+1, len(sessions), textutil.SingleLine(session.SessionID), textutil.SingleLine(err.Error()))
		case file.Path == "":
			_, _ = fmt.Fprintf(opts.progress, "[%d/%d] %s is empty, skipped\n", i+1, len(sessions), textutil.SingleLine(session.SessionID))
		default:
			files = append(files, file)
			_, _ = fmt.Fprintf(opts.progress, "[%d/%d] %s\n", i+1, len(sessions), file.Path)
		}
	}
	if opts.format == "html" && exportAll {
		if err := writeHTMLIndex(opts.dir, files); err != nil {
			return files, err
		}
	}
	if failed > 0 {
		return files, fmt.Errorf("%d chat(s) could not be exported", failed)
	}
	return files, nil
}

// pickSession falls back to a bare session for an id the list lacks.
func pickSession(sessions []chat.SessionInfo, id string) chat.SessionInfo {
	for _, session := range sessions {
		if session.SessionID == id {
			return session
		}
	}
	return chat.SessionInfo{SessionID: id}
}

// exportOne writes one chat. A chat without messages yields a zero exportedFile.
func exportOne(src chatSource, session chat.SessionInfo, opts exportOptions) (exportedFile, error) {
	events, err := src.History(session.SessionID, maxHistoryLimit)
	if err != nil {
		return exportedFile{}, err
	}
	if len(events) >= maxHistoryLimit {
		_, _ = fmt.Fprintf(opts.progress, "warning: %s returned %d messages; older ones may be missing\n", textutil.SingleLine(session.SessionID), len(events))
	}
	t := buildTranscript(session, events)
	if len(t.Messages) == 0 {
		return exportedFile{}, nil
	}
	data, err := renderTranscript(t, opts.format)
	if err != nil {
		return exportedFile{}, err
	}
	path := exportPath(opts.dir, t, opts.format, opts.written)
	if err := state.WriteFileAtomic(path, data); err != nil {
		return exportedFile{}, err
	}
	return exportedFile{SessionID: t.ID, Title: t.Title, Path: path, Messages: len(t.Messages), Updated: t.Updated}, nil
}

func buildTranscript(session chat.SessionInfo, events []chat.Event) transcript {
	t := transcript{ID: session.SessionID, Title: textutil.SingleLine(session.Title), Source: exportSource}
	var first, last time.Time
	for _, event := range events {
		text := strings.TrimSpace(textutil.Safe(event.Text))
		if text == "" || (event.Role != "user" && event.Role != "assistant") {
			continue
		}
		when := event.Time()
		if first.IsZero() || (!when.IsZero() && when.Before(first)) {
			first = when
		}
		if when.After(last) {
			last = when
		}
		t.Messages = append(t.Messages, message{ID: event.ID, Role: event.Role, Text: text, Time: formatTime(when)})
	}
	updated := parseTime(session.UpdatedAt)
	if updated.IsZero() {
		updated = last
	}
	if first.IsZero() {
		first = updated
	}
	t.Created, t.Updated = formatTime(first), formatTime(updated)
	return t
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func renderTranscript(t transcript, format string) ([]byte, error) {
	switch format {
	case "json":
		data, err := json.MarshalIndent(t, "", "  ")
		return append(data, '\n'), err
	case "html":
		return []byte(renderHTML(t)), nil
	default:
		return []byte(renderMarkdown(t)), nil
	}
}

func renderMarkdown(t transcript) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nid: %s\ntitle: %s\ncreated: %s\nupdated: %s\nsource: %s\n---\n\n", yamlString(t.ID), yamlString(t.Title), yamlString(t.Created), yamlString(t.Updated), t.Source)
	fmt.Fprintf(&b, "# %s\n", cmp.Or(t.Title, "Untitled"))
	for _, m := range t.Messages {
		who := "**Muse**"
		if m.Role == "user" {
			who = "**You**"
		}
		if m.Time != "" {
			who += " (" + m.Time + ")"
		}
		fmt.Fprintf(&b, "\n%s\n\n%s\n", who, m.Text)
	}
	return b.String()
}

// yamlString quotes s as a double-quoted YAML scalar; JSON strings are valid YAML.
func yamlString(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

// shortID is the first 12 hex characters of the SHA-256 of the full chat id: a
// stable, collision-resistant tag that does not depend on how ids look.
func shortID(chatID string) string {
	sum := sha256.Sum256([]byte(chatID))
	return hex.EncodeToString(sum[:])[:shortIDLen]
}

// legacyShortID is the 8-character slug prefix older versions used.
func legacyShortID(chatID string) string {
	short := strings.ReplaceAll(textutil.Slug(chatID, "chat"), "-", "")
	return short[:min(len(short), 8)]
}

// exportPath names the file <date>-<slug>-<shortid>.<ext>. A file that already
// holds this chat (same id in its front matter or JSON) keeps its name, so
// re-exports overwrite instead of duplicating even when the title or dates
// changed. Any other file, on disk or written earlier in this run, is never
// replaced: the name gets a numeric suffix instead.
func exportPath(dir string, t transcript, format string, written map[string]bool) string {
	short, legacy := shortID(t.ID), legacyShortID(t.ID)
	entries, _ := os.ReadDir(dir)
	pattern := exportNamePattern(format, short, legacy)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !pattern.MatchString(name) {
			continue
		}
		if path := filepath.Join(dir, name); fileHoldsChat(path, format, t.ID) {
			written[strings.ToLower(name)] = true
			return path
		}
	}
	date := undatedChat
	if stamp := cmp.Or(t.Created, t.Updated); len(stamp) >= len("2006-01-02") {
		date = stamp[:len("2006-01-02")]
	}
	base := date + "-" + textutil.Slug(t.Title, "chat") + "-" + short
	for n := 1; ; n++ {
		name := base + "." + format
		if n > 1 {
			name = fmt.Sprintf("%s-%d.%s", base, n, format)
		}
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); os.IsNotExist(err) && !written[strings.ToLower(name)] {
			written[strings.ToLower(name)] = true
			return path
		}
	}
}

// exportNamePattern matches <...>-<short>[-N].<format> for the current or the
// legacy short id.
func exportNamePattern(format string, shorts ...string) *regexp.Regexp {
	for i, s := range shorts {
		shorts[i] = regexp.QuoteMeta(s)
	}
	return regexp.MustCompile("-(?:" + strings.Join(shorts, "|") + ")(?:-\\d+)?\\." + regexp.QuoteMeta(format) + "$")
}

// fileHoldsChat reports whether the exported file at path is the export of chatID.
func fileHoldsChat(path, format, chatID string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	if format == "json" {
		var head struct {
			ID string `json:"id"`
		}
		return json.NewDecoder(file).Decode(&head) == nil && head.ID == chatID
	}
	if format == "html" {
		marker := `name="muse-chat-id" content="` + html.EscapeString(chatID) + `"`
		scanner := bufio.NewScanner(file)
		for line := 0; scanner.Scan() && line < 20; line++ {
			if strings.Contains(scanner.Text(), marker) {
				return true
			}
		}
		return false
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 4096), 1<<20)
	for line := 0; scanner.Scan() && line < 12; line++ {
		text := scanner.Text()
		if line == 0 && text != "---" {
			return false
		}
		if line > 0 && text == "---" {
			return false
		}
		if value, ok := strings.CutPrefix(text, "id: "); ok {
			var got string
			return json.Unmarshal([]byte(value), &got) == nil && got == chatID
		}
	}
	return false
}

// renderHTML writes a self-contained, script-free page. Code fences become
// <pre><code class="language-x">; all other text is escaped and keeps its line
// breaks. There is no Markdown dependency and nothing is loaded from a CDN.
func renderHTML(t transcript) string {
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "<meta name=\"muse-chat-id\" content=\"%s\">\n", html.EscapeString(t.ID))
	fmt.Fprintf(&b, "<title>%s</title>\n", html.EscapeString(cmp.Or(t.Title, "Untitled")))
	b.WriteString("<style>body{max-width:52rem;margin:2rem auto;padding:0 1rem;font:16px/1.55 system-ui,sans-serif;color:#1f2328;background:#fff}h1{font-size:1.5rem;margin-bottom:.25rem}.meta{color:#656d76;font-size:.85rem;margin-bottom:2rem}.msg{margin:1.5rem 0}.msg header{font-size:.85rem;color:#656d76;margin-bottom:.35rem}.msg.user .text{background:#f6f8fa;border-radius:8px;padding:.75rem 1rem}.text{overflow-wrap:anywhere}pre{background:#f6f8fa;padding:1rem;border-radius:8px;overflow:auto}code{font-family:ui-monospace,SFMono-Regular,Consolas,monospace;font-size:.9em}@media(prefers-color-scheme:dark){body{background:#0d1117;color:#e6edf3}.msg.user .text{background:#161b22}pre{background:#161b22}.meta,.msg header{color:#8b949e}}</style>\n")
	b.WriteString("</head>\n<body>\n")
	fmt.Fprintf(&b, "<h1>%s</h1>\n", html.EscapeString(cmp.Or(t.Title, "Untitled")))
	fmt.Fprintf(&b, "<p class=\"meta\">%s · %s</p>\n", html.EscapeString(t.ID), html.EscapeString(cmp.Or(t.Updated, t.Created)))
	for _, m := range t.Messages {
		who, class := "Muse", "assistant"
		if m.Role == "user" {
			who, class = "You", "user"
		}
		fmt.Fprintf(&b, "<article class=\"msg %s\">\n<header><strong>%s</strong>", class, who)
		if m.Time != "" {
			fmt.Fprintf(&b, " · <time>%s</time>", html.EscapeString(m.Time))
		}
		b.WriteString("</header>\n<div class=\"text\">\n")
		b.WriteString(renderHTMLText(m.Text))
		b.WriteString("</div>\n</article>\n")
	}
	b.WriteString("</body>\n</html>\n")
	return b.String()
}

func renderHTMLText(text string) string {
	var b strings.Builder
	inCode := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if inCode {
				b.WriteString("</code></pre>\n")
				inCode = false
				continue
			}
			inCode = true
			lang := safeLanguage(strings.TrimSpace(strings.TrimPrefix(trimmed, "```")))
			b.WriteString("<pre><code")
			if lang != "" {
				fmt.Fprintf(&b, " class=\"language-%s\"", lang)
			}
			b.WriteString(">")
			continue
		}
		b.WriteString(html.EscapeString(line))
		if inCode {
			b.WriteString("\n")
		} else {
			b.WriteString("<br>\n")
		}
	}
	if inCode {
		b.WriteString("</code></pre>\n")
	}
	return b.String()
}

func safeLanguage(lang string) string {
	if lang == "" {
		return ""
	}
	for _, r := range lang {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '+' {
			continue
		}
		return ""
	}
	return strings.ToLower(lang)
}

// indexMarker identifies an index.html that a previous export wrote.
const indexMarker = `<meta name="generator" content="musechat export index">`

// writeHTMLIndex lists every exported page. It is written only for a full
// export, so `--session` never replaces the index with a single entry. An
// existing index.html without indexMarker belongs to someone else and is kept.
func writeHTMLIndex(dir string, files []exportedFile) error {
	path := filepath.Join(dir, "index.html")
	if old, err := os.ReadFile(path); !os.IsNotExist(err) && (err != nil || !strings.Contains(string(old), indexMarker)) {
		return fmt.Errorf("chats were exported, but %s was not created by musechat export and was left alone; move it or use another --out", path)
	}
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString(indexMarker + "\n<title>Muse chats</title>\n")
	b.WriteString("<style>body{max-width:44rem;margin:2rem auto;padding:0 1rem;font:16px/1.55 system-ui,sans-serif;color:#1f2328;background:#fff}h1{font-size:1.5rem}li{margin:.4rem 0}.meta{color:#656d76;font-size:.85rem}@media(prefers-color-scheme:dark){body{background:#0d1117;color:#e6edf3}.meta{color:#8b949e}}</style>\n")
	b.WriteString("</head>\n<body>\n<h1>Muse chats</h1>\n<ul>\n")
	for _, file := range files {
		fmt.Fprintf(&b, "<li><a href=\"%s\">%s</a> <span class=\"meta\">%s · %d messages</span></li>\n",
			html.EscapeString(filepath.Base(file.Path)), html.EscapeString(cmp.Or(file.Title, "Untitled")),
			html.EscapeString(file.Updated), file.Messages)
	}
	b.WriteString("</ul>\n</body>\n</html>\n")
	return state.WriteFileAtomic(path, []byte(b.String()))
}
