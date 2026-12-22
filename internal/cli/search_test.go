package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseSearchQuery(t *testing.T) {
	cases := []struct {
		in      string
		include []string
		exclude []string
	}{
		{"Deploy", []string{"deploy"}, nil},
		{`deploy -staging "Blue Green" -"old way"`, []string{"deploy", "blue green"}, []string{"staging", "old way"}},
		{`"unterminated phrase`, []string{"unterminated phrase"}, nil},
		{`ÇAY - x`, []string{"çay", "-", "x"}, nil},
	}
	for _, tc := range cases {
		q, err := parseSearchQuery(tc.in)
		if err != nil || !reflect.DeepEqual(q.include, tc.include) || !reflect.DeepEqual(q.exclude, tc.exclude) {
			t.Errorf("%q -> %+v err=%v", tc.in, q, err)
		}
	}
	for _, bad := range []string{"", "   ", "-only", `""`} {
		if _, err := parseSearchQuery(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func writeDoc(t *testing.T, dir, name, updated, body string) {
	t.Helper()
	text := "---\nid: x\nupdated: \"" + updated + "\"\nsource: muse-cli\n---\n" + body
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSearchQueryCapsAndContext(t *testing.T) {
	if _, err := parseSearchQuery(strings.Repeat("a", maxSearchQueryBytes+1)); err == nil {
		t.Fatal("oversized query accepted")
	}
	if _, err := parseSearchQuery(strings.Repeat("term ", maxSearchTerms+1)); err == nil {
		t.Fatal("query with too many terms accepted")
	}
	dir := t.TempDir()
	writeDoc(t, dir, "a.md", "2026-01-01T00:00:00Z", "needle\n")
	q, err := parseSearchQuery("needle")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := searchDirContext(ctx, dir, q, io.Discard, searchOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled search error = %v, want context.Canceled", err)
	}
}

func TestSearchRanksByCountThenRecency(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "a.md", "2026-01-01T00:00:00Z", "kubernetes once\n")
	writeDoc(t, dir, "b.md", "2026-02-01T00:00:00Z", "Kubernetes once\n")
	writeDoc(t, dir, "c.md", "2026-01-15T00:00:00Z", "kubernetes kubernetes KUBERNETES\n")
	writeDoc(t, dir, "ignored.txt", "2026-01-15T00:00:00Z", "kubernetes\n")
	q, _ := parseSearchQuery("kubernetes")
	hits, err := searchDir(dir, q, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, h := range hits {
		order = append(order, filepath.Base(h.File))
	}
	if !reflect.DeepEqual(order, []string{"c.md", "b.md", "a.md"}) {
		t.Fatalf("order = %v", order)
	}
	if hits[0].Score != 3 || hits[0].Matches[0].Line != 6 {
		t.Fatalf("hit = %+v", hits[0])
	}
}

func TestSearchPhrasesAndExclusions(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "one.md", "2026-01-01T00:00:00Z", "the blue green deploy\n")
	writeDoc(t, dir, "two.md", "2026-01-01T00:00:00Z", "blue sky, green grass\n")
	writeDoc(t, dir, "three.md", "2026-01-01T00:00:00Z", "the blue green deploy to staging\n")
	for query, want := range map[string][]string{
		`"blue green"`:          {"one.md", "three.md"},
		`"blue green" -staging`: {"one.md"},
		`blue green`:            {"one.md", "three.md", "two.md"},
		`deploy -"to staging"`:  {"one.md"},
		`nonexistentterm`:       nil,
	} {
		q, _ := parseSearchQuery(query)
		hits, err := searchDir(dir, q, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, h := range hits {
			got = append(got, filepath.Base(h.File))
		}
		if len(got) == 0 {
			got = nil
		}
		slices.Sort(got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s -> %v, want %v", query, got, want)
		}
	}
}

func TestSearchMissingDirSuggestsExport(t *testing.T) {
	q, _ := parseSearchQuery("x")
	_, err := searchDir(filepath.Join(t.TempDir(), "nope"), q, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "musechat export") {
		t.Fatalf("err = %v", err)
	}
}

func TestSnippetAndHighlight(t *testing.T) {
	long := strings.Repeat("padding ", 30) + "NEEDLE here " + strings.Repeat("tail ", 40)
	got := snippet(long, []string{"needle"})
	if !strings.Contains(got, "NEEDLE") || len([]rune(got)) > 200 || !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") {
		t.Fatalf("snippet = %q", got)
	}
	color := makePainter(true)
	marked := highlight("a Needle b", []string{"needle"}, color)
	if marked != "a "+color.paint("yellow", "Needle")+" b" {
		t.Fatalf("highlight = %q", marked)
	}
	if plain := highlight("a Needle b", []string{"needle"}, makePainter(false)); plain != "a Needle b" {
		t.Fatalf("plain = %q", plain)
	}
	if snippet("日本語のチャット needle 終わり", []string{"needle"}) == "" {
		t.Fatal("unicode snippet empty")
	}
}

func TestSearchFallsBackToModTime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plain.md")
	if err := os.WriteFile(path, []byte("hello world\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2025, 5, 5, 0, 0, 0, 0, time.UTC)
	_ = os.Chtimes(path, stamp, stamp)
	q, _ := parseSearchQuery("hello")
	hits, _ := searchDir(dir, q, io.Discard)
	if len(hits) != 1 || !hits[0].updated.Equal(stamp) {
		t.Fatalf("hits = %+v", hits)
	}
}

func TestQueryFromArgs(t *testing.T) {
	cases := map[string][]string{
		`deploy`:               {"deploy"},
		`"blue green" deploy`:  {"blue green", "deploy"},
		`"exact phrase" -skip`: {`"exact phrase" -skip`},
		`a b -c`:               {"a", "b", "-c"},
	}
	for want, args := range cases {
		if got := queryFromArgs(args); got != want {
			t.Errorf("queryFromArgs(%q) = %q, want %q", args, got, want)
		}
	}
}

func searchWith(t *testing.T, dir, query string) ([]string, string) {
	t.Helper()
	q, err := parseSearchQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	hits, err := searchDir(dir, q, &warn)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, h := range hits {
		names = append(names, filepath.Base(h.File))
	}
	return names, warn.String()
}

func TestSearchFindsMatchOnVeryLongLine(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("a ", 700_000) + "needleword " + strings.Repeat("b ", 10) // ~1.4 MiB on one line
	writeDoc(t, dir, "long.md", "2026-01-01T00:00:00Z", long+"\n")
	names, warn := searchWith(t, dir, "needleword")
	if !reflect.DeepEqual(names, []string{"long.md"}) || warn != "" {
		t.Fatalf("names=%v warn=%q", names, warn)
	}
}

func TestSearchUnreadableFileNeverSatisfiesExclusion(t *testing.T) {
	dir := t.TempDir()
	huge := strings.Repeat("x", maxSearchLine+10)
	writeDoc(t, dir, "huge.md", "2026-01-01T00:00:00Z", "wanted\n"+huge+" excluded\n")
	writeDoc(t, dir, "ok.md", "2026-01-01T00:00:00Z", "wanted\n")
	names, warn := searchWith(t, dir, "wanted -excluded")
	if !reflect.DeepEqual(names, []string{"ok.md"}) || !strings.Contains(warn, "huge.md") || !strings.Contains(warn, "skipped") {
		t.Fatalf("names=%v warn=%q", names, warn)
	}
}

func TestSearchIgnoresExportStructure(t *testing.T) {
	dir := t.TempDir()
	body := "# Trip\n\n**You** (2026-03-01T09:30:00Z)\n\nwhere to go\n\n**Muse**\n\nLisbon\n"
	text := "---\nid: \"chatidvalue\"\ntitle: \"Trip\"\ncreated: \"2026-03-01T09:30:00Z\"\nupdated: \"2026-03-02T09:30:00Z\"\nsource: muse-cli\n---\n\n" + body
	if err := os.WriteFile(filepath.Join(dir, "trip.md"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]bool{
		"lisbon": true, "chatidvalue": false, "source": false, "muse-cli": false, "created": false,
		"you": false, "muse": false, "2026-03-01t09": false, "trip": true, "lisbon -chatidvalue": true, "lisbon -muse": true,
	} {
		names, _ := searchWith(t, dir, query)
		if got := len(names) == 1; got != want {
			t.Errorf("%q matched=%v want %v", query, got, want)
		}
	}
	q, _ := parseSearchQuery("lisbon")
	hits, _ := searchDir(dir, q, &bytes.Buffer{})
	if len(hits) != 1 || hits[0].Matches[0].Line != 17 || hits[0].updated.Format(time.RFC3339) != "2026-03-02T09:30:00Z" {
		t.Fatalf("hits = %+v", hits)
	}
}

func TestSearchJSONSearchesTitleAndMessageText(t *testing.T) {
	dir := t.TempDir()
	data := `{"id":"secretidvalue","title":"Holiday plans","created":"2026-03-01T09:30:00Z","updated":"2026-03-02T09:30:00Z","source":"muse-cli","messages":[{"id":"m1","role":"user","text":"Where to go?\nSomewhere warm","time":"2026-03-01T09:30:00Z"},{"id":"m2","role":"assistant","text":"Lisbon"}]}`
	if err := os.WriteFile(filepath.Join(dir, "chat.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]bool{
		"lisbon": true, "holiday": true, "warm": true, "secretidvalue": false, "role": false, "assistant": false, "m1": false,
		"source": false, "time": false, "lisbon -warm": false, "lisbon -secretidvalue": true,
	} {
		names, _ := searchWith(t, dir, query)
		if got := len(names) == 1; got != want {
			t.Errorf("%q matched=%v want %v", query, got, want)
		}
	}
	// JSON that is not an export is still searched as text
	if err := os.WriteFile(filepath.Join(dir, "other.json"), []byte(`{"note":"plainly findable"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if names, _ := searchWith(t, dir, "findable"); !reflect.DeepEqual(names, []string{"other.json"}) {
		t.Fatalf("names = %v", names)
	}
}

func TestSearchJSONWithTrailingContentIsSearchedAsText(t *testing.T) {
	dir := t.TempDir()
	data := `{"title":"Holiday plans","messages":[{"role":"user","text":"Where to go?"}]}` + "\n" + `{"note":"trailing findable"}`
	if err := os.WriteFile(filepath.Join(dir, "two.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if names, _ := searchWith(t, dir, "findable"); !reflect.DeepEqual(names, []string{"two.json"}) {
		t.Fatalf("names = %v", names)
	}
}

func TestSearchFoldsTurkishI(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "tr.md", "2026-01-01T00:00:00Z", "İstanbul ve ISPARTA, ışık, diyarbakır\n")
	for _, query := range []string{"istanbul", "İSTANBUL", "ıstanbul", "isparta", "ISPARTA", "işik", "ışık", "DIYARBAKIR", "diyarbakir"} {
		if names, _ := searchWith(t, dir, query); len(names) != 1 {
			t.Errorf("%q did not match", query)
		}
	}
	q, _ := parseSearchQuery("istanbul")
	hits, _ := searchDir(dir, q, &bytes.Buffer{})
	if len(hits) != 1 || !strings.Contains(hits[0].Matches[0].Text, "İstanbul") {
		t.Fatalf("hits = %+v", hits)
	}
	color := makePainter(true)
	if got := highlight("İstanbul güzel", []string{"istanbul"}, color); got != color.paint("yellow", "İstanbul")+" güzel" {
		t.Fatalf("highlight = %q", got)
	}
	if got := highlight("ısı ISI", []string{"isi"}, color); got != color.paint("yellow", "ısı")+" "+color.paint("yellow", "ISI") {
		t.Fatalf("highlight = %q", got)
	}
}

func TestSearchLooksInSubdirectoriesButSkipsGit(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "nested", "deeper")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, sub, "found.md", "2026-01-01T00:00:00Z", "needle here\n")
	git := filepath.Join(dir, ".git")
	if err := os.MkdirAll(git, 0o700); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, git, "hidden.md", "2026-01-01T00:00:00Z", "needle in git\n")
	q, _ := parseSearchQuery("needle")
	hits, err := searchDir(dir, q, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || filepath.Base(hits[0].File) != "found.md" {
		t.Fatalf("hits = %+v", hits)
	}
}

func TestSearchReadsHTMLEscapes(t *testing.T) {
	dir := t.TempDir()
	page := `<!doctype html><html><body><div class="text">needle &amp; thread<br>` + "\n" + `&lt;script&gt;not code&lt;/script&gt;</div></body></html>`
	if err := os.WriteFile(filepath.Join(dir, "chat.html"), []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}
	q, _ := parseSearchQuery("needle & thread")
	hits, err := searchDir(dir, q, io.Discard)
	if err != nil || len(hits) != 1 || !strings.Contains(hits[0].Matches[0].Text, "needle & thread") {
		t.Fatalf("hits=%+v err=%v", hits, err)
	}
	q, _ = parseSearchQuery("div")
	if hits, _ := searchDir(dir, q, io.Discard); len(hits) != 0 {
		t.Fatalf("HTML tags must not be searchable: %+v", hits)
	}
}
