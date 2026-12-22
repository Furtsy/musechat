package tui

import (
	"context"
	"os/exec"
	"time"
)

// Role says who wrote a message.
type Role int

const (
	RoleUser Role = iota
	RoleMuse
	RoleInfo
	RoleError
	RoleHelp
)

// Message is one entry of the conversation pane. At may be zero when the
// source has no timestamp.
type Message struct {
	Role Role
	Text string
	At   time.Time
}

// ChatInfo is one row of the chat list.
type ChatInfo struct {
	ID      string
	Title   string
	Updated time.Time
}

// Outcome is the result of a slash command that the backend handles itself.
type Outcome struct {
	Lines []string
	Err   error
	// Exec runs a child process with the terminal handed over, then quits.
	Exec *exec.Cmd
	// Quit leaves the UI right away; Message is printed once the screen is
	// restored. StateChanged tells the caller that the state file was rewritten.
	Quit         bool
	StateChanged bool
	Message      string
	// Refresh asks the UI to reload the chat list and the open chat after the
	// command (for chat mutations such as rename, pin, archive and delete).
	Refresh bool
}

// Backend is everything the UI needs from the outside world. Calls may block
// on the network, so the model only makes them from background commands and
// never two at once.
type Backend interface {
	AccountLabel() string
	Current() ChatInfo
	Chats() ([]ChatInfo, error)
	Open(target string) (ChatInfo, error)
	History() ([]Message, error)
	NewChat() ChatInfo
	// Send streams the reply: onPartial receives the full reply text so far.
	Send(ctx context.Context, text string, onPartial func(string)) (string, error)
	// Command handles /status, /account and /accounts.
	Command(name string, args []string) Outcome
}

// Result is what the caller learns after the UI exits.
type Result struct {
	StateChanged bool
	Message      string
}

// SlashCommand is one entry of the command menu.
type SlashCommand struct {
	Name string
	Desc string
}

// SlashCommands is the single list behind the menu, /help and the plain REPL
// completer.
var SlashCommands = []SlashCommand{
	{"/help", "show this help"},
	{"/new", "start a new chat"},
	{"/chats", "list your chats"},
	{"/account", "add, switch or remove accounts"},
	{"/accounts", "list saved accounts"},
	{"/open", "switch chat"},
	{"/rename", "rename the open chat"},
	{"/pin", "pin the open chat"},
	{"/unpin", "unpin the open chat"},
	{"/archive", "archive the open chat"},
	{"/unarchive", "unarchive the open chat"},
	{"/delete", "delete open chat (needs --yes)"},
	{"/search", "search all chats"},
	{"/history", "show current chat history"},
	{"/find", "search the open chat"},
	{"/retry", "resend last message (/regen)"},
	{"/copy", "copy code block [N] or all"},
	{"/export", "save the open chat to Markdown"},
	{"/status", "show account, VM and session"},
	{"/exit", "quit"},
}

// AccountSlashCommands are the /account sub-commands offered by the menu.
var AccountSlashCommands = []SlashCommand{
	{"/account add", "sign in and save another account"},
	{"/account switch", "switch the active account"},
	{"/account remove", "remove a saved account"},
	{"/account current", "show the active account"},
}

// Usage strings shared by the full-screen UI, the plain REPL and backends.
const (
	UsageRename = "usage: /rename <new title>"
	UsageDelete = "refusing to delete without --yes; usage: /delete --yes"
	UsageSearch = "usage: /search <query>"
)

func needsArgument(command string) bool {
	switch command {
	case "/open", "/account switch", "/account remove", "/rename", "/delete", "/search":
		return true
	}
	return false
}

// chatExporter is an optional Backend capability. /export uses it when the
// backend supports it and gives a clear error otherwise (demo, test fakes).
type chatExporter interface {
	ExportChat() (path string, err error)
}
