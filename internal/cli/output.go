package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/config"
	"github.com/Furtsy/musechat/internal/textutil"
	"github.com/Furtsy/musechat/internal/tui"
	"github.com/muesli/termenv"
	"golang.org/x/term"
)

// colors are the fixed escape sequences. "cyan" (the Muse accent) is a 24-bit
// colour and is built per terminal profile by makePainterFor instead.
var colors = map[string]string{
	"reset":  "\x1b[0m",
	"bold":   "\x1b[1m",
	"dim":    "\x1b[2m",
	"green":  "\x1b[32m",
	"yellow": "\x1b[33m",
	"red":    "\x1b[31m",
}

// painter colours text with ANSI escapes, or leaves it unchanged when colour is
// off (a plain terminal, NO_COLOR, --no-color, --json).
type painter struct {
	enabled bool
	accent  string // the "cyan" escape for this terminal's colour depth
}

// paint wraps text in the colour's escape sequence.
func (p painter) paint(color, text string) string {
	if !p.enabled {
		return text
	}
	sequence := colors[color]
	if color == "cyan" {
		sequence = p.accent
	}
	return sequence + text + colors["reset"]
}

// useColor reports whether the flags, config file and environment allow
// coloured output. Callers also check that the destination is a terminal.
// --no-color and NO_COLOR win: NO_COLOR is the user's environment-wide opt-out,
// so even color = "always" in the config file does not override it.
func useColor(f flags) bool {
	if f.has("no-color") || os.Getenv("NO_COLOR") != "" {
		return false
	}
	switch f.color {
	case "never":
		return false
	case "always":
		return true
	}
	return true
}

// makePainter colours text for the real terminal: its detected colour depth
// (TERM=dumb and NO_COLOR give plain text) and, from the environment, whether
// the background is light.
func makePainter(enabled bool) painter {
	if !enabled {
		return makePainterFor(termenv.Ascii, false)
	}
	return makePainterFor(tui.DetectProfile(), tui.LightBackgroundHint())
}

// makePainterFor colours text for a colour profile. The accent is downgraded
// to the profile (256 or 16 colours) instead of always sending 24-bit escapes.
func makePainterFor(profile termenv.Profile, light bool) painter {
	if profile == termenv.Ascii {
		return painter{}
	}
	return painter{enabled: true, accent: tui.AccentSGR(profile, light)}
}

// isTTY reports whether file is a real terminal. A character-device check is
// not enough: /dev/null (cron, systemd, docker without -t) is one too.
func isTTY(file *os.File) bool {
	return file != nil && term.IsTerminal(int(file.Fd()))
}

func makeLogger(f flags, p painter) func(string, string) {
	return func(message, level string) {
		if level == "verbose" && !f.has("verbose") {
			return
		}
		prefix := ""
		if level == "verbose" {
			prefix = p.paint("dim", "· ")
		}
		_, _ = fmt.Fprintf(os.Stderr, "%s%s\n", prefix, p.paint("dim", textutil.Safe(message)))
	}
}

func printJSON(value any) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return
	}
	_, _ = fmt.Fprintf(os.Stdout, "%s\n", data)
}

// jsonError is the stable shape of a --json failure. Field order is part of
// the documented contract: error first, then code.
type jsonError struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

// printJSONLine writes one compact JSON object, for contracts that promise a
// single line per event.
func printJSONLine(value any) {
	data, err := json.Marshal(value)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return
	}
	_, _ = fmt.Fprintf(os.Stdout, "%s\n", data)
}

// printResult prints value as JSON in --json mode, otherwise the formatted text.
func printResult(f flags, value any, format string, args ...any) {
	if f.has("json") {
		printJSON(value)
		return
	}
	_, _ = fmt.Fprintf(os.Stdout, format, args...)
}

func printEvents(events []chat.Event, p painter) {
	if len(events) == 0 {
		_, _ = fmt.Fprintln(os.Stdout, "(empty chat)")
		return
	}
	for _, event := range events {
		text := strings.TrimSpace(textutil.Safe(event.Text))
		if text == "" {
			continue
		}
		label := p.paint("dim", cmp.Or(textutil.Safe(event.Role), "event"))
		switch event.Role {
		case "assistant":
			label = p.paint("cyan", "muse")
		case "user":
			label = p.paint("green", "you")
		}
		_, _ = fmt.Fprintf(os.Stdout, "%s: %s\n", label, text)
	}
}

// msTimestampFloor: numeric times above this are milliseconds, not seconds.
const msTimestampFloor = 1e12

// parseTime reads the timestamp formats the server and the local state use:
// RFC 3339 (fractional seconds allowed) or Unix seconds or milliseconds. It
// returns the zero time for anything else.
func parseTime(value string) time.Time {
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t.UTC()
	}
	n, err := strconv.ParseFloat(value, 64)
	switch {
	case err != nil:
		return time.Time{}
	case n >= msTimestampFloor:
		return time.UnixMilli(int64(n)).UTC()
	}
	return time.Unix(int64(n), 0).UTC()
}

// timestamp formats a server time for the local zone, or "" when unknown.
func timestamp(value string) string {
	t := parseTime(value)
	if t.IsZero() {
		return ""
	}
	return t.Local().Format(time.DateTime)
}

func reportError(err error, argv []string) {
	if wantsJSONError(argv) {
		_, kind := classify(err)
		printJSONLine(jsonError{Error: err.Error(), Code: kind})
		return
	}
	_, _ = fmt.Fprintf(os.Stderr, "error: %s\n", textutil.Safe(err.Error()))
}

// wantsJSONError reports whether a failure should be emitted as JSON. The
// --json flag wins; otherwise config.toml's format = "json" applies unless an
// explicit --format flag overrides it (the same precedence as applyConfig).
func wantsJSONError(argv []string) bool {
	if hasJSONFlag(argv) {
		return true
	}
	if hasFormatFlag(argv) {
		return false
	}
	cfg, err := config.Load()
	return err == nil && cfg.Format == "json"
}

func hasJSONFlag(argv []string) bool {
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			return false
		}
		if arg == "--json" {
			return true
		}
		if name, _, inline := strings.Cut(strings.TrimPrefix(arg, "--"), "="); strings.HasPrefix(arg, "--") && valueFlags[name] && !inline {
			i++
		}
	}
	return false
}

func hasFormatFlag(argv []string) bool {
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			return false
		}
		if name, _, inline := strings.Cut(strings.TrimPrefix(arg, "--"), "="); strings.HasPrefix(arg, "--") && name == "format" {
			if inline {
				return true
			}
			if i+1 < len(argv) {
				return true
			}
		}
		if name, _, inline := strings.Cut(strings.TrimPrefix(arg, "--"), "="); strings.HasPrefix(arg, "--") && valueFlags[name] && !inline {
			i++
		}
	}
	return false
}
