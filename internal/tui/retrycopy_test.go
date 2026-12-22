package tui

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	// Never touch the real clipboard from tests.
	systemCopy = func(string) error { return errNoClipboardTool }
	os.Exit(m.Run())
}

func TestResolveCopy(t *testing.T) {
	two := "intro\n```go\nfirst\n```\ntext\n```sh\nsecond\nline\n```\n"
	big := strings.Repeat("x", maxCopyBytes+1)
	tests := []struct {
		name    string
		msgs    []Message
		args    []string
		text    string
		note    string
		isErr   bool
		noteHas string
	}{
		{"default last block", []Message{{Role: RoleMuse, Text: two}}, nil, "second\nline", copiedNote, false, ""},
		{"empty block skipped", []Message{{Role: RoleMuse, Text: "```\nreal\n```\n```\n```\n"}}, nil, "real", copiedNote, false, ""},
		{"same as N=1", []Message{{Role: RoleMuse, Text: two}}, []string{"1"}, "second\nline", copiedNote, false, ""},
		{"default uses latest reply only", []Message{{Role: RoleMuse, Text: two}, {Role: RoleMuse, Text: "none"}}, nil, "", noCodeBlockNote, false, ""},
		{"one block singular", []Message{{Role: RoleMuse, Text: "```\na\n```"}}, []string{"2"}, "", "only 1 code block.", true, ""},
		{"no block", []Message{{Role: RoleMuse, Text: "plain"}}, nil, "", noCodeBlockNote, false, ""},
		{"N=1", []Message{{Role: RoleMuse, Text: two}}, []string{"1"}, "second\nline", copiedNote, false, ""},
		{"N=2", []Message{{Role: RoleMuse, Text: two}}, []string{"2"}, "first", "", false, "block 2"},
		{"N too big", []Message{{Role: RoleMuse, Text: two}}, []string{"3"}, "", "only 2 code blocks.", true, ""},
		{"N uses latest reply only", []Message{{Role: RoleMuse, Text: two}, {Role: RoleMuse, Text: "none"}}, []string{"1"}, "", noCodeBlockNote, false, ""},
		{"N zero", nil, []string{"0"}, "", usageCopy, true, ""},
		{"N junk", nil, []string{"x"}, "", usageCopy, true, ""},
		{"too many args", nil, []string{"1", "2"}, "", usageCopy, true, ""},
		{"all", []Message{{Role: RoleUser, Text: "q"}, {Role: RoleMuse, Text: " hi there \n"}}, []string{"all"}, "hi there", copiedReplyNote, false, ""},
		{"all without reply", []Message{{Role: RoleUser, Text: "q"}}, []string{"all"}, "", noReplyNote, false, ""},
		{"all too large", []Message{{Role: RoleMuse, Text: big}}, []string{"all"}, "", replyTooLargeNote, true, ""},
		{"block too large", []Message{{Role: RoleMuse, Text: "```\n" + big + "\n```"}}, []string{"1"}, "", codeTooLargeNote, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, note, isErr := resolveCopy(tt.msgs, tt.args)
			if text != tt.text || isErr != tt.isErr {
				t.Fatalf("got (%q, %v), want (%q, %v)", text, isErr, tt.text, tt.isErr)
			}
			if tt.note != "" && !strings.Contains(note, tt.note) {
				t.Fatalf("note = %q, want %q", note, tt.note)
			}
			if tt.noteHas != "" && !strings.Contains(note, tt.noteHas) {
				t.Fatalf("note = %q, want %q", note, tt.noteHas)
			}
		})
	}
}

func TestCopyResultFeedback(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name         string
		oscErr, sErr error
		wantRole     Role
		wantText     string
	}{
		{"osc ok", nil, boom, RoleInfo, copiedNote},
		{"tool ok", boom, nil, RoleInfo, copiedNote},
		{"both ok", nil, nil, RoleInfo, copiedNote},
		{"both fail", boom, boom, RoleError, osc52UnavailableNote},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			old := systemCopy
			systemCopy = func(string) error { return tt.sErr }
			t.Cleanup(func() { systemCopy = old })
			m := newTestModel(t, 100, 30, false)
			before := len(m.msgs)
			_, cmd := m.Update(oscMsg{err: tt.oscErr, text: "x", note: copiedNote})
			if len(m.msgs) != before {
				t.Fatal("note shown before the copy result")
			}
			run(t, m, cmd)
			last := m.msgs[len(m.msgs)-1]
			if last.Role != tt.wantRole || last.Text != tt.wantText {
				t.Fatalf("last = %+v", last)
			}
		})
	}
}

func TestSlashDescriptionsFitMenu(t *testing.T) {
	for _, c := range SlashCommands {
		if n := len([]rune(c.Desc)); n > 30 {
			t.Errorf("%s description is %d runes: %q", c.Name, n, c.Desc)
		}
	}
}

func TestPlainCopyFallsBackToSystemClipboard(t *testing.T) {
	var got string
	old := systemCopy
	systemCopy = func(s string) error { got = s; return nil }
	t.Cleanup(func() { systemCopy = old })
	be := &plainFakeBackend{msgs: []Message{{Role: RoleMuse, Text: "```\nabc\n```"}}}
	repl, out, errOut := newPlainHarness(t, be)
	repl.HandleSlash("/copy")
	if got != "abc" || !strings.Contains(out.String(), copiedNote) || errOut.Len() != 0 {
		t.Fatalf("got=%q out=%q err=%q", got, out.String(), errOut.String())
	}

	systemCopy = func(string) error { return errors.New("boom") }
	out.Reset()
	repl.HandleSlash("/copy")
	if !strings.Contains(errOut.String(), osc52UnavailableNote) {
		t.Fatalf("err = %q", errOut.String())
	}
}

func TestPlainRetryNote(t *testing.T) {
	repl, out, _ := newPlainHarness(t, &plainFakeBackend{})
	repl.HandleSlash("/retry")
	if !strings.Contains(out.String(), retryPlainNote) {
		t.Fatalf("out = %q", out.String())
	}
}

func TestRetry(t *testing.T) {
	tests := []struct {
		name      string
		cmd       string
		msgs      []Message
		busy      bool
		wantSend  bool
		wantNote  string
		wantLastU string
	}{
		{"retry resends last user message", "/retry", []Message{{Role: RoleUser, Text: "one"}, {Role: RoleMuse, Text: "a"}, {Role: RoleUser, Text: "two"}, {Role: RoleMuse, Text: "b"}}, false, true, "", "two"},
		{"regen alias", "/regen", []Message{{Role: RoleUser, Text: "one"}, {Role: RoleMuse, Text: "a"}}, false, true, "", "one"},
		{"empty chat", "/retry", nil, false, false, noRetryNote, ""},
		{"only muse messages", "/retry", []Message{{Role: RoleMuse, Text: "hi"}}, false, false, noRetryNote, ""},
		{"busy", "/retry", []Message{{Role: RoleUser, Text: "one"}}, true, false, busyCommand, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestModel(t, 100, 30, false)
			m.msgs = tt.msgs
			m.busy = tt.busy
			before := len(m.msgs)
			cmd := m.slash(tt.cmd)
			if tt.wantSend {
				if m.pending == nil || cmd == nil {
					t.Fatal("retry must start a send")
				}
				m.pending.cancel()
				last := m.msgs[len(m.msgs)-1]
				if last.Role != RoleUser || last.Text != tt.wantLastU {
					t.Fatalf("last = %#v", last)
				}
				return
			}
			if m.pending != nil || cmd != nil || len(m.msgs) != before+1 {
				t.Fatalf("must only add a note: pending=%v msgs=%d", m.pending != nil, len(m.msgs))
			}
			if got := m.msgs[len(m.msgs)-1].Text; got != tt.wantNote {
				t.Fatalf("note = %q, want %q", got, tt.wantNote)
			}
		})
	}
}

func TestRetryListedInCommands(t *testing.T) {
	if !isListedCommand("/retry") {
		t.Fatal("/retry missing from SlashCommands")
	}
	if allowedWhileBusy("/retry") {
		t.Fatal("/retry must not run while busy")
	}
}

func TestWindowTitle(t *testing.T) {
	tests := []struct {
		name    string
		title   string
		pending bool
		want    string
	}{
		{"titled", "Plan", false, "musechat — Plan"},
		{"pending", "Plan", true, "… musechat — Plan"},
		{"untitled", "", false, "musechat — " + untitled},
		{"multiline", "a\nb", false, "musechat — a b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestModel(t, 100, 30, false)
			m.current.Title = tt.title
			if tt.pending {
				m.pending = &pending{}
			}
			if got := m.windowTitle(); got != tt.want {
				t.Fatalf("title = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTitleCmdOnlyOnChange(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	m.title = ""
	if m.titleCmd() == nil {
		t.Fatal("first call must emit a title")
	}
	if m.titleCmd() != nil {
		t.Fatal("unchanged title must not emit a command")
	}
	m.pending = &pending{}
	cmd := m.titleCmd()
	if cmd == nil {
		t.Fatal("pending marker must change the title")
	}
	if _, ok := cmd().(interface{}); !ok {
		t.Fatal("title command must return a message")
	}
	m.pending = nil
	if m.titleCmd() == nil {
		t.Fatal("clearing pending must change the title")
	}
}
