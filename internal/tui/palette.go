package tui

import (
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// Accent colours. The Light variants keep text readable on a white background.
const (
	accentHex      = "#4b93ff"
	accentLightHex = "#0b5fd6"
	deepHex        = "#0064d4"
	chipTextHex    = "#241f1a"
	mutedHex       = "#7f8b99"
	mutedLightHex  = "#586373"
)

// Surface and semantic colours as light/dark pairs: a style picks the half that
// matches the terminal background (see Options.Light).
var (
	colText    = lipgloss.AdaptiveColor{Light: "#1f2733", Dark: "#d7dde8"}
	colFaint   = lipgloss.AdaptiveColor{Light: "#6b7585", Dark: "#566174"}
	colBorder  = lipgloss.AdaptiveColor{Light: "#b9c2d0", Dark: "#2b3445"}
	colSurface = lipgloss.AdaptiveColor{Light: "#eef1f6", Dark: "#161c27"}
	colSelect  = lipgloss.AdaptiveColor{Light: "#dbe6f8", Dark: "#1b2638"}
	colChip    = lipgloss.AdaptiveColor{Light: "#dfe5ee", Dark: "#232d3f"}
	colLink    = lipgloss.AdaptiveColor{Light: "#0b5cc5", Dark: "#6cb2ff"}
	colCode    = lipgloss.AdaptiveColor{Light: "#8a5200", Dark: "#f0c987"}
	colQuote   = lipgloss.AdaptiveColor{Light: "#4f5a6b", Dark: "#9aa6b8"}
	colGood    = lipgloss.AdaptiveColor{Light: "#12784a", Dark: "#4cc38a"}
	colWarn    = lipgloss.AdaptiveColor{Light: "#8a5a00", Dark: "#e0b04a"}
	colDanger  = lipgloss.AdaptiveColor{Light: "#b3261e", Dark: "#ef6a6a"}
	colMuted   = lipgloss.AdaptiveColor{Light: mutedLightHex, Dark: mutedHex}
	colAccent  = lipgloss.AdaptiveColor{Light: accentLightHex, Dark: accentHex}
)

// Colours that read the same on both backgrounds.
const (
	colUser     = "#1f5fd1" // white text on a blue chip
	colWarnChip = "#e0b04a" // dark text on an amber chip
)

// Markdown inline flags, combined into an index for styles.inline.
const (
	fBold uint8 = 1 << iota
	fItalic
	fCode
	fLink
	fHead
	fQuote
	fDim
	fCount = 1 << iota
)

// styles is the whole look of the app, built once from a colour profile so
// NO_COLOR and --no-color degrade to plain text with the same structure.
type styles struct {
	color  bool
	mascot []string
	// mascotCompact is the 6-row face for panes too short for mascot.
	mascotCompact []string

	text, dim, faint, bold           lipgloss.Style
	accent, accentBold, good, warn   lipgloss.Style
	danger                           lipgloss.Style
	brand, tabChip, demoChip         lipgloss.Style
	keyChip, keyLabel                lipgloss.Style
	border, borderFocus              lipgloss.Style
	rowTitle, rowCur, rowTime        lipgloss.Style
	selMark, selTitle, selTime, fill lipgloss.Style
	userChip, userTime               lipgloss.Style
	menuSel, menuItem, menuDesc      lipgloss.Style
	newChip                          lipgloss.Style
	codeBar, codeFill, codeLang      lipgloss.Style
	bullet, rule                     lipgloss.Style

	inline [fCount]lipgloss.Style
	fast   [fCount]inlineFast

	fastBullet, fastBar, fastFill, fastLang, fastRule, fastFaint inlineFast
}

// newStylesFor builds the styles for a colour profile and background. Colours
// are converted to the profile (24-bit, 256, 16 or none) by the renderer.
func newStylesFor(color bool, profile termenv.Profile, light bool) styles {
	if profile == termenv.Ascii {
		color = false
	}
	if !color {
		profile = termenv.Ascii
	}
	r := lipgloss.NewRenderer(io.Discard)
	r.SetColorProfile(profile)
	r.SetHasDarkBackground(!light)

	s := styles{color: color, mascot: mascotMono, mascotCompact: mascotCompactMono}
	if color {
		s.mascot = renderMascotVariant(profile, light, false)
		s.mascotCompact = renderMascotVariant(profile, light, true)
	}
	s.initText(r)
	s.initChrome(r)
	s.initContent(r)
	for i := range s.inline {
		s.inline[i] = s.inlineStyle(uint8(i))
		s.fast[i] = probeInline(s.inline[i])
	}
	s.fastBullet, s.fastBar = probeInline(s.bullet), probeInline(s.codeBar)
	s.fastFill, s.fastLang = probeInline(s.codeFill), probeInline(s.codeLang)
	s.fastRule, s.fastFaint = probeInline(s.rule), probeInline(s.faint)
	return s
}

func (s *styles) initText(r *lipgloss.Renderer) {
	fg := func(c lipgloss.TerminalColor) lipgloss.Style { return r.NewStyle().Foreground(c) }
	s.text = fg(colText)
	s.dim = fg(colMuted)
	s.faint = fg(colFaint)
	s.bold = s.text.Bold(true)
	s.accent = fg(colAccent)
	s.accentBold = s.accent.Bold(true)
	s.good = fg(colGood)
	s.warn = fg(colWarn)
	s.danger = fg(colDanger)
}

// initChrome styles the bars, borders, chat list and command menu.
func (s *styles) initChrome(r *lipgloss.Renderer) {
	white := lipgloss.Color("#ffffff")
	s.brand = s.accentBold
	s.tabChip = r.NewStyle().Foreground(white).Background(lipgloss.Color(deepHex)).Bold(true)
	s.demoChip = r.NewStyle().Foreground(lipgloss.Color(chipTextHex)).Background(lipgloss.Color(colWarnChip)).Bold(true)
	s.keyChip = r.NewStyle().Foreground(colText).Background(colChip).Bold(true)
	s.keyLabel = s.dim
	s.newChip = s.accentBold

	s.border = r.NewStyle().Foreground(colBorder)
	s.borderFocus = r.NewStyle().Foreground(colAccent)

	s.rowTitle = s.text
	s.rowCur = s.bold
	s.rowTime = s.faint
	s.selMark = s.accentBold.Background(colSelect)
	s.selTitle = s.bold.Background(colSelect)
	s.selTime = s.dim.Background(colSelect)
	s.fill = r.NewStyle().Background(colSelect)

	s.menuSel = s.accentBold.Background(colSelect)
	s.menuItem = s.text
	s.menuDesc = s.dim
}

// initContent styles the conversation: user chips and code blocks.
func (s *styles) initContent(r *lipgloss.Renderer) {
	s.userChip = r.NewStyle().Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color(colUser))
	s.userTime = s.faint

	s.codeBar = s.accent
	s.codeFill = r.NewStyle().Foreground(colText).Background(colSurface)
	s.codeLang = s.faint.Background(colSurface)
	s.bullet = s.accentBold
	s.rule = s.faint
}

// inlineStyle builds the style for one combination of markdown flags.
func (s *styles) inlineStyle(f uint8) lipgloss.Style {
	st := s.text
	if f&fHead != 0 {
		st = s.accentBold
	}
	if f&fBold != 0 {
		st = st.Bold(true)
	}
	if f&fItalic != 0 {
		st = st.Italic(true)
	}
	if f&fQuote != 0 {
		st = st.Foreground(colQuote).Italic(true)
	}
	if f&fDim != 0 {
		st = st.Foreground(colMuted)
	}
	if f&fLink != 0 {
		st = st.Foreground(colLink).Underline(true)
	}
	if f&fCode != 0 {
		st = st.Foreground(colCode).Background(colSurface)
	}
	return st
}

// inlineFast holds the escape sequences lipgloss wraps around text for one
// inline style, so hot loops can skip Style.Render. perRune styles (underline)
// wrap every rune on its own, with separate sequences for whitespace.
type inlineFast struct {
	ok            bool
	perRune       bool
	pre, post     string
	spPre, spPost string
}

// probeInline derives the wrapping sequences from a probe render and keeps
// them only when they reproduce Style.Render exactly for the probe strings.
func probeInline(st lipgloss.Style) inlineFast {
	split := func(rendered, mid string) (string, string, bool) {
		pre, post, ok := strings.Cut(rendered, mid)
		return pre, post, ok
	}
	var f inlineFast
	pre, post, ok := split(st.Render("a"), "a")
	if !ok {
		return f
	}
	f.pre, f.post = pre, post
	whole := "ab c\u00a0d\u3000e"
	if st.Render(whole) != pre+whole+post {
		// Per-rune styling: learn the whitespace sequences too.
		sPre, sPost, ok := split(st.Render(" "), " ")
		if !ok {
			return f
		}
		f.perRune, f.spPre, f.spPost = true, sPre, sPost
	}
	f.ok = true
	probe := []rune("a b\u00a0c\u3000d语 \u200b")
	var b strings.Builder
	f.write(&b, probe)
	if b.String() != st.Render(string(probe)) {
		return inlineFast{}
	}
	return f
}

func (f *inlineFast) write(b *strings.Builder, run []rune) {
	if !f.perRune {
		b.WriteString(f.pre)
		for _, r := range run {
			if r < utf8.RuneSelf {
				b.WriteByte(byte(r))
			} else {
				b.WriteRune(r)
			}
		}
		b.WriteString(f.post)
		return
	}
	for _, r := range run {
		if unicode.IsSpace(r) {
			b.WriteString(f.spPre)
			b.WriteRune(r)
			b.WriteString(f.spPost)
			continue
		}
		b.WriteString(f.pre)
		b.WriteRune(r)
		b.WriteString(f.post)
	}
}

// writeInline renders run in inline style f onto b, byte-identical to
// s.inline[f].Render(string(run)).
func (s *styles) writeInline(b *strings.Builder, f uint8, run []rune) {
	if h := &s.fast[f]; h.ok {
		h.write(b, run)
		return
	}
	b.WriteString(s.inline[f].Render(string(run)))
}

// renderFast is st.Render(text) through the probed sequences in h.
func (s *styles) renderFast(h *inlineFast, st lipgloss.Style, text string) string {
	if !h.ok || h.perRune {
		return st.Render(text)
	}
	return h.pre + text + h.post // keeps invalid UTF-8 bytes as Render does
}
