package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestMascotVariantRows(t *testing.T) {
	for _, light := range []bool{false, true} {
		if got := len(renderMascotVariant(termenv.TrueColor, light, false)); got != mascotHeight/2 {
			t.Errorf("light=%v full rows = %d", light, got)
		}
		compact := renderMascotVariant(termenv.TrueColor, light, true)
		if len(compact) != mascotCompactRows {
			t.Errorf("light=%v compact rows = %d", light, len(compact))
		}
		for _, line := range compact {
			if w := ansi.StringWidth(line); w != mascotCompactWidth {
				t.Errorf("compact width = %d", w)
			}
		}
	}
}

func TestMascotCompactMono(t *testing.T) {
	if len(mascotCompactMono) != mascotCompactRows {
		t.Fatalf("rows = %d", len(mascotCompactMono))
	}
	joined := strings.Join(mascotCompactMono, "\n")
	if strings.Contains(joined, "\x1b") {
		t.Fatal("mono compact has escapes")
	}
	if !strings.Contains(joined, "█") || !strings.Contains(joined, " ") {
		t.Fatal("compact mono lost fill")
	}
	// Eyes and mouth stay empty inside the solid face: rows 2-3 are not all full blocks.
	interior := strings.Trim(strings.Join(mascotCompactMono[2:4], ""), " █")
	if interior == "" {
		t.Fatalf("compact mono lost eyes:\n%s", joined)
	}
}

func TestMascotLightDiffers(t *testing.T) {
	dark := strings.Join(renderMascotVariant(termenv.TrueColor, false, false), "")
	light := strings.Join(renderMascotVariant(termenv.TrueColor, true, false), "")
	if dark == light {
		t.Fatal("light palette identical to dark")
	}
	if strings.Contains(light, "232;207;164") || strings.Contains(light, "251;220;185") {
		t.Fatal("light variant still uses pale fur")
	}
	if !strings.Contains(light, "38;2;107;7") {
		t.Fatal("light variant lacks outline colour")
	}
	if strings.Join(renderMascotVariant(termenv.Ascii, true, false), "") != strings.Join(mascotMono, "") {
		t.Fatal("mono must not depend on light")
	}
}

func TestStylesPickMascotByLight(t *testing.T) {
	d := newStylesFor(true, termenv.TrueColor, false)
	l := newStylesFor(true, termenv.TrueColor, true)
	if strings.Join(d.mascot, "") == strings.Join(l.mascot, "") || strings.Join(d.mascotCompact, "") == strings.Join(l.mascotCompact, "") {
		t.Fatal("styles ignore light flag")
	}
}

func TestWelcomePicksMascot(t *testing.T) {
	m := newTestModel(t, 100, 34, false)
	full, compact := m.st.mascot, m.st.mascotCompact
	cases := []struct {
		cw, ch int
		want   []string
		name   string
	}{
		{98, 30, full, "full"},
		{78, 15, compact, "compact"},
		{58, 11, compact, "compact short"},
		{58, 9, nil, "none short"},
		{12, 30, nil, "none narrow"},
		{13, 30, compact, "compact min width"},
		{25, 30, compact, "compact narrower than full"},
	}
	for _, c := range cases {
		got := m.welcomeMascot(c.cw, c.ch, 2)
		if len(got) != len(c.want) || (len(got) > 0 && got[0] != c.want[0]) {
			t.Errorf("%s: %dx%d picked %d rows", c.name, c.cw, c.ch, len(got))
		}
		out := strings.Join(m.welcome(c.cw, c.ch), "\n")
		if !strings.Contains(ansi.Strip(out), "Muse is ready.") && c.cw >= 13 {
			t.Errorf("%s: welcome lost text", c.name)
		}
	}
}

func TestWelcomeBySize(t *testing.T) {
	for _, c := range []struct {
		w, h int
		want string
	}{{100, 34, "full"}, {80, 24, "full"}, {60, 18, "compact"}, {60, 14, "none"}, {10, 14, "none"}} {
		m := newTestModel(t, c.w, c.h, false)
		l := m.layout()
		art := m.welcomeMascot(l.cw, l.convH, 2)
		got := "none"
		switch len(art) {
		case mascotHeight / 2:
			got = "full"
		case mascotCompactRows:
			got = "compact"
		}
		if got != c.want {
			t.Errorf("%dx%d (pane %dx%d) = %s, want %s", c.w, c.h, l.cw, l.convH, got, c.want)
		}
	}
}
