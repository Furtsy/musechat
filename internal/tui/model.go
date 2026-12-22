package tui

import (
	"context"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"
)

const (
	defaultW   = 100
	defaultH   = 30
	maxInput   = 5 // text rows of the input box before it scrolls
	spinPeriod = 90 * time.Millisecond
)

type focusArea int

const (
	focusInput focusArea = iota
	focusSidebar
)

// Options configure a Model.
type Options struct {
	Backend Backend
	Color   bool
	Profile termenv.Profile // used only when Color is set
	// Light selects the colours made for light backgrounds. The zero value is
	// the dark palette, so demo snapshots are deterministic.
	Light bool
	Demo  bool
	// HistoryPath overrides the input-history file. Empty uses the shared
	// state-directory file for real sessions and disables persistence for
	// Demo sessions.
	HistoryPath string
	// NoHistory disables persisted input history (for example when
	// tui_history = false in the config file).
	NoHistory bool
	// Now is the clock; tests and snapshots pin it.
	Now func() time.Time
}

// pending is the reply currently being produced.
type pending struct {
	cancel context.CancelFunc
	ch     chan tea.Msg
}

// Model is the full-screen chat UI. It is shared by the real REPL and the
// demo; only the Backend differs.
type Model struct {
	be   Backend
	st   styles
	opts Options
	now  func() time.Time

	w, h     int
	focus    focusArea
	sideOff  bool // wide layout: sidebar collapsed with Ctrl+B
	overlay  bool // narrow layout: chat list shown full screen
	showHelp bool

	account   string
	chats     []ChatInfo
	cursor    int
	filter    string // sidebar title filter, case-insensitive substring
	filtering bool   // sidebar filter row is active
	current   ChatInfo
	loaded    bool

	msgs   []Message
	conv   convState
	stream int // index in msgs of the reply being streamed, -1 when none

	input       textarea.Model
	history     inputHistory
	historyPath string
	menu        slashMenu

	busy    bool
	pending *pending
	spin    int

	title  string // last window title emitted
	result Result
}

// NewModel builds a Model. Init loads the chat list and history.
func NewModel(o Options) *Model {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	historyPath := o.HistoryPath
	if o.NoHistory || historyDisabledByEnv() {
		historyPath = ""
	} else if historyPath == "" && !o.Demo {
		historyPath = defaultHistoryPath()
	}
	m := &Model{
		be:          o.Backend,
		st:          newStylesFor(o.Color, o.Profile, o.Light),
		opts:        o,
		now:         now,
		w:           defaultW,
		h:           defaultH,
		stream:      -1,
		account:     o.Backend.AccountLabel(),
		current:     o.Backend.Current(),
		conv:        convState{follow: true, dirty: true},
		historyPath: historyPath,
	}
	if historyPath != "" {
		m.history.load(readHistoryFile(historyPath, maxHistoryEntries))
	}
	m.input = newInput(&m.st)
	return m
}

// saveHistory persists one accepted input line when history is enabled.
func (m *Model) saveHistory(text string) {
	if m.historyPath == "" {
		return
	}
	_ = appendHistoryFile(m.historyPath, text, maxHistoryEntries)
}

// Result reports what the caller must know once the UI has exited.
func (m *Model) Result() Result { return m.result }

// Init loads the chat list and the current chat's history.
func (m *Model) Init() tea.Cmd {
	m.busy = true
	return tea.Batch(textarea.Blink, m.loadInitial(), tick(), m.titleCmd())
}

func tick() tea.Cmd {
	return tea.Tick(spinPeriod, func(time.Time) tea.Msg { return spinMsg{} })
}

// windowTitle is the terminal title: the chat name, with a marker while a
// reply is pending.
func (m *Model) windowTitle() string {
	title := "musechat — " + chatTitle(m.current.Title)
	if m.pending != nil {
		title = "… " + title
	}
	return title
}

// titleCmd returns a title command only when the title changed.
func (m *Model) titleCmd() tea.Cmd {
	title := m.windowTitle()
	if title == m.title {
		return nil
	}
	m.title = title
	return tea.SetWindowTitle(title)
}

// SetSize applies a terminal size.
func (m *Model) SetSize(w, h int) {
	m.w, m.h = max(w, 1), max(h, 1)
	m.conv.dirty = true
	m.fitInput()
}
