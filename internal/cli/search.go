package cli

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Furtsy/musechat/internal/agent"
	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	defaultSearchLimit  = 10
	maxSearchLimit      = 1000
	maxSnippetsPerFile  = 3
	snippetRadius       = 60
	maxSearchLine       = 64 << 20
	maxSearchFileBytes  = 16 << 20
	maxSearchFiles      = 5000
	maxSearchQueryBytes = 8 << 10
	maxSearchTerms      = 32
	frontMatterLines    = 20
	searchBufSize       = 64 * 1024
)

var updatedLine = regexp.MustCompile(`^\s*"?updated"?\s*:\s*"?(\d{4}-\d{2}-\d{2}T[0-9:.+\-Z]+)`)

// searchQuery holds lower-cased terms: every include term must appear in a
// file, and no exclude term may.
type searchQuery struct {
	include []string
	exclude []string
}

type matchLine struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

type searchHit struct {
	File    string      `json:"file"`
	Score   int         `json:"score"`
	Updated string      `json:"updated,omitempty"`
	Matches []matchLine `json:"matches"`

	updated time.Time
	terms   []string
}

// parseSearchQuery splits text into words, "quoted phrases" and -excluded
// words (or -"excluded phrases").
func parseSearchQuery(text string) (searchQuery, error) {
	var q searchQuery
	if len(text) > maxSearchQueryBytes {
		return q, usagef("search query is too long (limit %d bytes)", maxSearchQueryBytes)
	}
	runes := []rune(text)
	for i := 0; i < len(runes); {
		if unicode.IsSpace(runes[i]) {
			i++
			continue
		}
		negate := runes[i] == '-' && i+1 < len(runes) && !unicode.IsSpace(runes[i+1])
		if negate {
			i++
		}
		var term string
		term, i = readTerm(runes, i)
		term = fold(strings.TrimSpace(term))
		if term != "" && len(q.include)+len(q.exclude) >= maxSearchTerms {
			return q, usagef("search query has too many terms (limit %d)", maxSearchTerms)
		}
		switch {
		case term == "":
		case negate:
			q.exclude = append(q.exclude, term)
		default:
			q.include = append(q.include, term)
		}
	}
	if len(q.include) == 0 {
		return q, usagef("usage: musechat search <query> (words, \"quoted phrases\", -excluded)")
	}
	return q, nil
}

func readTerm(runes []rune, i int) (string, int) {
	start := i
	if runes[i] == '"' {
		start++
		for i = start; i < len(runes) && runes[i] != '"'; i++ {
		}
		return string(runes[start:i]), min(i+1, len(runes))
	}
	for i < len(runes) && !unicode.IsSpace(runes[i]) {
		i++
	}
	return string(runes[start:i]), i
}

// queryFromArgs rebuilds the query text. One argument is already a full query
// ("exact phrase" -skip); with several, an argument containing spaces was quoted
// by the user's shell and so is a phrase.
func queryFromArgs(rest []string) string {
	if len(rest) == 1 {
		return rest[0]
	}
	parts := make([]string, len(rest))
	for i, arg := range rest {
		parts[i] = arg
		if strings.ContainsFunc(arg, unicode.IsSpace) && !strings.Contains(arg, `"`) {
			parts[i] = `"` + arg + `"`
		}
	}
	return strings.Join(parts, " ")
}

func searchCommandWithLog(f flags, rest []string, p painter, log func(string, string)) error {
	if f.has("remote") {
		return remoteSearchCommand(f, rest, p, log)
	}
	limit, err := f.intInRange("limit", 1, maxSearchLimit, defaultSearchLimit)
	if err != nil {
		return err
	}
	text := queryFromArgs(rest)
	q, err := parseSearchQuery(text)
	if err != nil {
		return err
	}
	hits, err := searchDir(cmp.Or(f.value("dir"), defaultExportDir), q, os.Stderr)
	if err != nil {
		return err
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	printSearch(f, hits, text, p)
	return nil
}

func printSearch(f flags, hits []searchHit, query string, p painter) {
	if f.has("json") {
		if hits == nil {
			hits = []searchHit{}
		}
		printJSON(hits)
		return
	}
	if len(hits) == 0 {
		_, _ = fmt.Fprintf(os.Stdout, "No matches for %s.\n", textutil.SingleLine(query))
		return
	}
	for _, hit := range hits {
		_, _ = fmt.Fprintf(os.Stdout, "%s %s\n", p.paint("bold", textutil.SingleLine(hit.File)), p.paint("dim", fmt.Sprintf("(%d matches)", hit.Score)))
		for _, m := range hit.Matches {
			_, _ = fmt.Fprintf(os.Stdout, "  %s %s\n", p.paint("dim", strconv.Itoa(m.Line)+":"), highlight(m.Text, hit.terms, p))
		}
	}
}

// searchOptions tunes one scan. The CLI search keeps the plain local view;
// MCP search hides credential files and redacts snippets before they leave the
// process.
type searchOptions struct {
	skipSecrets bool
	redact      bool
}

// searchDir scans the .md and .json files directly inside dir and returns the
// matching ones, best first: most matches, then most recently updated. Files it
// cannot read completely are skipped with a warning on warn.
func searchDir(dir string, q searchQuery, warn io.Writer) ([]searchHit, error) {
	return searchDirContext(context.Background(), dir, q, warn, searchOptions{})
}

func searchDirContext(ctx context.Context, dir string, q searchQuery, warn io.Writer, opts searchOptions) ([]searchHit, error) {
	var hits []searchHit
	scanned := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && d.Name() == ".git" {
				return filepath.SkipDir
			}
			if opts.skipSecrets && path != dir {
				if rel, rerr := filepath.Rel(dir, path); rerr != nil || agent.IsSecretPath(filepath.ToSlash(rel)+"/") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		// A symlink or a device could lead outside dir or never end.
		if !d.Type().IsRegular() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext != ".md" && ext != ".json" && ext != ".html" {
			return nil
		}
		if opts.skipSecrets {
			if rel, rerr := filepath.Rel(dir, path); rerr != nil || agent.IsSecretPath(filepath.ToSlash(rel)) {
				return nil
			}
		}
		if scanned >= maxSearchFiles {
			return fmt.Errorf("search stopped after %d files; narrow --dir or run the search in a smaller folder", maxSearchFiles)
		}
		scanned++
		if hit, ok := searchFile(path, q, warn, opts); ok {
			hits = append(hits, hit)
		}
		return nil
	})
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("export directory %q does not exist; create one with `musechat export --out %s`", dir, dir)
		}
		return nil, fmt.Errorf("cannot read %s: %w", dir, err)
	}
	slices.SortFunc(hits, func(a, b searchHit) int {
		switch {
		case a.Score != b.Score:
			return b.Score - a.Score
		case !a.updated.Equal(b.updated):
			return b.updated.Compare(a.updated)
		}
		return strings.Compare(a.File, b.File)
	})
	return hits, nil
}

// errStopSearch ends a scan early once the file is known to be excluded.
var errStopSearch = errors.New("stop search")

// messageLabel is the "**You** (time)" / "**Muse**" line of a Markdown export.
var messageLabel = regexp.MustCompile(`^\*\*(?:You|Muse)\*\*(?: \(.*\))?$`)

// searchFile matches q against the message text of one export. A file that
// cannot be read completely never matches: an exclusion could hide in the
// unread part.
func searchFile(path string, q searchQuery, warn io.Writer, opts searchOptions) (searchHit, bool) {
	file, err := os.Open(path)
	if err != nil {
		_, _ = fmt.Fprintf(warn, "warning: skipped %s: %v\n", path, err)
		return searchHit{}, false
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxSearchFileBytes+1))
	if err != nil {
		_, _ = fmt.Fprintf(warn, "warning: skipped %s: %v\n", path, err)
		return searchHit{}, false
	}
	if len(data) > maxSearchFileBytes {
		_, _ = fmt.Fprintf(warn, "warning: skipped %s: file is larger than %d bytes\n", path, maxSearchFileBytes)
		return searchHit{}, false
	}
	hit := searchHit{File: path, terms: q.include}
	seen := make([]bool, len(q.include))
	visit := func(number int, line string) error {
		if opts.redact {
			line = agent.Redact(line)
		}
		lower := fold(line)
		if slices.ContainsFunc(q.exclude, func(term string) bool { return strings.Contains(lower, term) }) {
			return errStopSearch
		}
		count := 0
		for i, term := range q.include {
			if n := strings.Count(lower, term); n > 0 {
				seen[i] = true
				count += n
			}
		}
		hit.Score += count
		if count > 0 && len(hit.Matches) < maxSnippetsPerFile {
			hit.Matches = append(hit.Matches, matchLine{Line: number, Text: snippet(line, q.include)})
		}
		return nil
	}
	reader := bytes.NewReader(data)
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json":
		hit.updated, err = scanJSON(reader, visit)
	case ".html":
		err = scanHTML(reader, visit)
	default:
		hit.updated, err = scanMarkdown(reader, visit)
	}
	switch {
	case errors.Is(err, errStopSearch):
		return searchHit{}, false
	case err != nil:
		_, _ = fmt.Fprintf(warn, "warning: skipped %s: %v\n", path, err)
		return searchHit{}, false
	}
	if slices.Contains(seen, false) {
		return searchHit{}, false
	}
	if info, err := file.Stat(); err == nil && hit.updated.IsZero() {
		hit.updated = info.ModTime()
	}
	hit.Updated = formatTime(hit.updated)
	return hit, true
}

// scanMarkdown feeds visit the searchable lines of a file: with a YAML front
// matter block it is an export, so the front matter and the **You**/**Muse**
// labels are skipped. Line numbers are file lines. It returns the front
// matter's updated time.
func scanMarkdown(r io.Reader, visit func(int, string) error) (time.Time, error) {
	var head []string
	var updated time.Time
	frontEnd, started := 0, false
	emit := func(number int, line string) error {
		if frontEnd > 0 && messageLabel.MatchString(line) {
			return nil
		}
		return visit(number, line)
	}
	// flush decides from the first lines whether the file has front matter, then
	// visits the lines held back so far.
	flush := func() error {
		started = true
		frontEnd = frontMatterEnd(head)
		updated = frontMatterUpdated(head, frontEnd)
		for i := frontEnd; i < len(head); i++ {
			if err := emit(i+1, head[i]); err != nil {
				return err
			}
		}
		return nil
	}
	err := readLines(r, func(number int, line string) error {
		if started {
			return emit(number, line)
		}
		head = append(head, line)
		if len(head) > frontMatterLines {
			return flush()
		}
		return nil
	})
	if err == nil && !started {
		err = flush()
	}
	return updated, err
}

// frontMatterEnd returns the number of leading lines taken by a YAML front
// matter block, or 0 when head does not start with a closed one.
func frontMatterEnd(head []string) int {
	if len(head) == 0 || head[0] != "---" {
		return 0
	}
	for i := 1; i < len(head); i++ {
		if head[i] == "---" {
			return i + 1
		}
	}
	return 0
}

// frontMatterUpdated reads the updated time from the front matter, or from the
// first lines when the file has none.
func frontMatterUpdated(head []string, frontEnd int) time.Time {
	scope := head[:min(len(head), frontMatterLines)]
	if frontEnd > 0 {
		scope = head[:frontEnd]
	}
	var updated time.Time
	for _, line := range scope {
		if m := updatedLine.FindStringSubmatch(line); m != nil && updated.IsZero() {
			updated = parseTime(m[1])
		}
	}
	return updated
}

// readLines calls visit with every numbered line of r. Lines may be very long
// (see readSearchLine).
func readLines(r io.Reader, visit func(number int, line string) error) error {
	reader := bufio.NewReaderSize(r, searchBufSize)
	for number := 1; ; number++ {
		line, err := readSearchLine(reader, number)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := visit(number, line); err != nil {
			return err
		}
	}
}

// readSearchLine reads one line of any length up to maxSearchLine; a longer
// line is an error rather than silently dropped. io.EOF means no more lines.
func readSearchLine(r *bufio.Reader, number int) (string, error) {
	var line []byte
	for {
		part, isPrefix, err := r.ReadLine()
		if err != nil {
			if err == io.EOF && len(line) > 0 {
				return string(line), nil
			}
			return "", err
		}
		line = append(line, part...)
		if len(line) > maxSearchLine {
			return "", fmt.Errorf("line %d is longer than %d bytes", number, maxSearchLine)
		}
		if !isPrefix {
			return string(line), nil
		}
	}
}

// scanJSON feeds visit the title and message texts of a JSON export (Line is
// the message number, 0 for the title). A JSON file that is not an export is
// searched as plain text.
func scanJSON(file io.ReadSeeker, visit func(int, string) error) (time.Time, error) {
	var t transcript
	dec := json.NewDecoder(file)
	err := dec.Decode(&t)
	if err == nil {
		// Content after the first JSON value means this is not a single export.
		var extra json.RawMessage
		if dec.Decode(&extra) != io.EOF {
			err = errors.New("content after the JSON value")
		}
	}
	if err != nil || (t.Title == "" && len(t.Messages) == 0) {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return time.Time{}, err
		}
		return scanPlain(file, visit)
	}
	updated := parseTime(t.Updated)
	if t.Title != "" {
		if err := visit(0, t.Title); err != nil {
			return updated, err
		}
	}
	for i, m := range t.Messages {
		for _, line := range strings.Split(m.Text, "\n") {
			if err := visit(i+1, line); err != nil {
				return updated, err
			}
		}
	}
	return updated, nil
}

// scanPlain visits every line of a file that is not a Muse export.
var htmlTag = regexp.MustCompile(`<[^>]*>`)

// scanHTML searches the text of a generated HTML export. Tags are dropped and
// entities are decoded; the page has no scripts, so this is only text.
func scanHTML(r io.Reader, visit func(int, string) error) error {
	return readLines(r, func(number int, line string) error {
		text := html.UnescapeString(htmlTag.ReplaceAllString(line, " "))
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return visit(number, text)
	})
}

func scanPlain(r io.Reader, visit func(int, string) error) (time.Time, error) {
	var updated time.Time
	err := readLines(r, func(number int, line string) error {
		if number <= frontMatterLines && updated.IsZero() {
			if m := updatedLine.FindStringSubmatch(line); m != nil {
				updated = parseTime(m[1])
			}
		}
		return visit(number, line)
	})
	return updated, err
}

// foldRune lower-cases r and treats Turkish dotted and dotless i like i, so "İstanbul",
// "ISTANBUL" and "istanbul" all match each other.
func foldRune(r rune) rune {
	switch r {
	case 'İ', 'I', 'ı':
		return 'i'
	}
	return unicode.ToLower(r)
}

func fold(s string) string { return strings.Map(foldRune, s) }

// foldWithOffsets folds s and maps every byte of the folded text back to the
// byte offset of its rune in s, so matches can be cut from the original.
func foldWithOffsets(s string) (string, []int) {
	var b strings.Builder
	offsets := make([]int, 0, len(s)+1)
	for i, r := range s {
		before := b.Len()
		b.WriteRune(foldRune(r))
		for ; before < b.Len(); before++ {
			offsets = append(offsets, i)
		}
	}
	return b.String(), append(offsets, len(s))
}

// snippet trims line to a window around its first match.
func snippet(line string, terms []string) string {
	line = strings.TrimSpace(textutil.Safe(line))
	folded, offsets := foldWithOffsets(line)
	at := -1
	for _, term := range terms {
		if i := strings.Index(folded, term); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}
	if at < 0 {
		at = 0
	} else {
		at = offsets[at]
	}
	start, end := max(0, at-snippetRadius), min(len(line), at+snippetRadius*2)
	for start > 0 && !utf8.RuneStart(line[start]) {
		start--
	}
	for end < len(line) && !utf8.RuneStart(line[end]) {
		end++
	}
	out := line[start:end]
	if start > 0 {
		out = "…" + out
	}
	if end < len(line) {
		out += "…"
	}
	return out
}

// highlight marks every term occurrence when colors are on.
func highlight(text string, terms []string, p painter) string {
	text = textutil.Safe(text)
	if !p.enabled {
		return text
	}
	folded, offsets := foldWithOffsets(text)
	var b strings.Builder
	done := 0 // bytes of text already written
	for pos := 0; pos < len(folded); {
		next, length := -1, 0
		for _, term := range terms {
			if i := strings.Index(folded[pos:], term); i >= 0 && (next < 0 || i < next || (i == next && len(term) > length)) {
				next, length = i, len(term)
			}
		}
		if next < 0 {
			break
		}
		start, end := offsets[pos+next], offsets[pos+next+length]
		b.WriteString(text[done:start])
		b.WriteString(p.paint("yellow", text[start:end]))
		done, pos = end, pos+next+length
	}
	b.WriteString(text[done:])
	return b.String()
}
