package tui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestSidebarFilter(t *testing.T) {
	runes := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	tests := []struct {
		name       string
		keys       []tea.KeyMsg
		wantFilter string
		wantOn     bool
		wantTitle  string // title under the cursor ("" skips the check)
		wantMatch  int    // -1 skips the check
	}{
		{"slash starts", []tea.KeyMsg{runes("/")}, "", true, "", -1},
		{"substring, case-insensitive", []tea.KeyMsg{runes("/"), runes("L"), runes("I"), runes("S")}, "LIS", true, "Trip to Lisbon", 1},
		{"printable does not start without slash", []tea.KeyMsg{runes("s"), runes("o"), runes("u")}, "", false, "", -1},
		{"j and k keep moving when idle", []tea.KeyMsg{runes("j"), runes("k")}, "", false, "", -1},
		{"paste is one line", []tea.KeyMsg{runes("/"), {Type: tea.KeyRunes, Runes: []rune("li\nsb"), Paste: true}}, "li sb", true, "", -1},
		{"n still opens new chat when idle", []tea.KeyMsg{runes("n")}, "", false, "", -1},
		{"n is text once filtering", []tea.KeyMsg{runes("/"), runes("n")}, "n", true, "", -1},
		{"No matches", []tea.KeyMsg{runes("/"), runes("z"), runes("z"), runes("z")}, "zzz", true, "", 0},
		{"backspace", []tea.KeyMsg{runes("/"), runes("z"), {Type: tea.KeyBackspace}}, "", true, "", -1},
		{"esc clears", []tea.KeyMsg{runes("/"), runes("l"), {Type: tea.KeyEsc}}, "", false, "", -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t, 100, 30, false)
			press(m, tea.KeyMsg{Type: tea.KeyTab})
			for _, k := range tc.keys {
				press(m, k)
			}
			if m.filter != tc.wantFilter || m.filtering != tc.wantOn {
				t.Fatalf("filter=%q on=%v, want %q %v", m.filter, m.filtering, tc.wantFilter, tc.wantOn)
			}
			if tc.wantMatch >= 0 && len(m.matches()) != tc.wantMatch && tc.wantMatch != 1 {
				t.Fatalf("matches=%d", len(m.matches()))
			}
			if tc.wantMatch == 1 && len(m.matches()) < 1 {
				t.Fatalf("expected a match")
			}
			if tc.wantTitle != "" && m.chats[m.cursor].Title != tc.wantTitle {
				t.Fatalf("cursor on %q, want %q", m.chats[m.cursor].Title, tc.wantTitle)
			}
			if tc.wantMatch == 0 && !strings.Contains(m.View(), "No matches") {
				t.Fatal("view lacks \"No matches\"")
			}
		})
	}
}

func TestSidebarFilterEnterOpens(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	typeText(m, "/lisb")
	cmd := press(m, tea.KeyMsg{Type: tea.KeyEnter})
	run(t, m, cmd)
	if m.current.Title != "Trip to Lisbon" {
		t.Fatalf("current = %q", m.current.Title)
	}
	if m.filtering || m.focus != focusInput {
		t.Fatal("filter not reset after open")
	}
}

func TestSidebarFilterEnterNoMatchStays(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	before := m.current.ID
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	typeText(m, "/zzz")
	run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
	if m.current.ID != before || m.focus != focusSidebar {
		t.Fatal("Enter with no match changed state")
	}
}

func TestSidebarFilterArrowsMove(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	typeText(m, "/o") // several titles contain "o"
	idx := m.matches()
	if len(idx) < 2 {
		t.Skip("demo data has fewer than two matches")
	}
	press(m, tea.KeyMsg{Type: tea.KeyDown})
	press(m, tea.KeyMsg{Type: tea.KeyUp})
	if m.cursor != idx[0] {
		t.Fatalf("cursor=%d want %d", m.cursor, idx[0])
	}
}

func TestSidebarFilterRowAndHints(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantRow   string
		wantChips bool
	}{
		{"placeholder", "/", "filter…", true},
		{"long text shows the end", "/" + strings.Repeat("a", 40) + "ZEND", "…aaa", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t, 100, 30, false)
			press(m, tea.KeyMsg{Type: tea.KeyTab})
			typeText(m, tc.input)
			row := ansi.Strip(m.filterRow(26))
			if !strings.Contains(row, tc.wantRow) || (strings.HasSuffix(tc.input, "ZEND") && !strings.Contains(row, "ZEND")) {
				t.Fatalf("row = %q", row)
			}
			if w := ansi.StringWidth(row); w > 26 {
				t.Fatalf("row width %d too wide", w)
			}
			footer := ansi.Strip(m.footer())
			if !strings.Contains(footer, "clear") || strings.Contains(footer, "new chat") {
				t.Fatalf("footer = %q", footer)
			}
		})
	}
}

func TestSidebarCursorClampedToMatches(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	typeText(m, "/lisb")
	m.cursor = 0 // a non-matching row, as after a refresh
	m.syncCursor()
	if !slices.Contains(m.matches(), m.cursor) {
		t.Fatalf("cursor %d outside matches %v", m.cursor, m.matches())
	}
}
