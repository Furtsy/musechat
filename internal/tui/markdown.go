package tui

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// glyph is one rune with its display width and markdown style flags.
type glyph struct {
	r rune
	w uint8 // display width, 0..2
	f uint8
}

// prefix is an already styled lead-in (bullet, quote bar) and its width.
type prefix struct {
	s string
	w int
}

var listItem = regexp.MustCompile(`^( *)([-*+]|\d{1,9}[.)])\s+(.*)$`)

const minMarkdownWidth = 8

// runeWidth is ansi.StringWidth(string(r)) with a fast path for printable
// ASCII, which is nearly all of the text.
func runeWidth(r rune) int {
	if r >= 0x20 && r < 0x7f {
		return 1
	}
	return ansi.StringWidth(string(r))
}

// strWidth is ansi.StringWidth with a fast path for printable ASCII.
func strWidth(s string) int {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c >= 0x7f {
			return ansi.StringWidth(s)
		}
	}
	return len(s)
}

func mk(r rune, f uint8) glyph {
	return glyph{r: r, w: uint8(runeWidth(r)), f: f}
}

func appendText(out []glyph, text []rune, f uint8) []glyph {
	for _, r := range text {
		out = append(out, mk(r, f))
	}
	return out
}

func isMdPunct(r rune) bool { return strings.ContainsRune("\\`*_[]()#>-+!.~|", r) }

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// findClose returns the index of the closing run of n marker runes, or -1.
// Markers glued to a space on the inside, or to a word on the outside for
// underscores, do not close, so snake_case and 2 * 3 stay literal.
func findClose(s []rune, start int, marker rune, n int) int {
	for j := start; j+n <= len(s); j++ {
		if s[j] != marker {
			continue
		}
		run := 0
		for j+run < len(s) && s[j+run] == marker {
			run++
		}
		if run == n && j > start && s[j-1] != ' ' && closesCleanly(s, j+n, marker) {
			return j
		}
		j += run - 1
	}
	return -1
}

func closesCleanly(s []rune, after int, marker rune) bool {
	return marker != '_' || after >= len(s) || !isWordRune(s[after])
}

func opensCleanly(s []rune, i int, marker rune) bool {
	if i+1 >= len(s) || s[i+1] == ' ' {
		return false
	}
	return marker != '_' || i == 0 || !isWordRune(s[i-1])
}

// parseInline turns one line of markdown into styled glyphs. Unterminated
// markers are kept as literal text.
func parseInline(s []rune, f uint8, out []glyph) []glyph {
	if out == nil {
		out = make([]glyph, 0, len(s))
	}
	for i := 0; i < len(s); {
		switch s[i] {
		case '\\', '`', '*', '_', '[', 'h':
		default:
			out = append(out, mk(s[i], f))
			i++
			continue
		}
		next, ok := inlineSpan(s, i, f, &out)
		if ok {
			i = next
			continue
		}
		out = append(out, mk(s[i], f))
		i++
	}
	return out
}

// inlineSpan tries to consume a styled span that starts at s[i].
func inlineSpan(s []rune, i int, f uint8, out *[]glyph) (int, bool) {
	c := s[i]
	switch {
	case c == '\\' && i+1 < len(s) && isMdPunct(s[i+1]):
		*out = append(*out, mk(s[i+1], f))
		return i + 2, true
	case c == '`':
		if n := slices.Index(s[i+1:], '`'); n > 0 {
			*out = appendText(*out, s[i+1:i+1+n], f|fCode)
			return i + n + 2, true
		}
	case (c == '*' || c == '_') && opensCleanly(s, i, c):
		return emphasis(s, i, f, out)
	case c == '[':
		return link(s, i, f, out)
	case c == 'h' && (hasRunePrefix(s[i:], "http://") || hasRunePrefix(s[i:], "https://")):
		return bareURL(s, i, f, out)
	}
	return 0, false
}

func emphasis(s []rune, i int, f uint8, out *[]glyph) (int, bool) {
	c := s[i]
	if i+2 < len(s) && s[i+1] == c {
		if j := findClose(s, i+2, c, 2); j > 0 {
			*out = parseInline(s[i+2:j], f|fBold, *out)
			return j + 2, true
		}
		return 0, false
	}
	if j := findClose(s, i+1, c, 1); j > 0 {
		*out = parseInline(s[i+1:j], f|fItalic, *out)
		return j + 1, true
	}
	return 0, false
}

func link(s []rune, i int, f uint8, out *[]glyph) (int, bool) {
	n := slices.Index(s[i+1:], ']')
	if n <= 0 {
		return 0, false
	}
	end := i + 1 + n
	if end+1 >= len(s) || s[end+1] != '(' {
		return 0, false
	}
	n = slices.Index(s[end+2:], ')')
	if n < 0 {
		return 0, false
	}
	rparen := end + 2 + n
	label, url := s[i+1:end], string(s[end+2:rparen])
	*out = parseInline(label, f|fLink, *out)
	if url != "" && url != string(label) {
		*out = appendText(*out, []rune(" ("+url+")"), f|fDim)
	}
	return rparen + 1, true
}

func bareURL(s []rune, i int, f uint8, out *[]glyph) (int, bool) {
	j := i
	for j < len(s) && s[j] != ' ' {
		j++
	}
	for j > i && strings.ContainsRune(".,;:!?)]}'\"", s[j-1]) {
		j--
	}
	*out = appendText(*out, s[i:j], f|fLink)
	return j, true
}

func hasRunePrefix(s []rune, p string) bool {
	return len(s) >= len(p) && string(s[:len(p)]) == p
}

// renderGlyphs groups glyphs by style and renders them.
func renderGlyphs(gs []glyph, st *styles) string {
	var b strings.Builder
	b.Grow(len(gs) + 16)
	var run []rune
	for i := 0; i < len(gs); {
		j := i
		f := gs[i].f
		run = run[:0]
		for j < len(gs) && gs[j].f == f {
			run = append(run, gs[j].r)
			j++
		}
		st.writeInline(&b, f, run)
		i = j
	}
	return b.String()
}

// wrapGlyphs word-wraps gs to width cells, breaking between wide (CJK)
// characters and hard-splitting words longer than a line. Lines after the
// first use the rest prefix.
func wrapGlyphs(gs []glyph, width int, first, rest prefix, st *styles) []string {
	lines := breakLines(gs, width, first.w, rest.w)
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		lead := rest.s
		if i == 0 {
			lead = first.s
		}
		out = append(out, lead+renderGlyphs(line, st))
	}
	return out
}

// breakLines is the wrapping core: it splits gs into lines that fit width
// once the first or rest lead-in widths are reserved.
func breakLines(gs []glyph, width, firstW, restW int) [][]glyph {
	w := &wrapper{width: width, firstW: firstW, restW: restW, store: make([]glyph, 0, len(gs)),
		cur: make([]glyph, 0, min(len(gs), max(width, 1))), word: make([]glyph, 0, min(len(gs), 32))}
	for _, g := range gs {
		w.add(g)
	}
	w.flush()
	if len(w.cur) > 0 || len(w.lines) == 0 {
		w.emit(w.cur)
	}
	return w.lines
}

type wrapper struct {
	width, firstW, restW int
	lines                [][]glyph
	store                []glyph // backing for emitted lines
	cur, word            []glyph
	curW, wordW          int
}

func (w *wrapper) avail() int {
	lead := w.restW
	if len(w.lines) == 0 {
		lead = w.firstW
	}
	return max(w.width-lead, 1)
}

func (w *wrapper) emit(line []glyph) {
	for len(line) > 0 && line[len(line)-1].r == ' ' {
		line = line[:len(line)-1]
	}
	at := len(w.store)
	w.store = append(w.store, line...)
	w.lines = append(w.lines, w.store[at:len(w.store):len(w.store)])
}

func (w *wrapper) add(g glyph) {
	switch {
	case g.r == ' ':
		w.flush()
		if w.curW > 0 && w.curW+1 <= w.avail() {
			w.cur, w.curW = append(w.cur, g), w.curW+1
		}
	case g.w == 0 && len(w.word) == 0 && len(w.cur) > 0:
		w.cur = append(w.cur, g)
	default:
		w.word, w.wordW = append(w.word, g), w.wordW+int(g.w)
		if g.w >= 2 {
			w.flush() // a wide character is a break opportunity
		}
	}
}

// flush moves the pending word onto the current line, starting a new line
// when it does not fit and hard-splitting words longer than a line.
func (w *wrapper) flush() {
	if len(w.word) == 0 {
		return
	}
	if w.curW+w.wordW > w.avail() && len(w.cur) > 0 {
		w.emit(w.cur)
		w.cur, w.curW = w.cur[:0], 0
	}
	for w.wordW > w.avail() {
		cut, cw := 0, 0
		for cut < len(w.word) && cw+int(w.word[cut].w) <= w.avail() {
			cw += int(w.word[cut].w)
			cut++
		}
		if cut == 0 {
			cut, cw = 1, int(w.word[0].w)
		}
		w.emit(w.word[:cut])
		w.word, w.wordW = w.word[cut:], w.wordW-cw
	}
	w.cur, w.curW = append(w.cur, w.word...), w.curW+w.wordW
	w.word, w.wordW = w.word[:0], 0
}

// wrapPlain wraps unstyled text, keeping explicit line breaks.
func wrapPlain(text string, width int) []string {
	var out []string
	for _, src := range strings.Split(text, "\n") {
		lines := breakLines(appendText(nil, []rune(strings.TrimRight(src, " ")), 0), width, 0, 0)
		for _, line := range lines {
			runes := make([]rune, len(line))
			for i, g := range line {
				runes[i] = g.r
			}
			out = append(out, string(runes))
		}
	}
	return out
}

// mdBlocks accumulates rendered blocks and the state between them.
type mdBlocks struct {
	lines  []string
	i      int
	width  int
	st     *styles
	out    []string
	blank  bool
	levels []int // list nesting stack, as indents
}

// add appends a block, separated from the previous one by a blank line when
// the source had one.
func (b *mdBlocks) add(block ...string) {
	if b.blank && len(b.out) > 0 {
		b.out = append(b.out, "")
	}
	b.blank = false
	b.out = append(b.out, block...)
}

func (b *mdBlocks) paragraph(text string, flags uint8) []string {
	return wrapGlyphs(parseInline([]rune(text), flags, nil), b.width, prefix{}, prefix{}, b.st)
}

// renderMarkdown renders a small markdown subset to styled lines no wider
// than width: headings, lists, quotes, fenced code, rules and inline marks.
func renderMarkdown(src string, width int, st *styles) []string {
	src = strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\t", "    ")
	b := &mdBlocks{lines: strings.Split(src, "\n"), width: max(width, minMarkdownWidth), st: st}
	for b.i < len(b.lines) {
		b.next()
	}
	return b.out
}

// next consumes one block starting at the current line.
func (b *mdBlocks) next() {
	line := b.lines[b.i]
	trim := strings.TrimSpace(line)
	switch {
	case trim == "":
		b.blank = true
		b.i++
	case isFence(trim):
		b.code(trim)
	case isHeading(trim):
		b.blank = b.blank || len(b.out) > 0
		b.add(b.paragraph(strings.TrimSpace(strings.TrimLeft(trim, "#")), fHead)...)
		b.levels = nil
		b.i++
	case isRule(trim):
		b.add(b.st.renderFast(&b.st.fastRule, b.st.rule, strings.Repeat("─", b.width)))
		b.levels = nil
		b.i++
	case strings.HasPrefix(trim, ">"):
		b.quote()
	default:
		b.listOrParagraph(line, trim)
	}
}

func (b *mdBlocks) code(fence string) {
	lang := strings.TrimSpace(strings.TrimLeft(fence, "`~"))
	var code []string
	b.i++
	for b.i < len(b.lines) && !isFence(b.lines[b.i]) {
		code = append(code, b.lines[b.i])
		b.i++
	}
	b.i++ // closing fence, or past the end when unterminated
	b.blank = true
	b.add(renderCode(lang, code, b.width, b.st)...)
	b.blank = true
	b.levels = nil
}

func (b *mdBlocks) quote() {
	var quote []string
	for b.i < len(b.lines) && strings.HasPrefix(strings.TrimSpace(b.lines[b.i]), ">") {
		quote = append(quote, strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(b.lines[b.i]), "> ")))
		b.i++
	}
	b.add(renderQuote(quote, b.width, b.st)...)
	b.levels = nil
}

func (b *mdBlocks) listOrParagraph(line, trim string) {
	if m := listItem.FindStringSubmatch(line); m != nil {
		block, used, levels := renderItem(b.lines[b.i:], m, b.levels, b.width, b.st)
		b.levels = levels
		b.add(block...)
		b.i += used
		return
	}
	b.levels = nil
	b.add(b.paragraph(trim, 0)...)
	b.i++
}

func isFence(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")
}

func isHeading(t string) bool {
	n := len(t) - len(strings.TrimLeft(t, "#"))
	return n >= 1 && n <= 6 && len(t) > n && t[n] == ' '
}

func isRule(t string) bool {
	if len(t) < 3 {
		return false
	}
	for _, c := range []string{"-", "*", "_"} {
		if strings.Trim(t, c+" ") == "" && strings.Count(t, c) >= 3 {
			return true
		}
	}
	return false
}

func renderQuote(lines []string, width int, st *styles) []string {
	bar := prefix{s: st.renderFast(&st.fastFaint, st.faint, "▎ "), w: 2}
	var out []string
	for _, line := range lines {
		out = append(out, wrapGlyphs(parseInline([]rune(line), fQuote, nil), width, bar, bar, st)...)
	}
	return out
}

// renderItem renders the list item at lines[0] plus its indented
// continuation lines. It returns the block, how many source lines it used and
// the updated nesting stack.
func renderItem(lines []string, m []string, levels []int, width int, st *styles) ([]string, int, []int) {
	indent := len(m[1])
	for len(levels) > 0 && levels[len(levels)-1] > indent {
		levels = levels[:len(levels)-1]
	}
	if len(levels) == 0 || levels[len(levels)-1] < indent {
		levels = append(levels, indent)
	}
	depth := len(levels) - 1
	marker := m[2]
	switch marker {
	case "-", "*", "+":
		marker = []string{"•", "◦", "▪"}[min(depth, 2)]
	default:
		marker = strings.TrimSpace(marker)
	}
	pad := strings.Repeat(" ", depth*2)
	first := prefix{s: pad + st.renderFast(&st.fastBullet, st.bullet, marker) + " ", w: depth*2 + strWidth(marker) + 1}
	rest := prefix{s: strings.Repeat(" ", first.w), w: first.w}
	block := wrapGlyphs(parseInline([]rune(strings.TrimSpace(m[3])), 0, nil), width, first, rest, st)
	used := 1
	for used < len(lines) {
		next := lines[used]
		lead := len(next) - len(strings.TrimLeft(next, " "))
		if strings.TrimSpace(next) == "" || lead <= indent || listItem.MatchString(next) || isFence(next) {
			break
		}
		block = append(block, wrapGlyphs(parseInline([]rune(strings.TrimSpace(next)), 0, nil), width, rest, rest, st)...)
		used++
	}
	return block, used, levels
}

// renderCode draws a fenced block as a shaded box with a left bar.
func renderCode(lang string, code []string, width int, st *styles) []string {
	longest := 0
	for _, line := range code {
		longest = max(longest, strWidth(line))
	}
	total := min(max(longest+3, 12), width)
	textW := max(total-3, 1)
	var rows []string
	if lang != "" {
		rows = append(rows, ansi.Truncate(lang, textW, "…"))
	}
	for _, line := range code {
		rows = append(rows, hardSplit(line, textW)...)
	}
	out := make([]string, 0, len(rows))
	for i, row := range rows {
		style, fast := st.codeFill, &st.fastFill
		if lang != "" && i == 0 {
			style, fast = st.codeLang, &st.fastLang
		}
		pad := strings.Repeat(" ", max(total-2-strWidth(row), 0))
		out = append(out, st.renderFast(&st.fastBar, st.codeBar, "▎")+st.renderFast(fast, style, " "+row+pad))
	}
	return out
}

// hardSplit cuts line into pieces of at most width cells.
func hardSplit(line string, width int) []string {
	width = max(width, 1)
	if strWidth(line) <= width {
		return []string{line}
	}
	var out []string
	var cur strings.Builder
	w := 0
	for _, r := range line {
		rw := runeWidth(r)
		if w+rw > width && w > 0 {
			out = append(out, cur.String())
			cur.Reset()
			w = 0
		}
		cur.WriteRune(r)
		w += rw
	}
	return append(out, cur.String())
}
