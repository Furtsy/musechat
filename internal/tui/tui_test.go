package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestColorSequences(t *testing.T) {
	theme := &Theme{Color: true}
	colored := theme.AccentText("muse")
	if !strings.Contains(colored, "\x1b[38;2;75;147;255m") {
		t.Fatalf("accent is not Muse blue: %q", colored)
	}
	plain := (&Theme{Color: false}).AccentText("muse")
	if plain != "muse" {
		t.Fatalf("plain = %q", plain)
	}
	if got := theme.Bold("x"); got != "\x1b[1mx\x1b[0m" {
		t.Fatalf("bold = %q", got)
	}
}

func TestMascot(t *testing.T) {
	mascotColor := renderMascot(termenv.TrueColor)
	if len(mascotMono) != mascotHeight/2 || len(mascotColor) != len(mascotMono) {
		t.Fatalf("mascot has %d/%d rows", len(mascotMono), len(mascotColor))
	}
	for _, line := range mascotMono {
		if strings.Contains(line, "\x1b") {
			t.Fatalf("mono mascot has escapes: %q", line)
		}
	}
	if !strings.Contains(strings.Join(mascotMono, ""), "█") || !strings.Contains(strings.Join(mascotColor, ""), "\x1b[38;2;251;220;185m") {
		t.Fatal("mascot is not drawn in the face colour")
	}
}

func TestMascotFollowsColorProfile(t *testing.T) {
	trueColor := strings.Join(renderMascot(termenv.TrueColor), "")
	if !strings.Contains(trueColor, "38;2;") {
		t.Fatal("true-colour mascot lacks 24-bit escapes")
	}
	for _, profile := range []termenv.Profile{termenv.ANSI256, termenv.ANSI} {
		out := strings.Join(renderMascot(profile), "")
		if strings.Contains(out, ";2;") || strings.Contains(out, "38;2") {
			t.Errorf("profile %v still emits 24-bit escapes: %q", profile, out[:60])
		}
		if !strings.Contains(out, "\x1b[") {
			t.Errorf("profile %v lost colour", profile)
		}
	}
	if !strings.Contains(strings.Join(renderMascot(termenv.ANSI256), ""), "38;5;") {
		t.Error("256-colour mascot lacks palette escapes")
	}
	if got := strings.Join(renderMascot(termenv.Ascii), ""); got != strings.Join(mascotMono, "") || strings.Contains(got, "\x1b") {
		t.Errorf("ascii mascot = %q", got)
	}
}

func TestThemeDowngradesThroughProfile(t *testing.T) {
	for _, profile := range []termenv.Profile{termenv.ANSI256, termenv.ANSI} {
		theme := &Theme{Color: true, Profile: profile}
		for _, text := range []string{theme.AccentText("muse"), theme.Dim("muse")} {
			if strings.Contains(text, "38;2") || !strings.Contains(text, "\x1b[") || !strings.HasSuffix(text, "muse\x1b[0m") {
				t.Errorf("profile %v: %q", profile, text)
			}
		}
	}
	ascii := &Theme{Color: true, Profile: termenv.Ascii}
	if ascii.AccentText("x") != "x" || ascii.Bold("x") != "x" || ascii.Dim("x") != "x" {
		t.Error("ascii profile must be plain")
	}
	dark := (&Theme{Color: true}).AccentText("x")
	light := (&Theme{Color: true, Light: true}).AccentText("x")
	if dark == light || !strings.Contains(light, "38;2;11;95;214") {
		t.Errorf("light accent = %q, dark = %q", light, dark)
	}
}

func TestAccentSGR(t *testing.T) {
	if got := AccentSGR(termenv.TrueColor, false); got != "\x1b[38;2;75;147;255m" {
		t.Errorf("true colour = %q", got)
	}
	if got := AccentSGR(termenv.ANSI256, false); !strings.HasPrefix(got, "\x1b[38;5;") {
		t.Errorf("256 colour = %q", got)
	}
	if got := AccentSGR(termenv.Ascii, false); got != "" {
		t.Errorf("ascii = %q", got)
	}
	if AccentSGR(termenv.TrueColor, true) == AccentSGR(termenv.TrueColor, false) {
		t.Error("light accent equals dark accent")
	}
}

func TestSnapshotProfilesAndBackgrounds(t *testing.T) {
	dark := snapshot(110, 32, Options{Color: true, Profile: termenv.TrueColor})
	if dark != Snapshot(110, 32, true) {
		t.Fatal("Snapshot is not the dark true-colour default")
	}
	light := snapshot(110, 32, Options{Color: true, Profile: termenv.TrueColor, Light: true})
	if light == dark {
		t.Fatal("light snapshot equals dark snapshot")
	}
	// Dark text (#d7dde8) is unreadable on white; the light palette must not use it.
	if !strings.Contains(dark, "38;2;215;221;232") || strings.Contains(light, "38;2;215;221;232") {
		t.Error("light snapshot still uses the dark text colour")
	}
	if !strings.Contains(light, "38;2;31;39;51") {
		t.Error("light snapshot lacks the dark ink text colour")
	}
	for _, profile := range []termenv.Profile{termenv.ANSI256, termenv.ANSI} {
		out := snapshot(110, 32, Options{Color: true, Profile: profile})
		if strings.Contains(out, "38;2;") || strings.Contains(out, "48;2;") {
			t.Errorf("profile %v leaked 24-bit escapes", profile)
		}
		if !strings.Contains(out, "\x1b[") {
			t.Errorf("profile %v lost colour", profile)
		}
		for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
			if ansi.StringWidth(line) > 110 {
				t.Fatalf("profile %v: row too wide", profile)
			}
		}
	}
	if out := snapshot(110, 32, Options{Color: true, Profile: termenv.Ascii}); strings.Contains(out, "\x1b") {
		t.Error("ascii profile snapshot has escapes")
	}
}

func TestBackgroundDetectionHelpers(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	if dark, ok := backgroundFromEnv(env(map[string]string{"MUSE_BACKGROUND": "Light"})); !ok || dark {
		t.Error("MUSE_BACKGROUND=Light")
	}
	if dark, ok := backgroundFromEnv(env(map[string]string{"MUSE_BACKGROUND": " dark "})); !ok || !dark {
		t.Error("MUSE_BACKGROUND=dark")
	}
	if _, ok := backgroundFromEnv(env(nil)); ok {
		t.Error("unset MUSE_BACKGROUND counted as set")
	}
	cases := map[string]bool{"15;0": false, "0;15": true, "15;default;0": false, "0;7": true, "12;8": false, "": false, "x": false}
	for value, want := range cases {
		if got := lightFromColorFgBg(value); got != want {
			t.Errorf("COLORFGBG %q light = %v, want %v", value, got, want)
		}
	}
}

func TestDumbTerminalSkipsAltScreenAndMouse(t *testing.T) {
	env := func(term string) func(string) string {
		return func(key string) string {
			if key == "TERM" {
				return term
			}
			return ""
		}
	}
	if !dumbTerminal(env("dumb")) || dumbTerminal(env("xterm-256color")) || dumbTerminal(env("")) {
		t.Fatal("dumbTerminal misreads TERM")
	}
	if got := programOptions(true, true); len(got) != 0 {
		t.Fatalf("dumb terminal got %d program options (alt screen or mouse)", len(got))
	}
	if got := programOptions(true, false); len(got) != 2 {
		t.Fatalf("normal terminal with alt screen got %d options", len(got))
	}
	if got := programOptions(false, false); len(got) != 1 {
		t.Fatalf("no-clear terminal got %d options", len(got))
	}
}

func TestPlainHelpListsAllCommands(t *testing.T) {
	out := New(false, false).PlainHelp()
	for _, c := range SlashCommands {
		if !strings.Contains(out, c.Name) {
			t.Errorf("plain help lacks %s", c.Name)
		}
	}
	for _, want := range []string{"/account", "/accounts", "/find", "/copy", "/export"} {
		if !strings.Contains(out, want) {
			t.Errorf("plain help lacks %s", want)
		}
	}
	if strings.Contains(out, "Tab completes") {
		t.Error("plain help must not advertise Tab completion")
	}
}
