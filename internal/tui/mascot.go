package tui

import (
	"fmt"
	"strings"

	"github.com/muesli/termenv"
)

const (
	mascotWidth  = 26
	mascotHeight = 24

	// The mark is the pixel-art face from the README hero image, squashed from
	// 28 to 24 rows because terminal cells are taller than half a cell is wide.
	eyeHex = "#0b0b12"
)

var (
	mascotMono        = renderMascot(termenv.Ascii)
	mascotCompactMono = renderMascotVariant(termenv.Ascii, false, true)
)

// Compact mark size: the full sprite downsampled 2x.
const (
	mascotCompactWidth = mascotWidth / 2
	mascotCompactRows  = mascotHeight / 4
)

// pixel is a mark cell: its hex colour, or "" for an empty cell.
type pixel string

// mascotPalette maps the letters in mascotArt to colours; "." is empty.
var mascotPalette = map[byte]pixel{
	'a': "#5a6178", // headphones
	'b': "#e8cfa4", // fur
	'c': "#fbdcb9", // face
	'd': "#f0a79f", // cheeks
	'e': "#caa77a", // fur shadow
	'K': eyeHex,    // eyes and mouth
}

// mascotPaletteLight is the variant for light terminal backgrounds: deeper fur
// and face tones, plus 'o', a darker outline drawn over the fur cells that
// touch the background so the head keeps its silhouette on white.
var mascotPaletteLight = map[byte]pixel{
	'a': "#3f4660",
	'b': "#c9965a",
	'c': "#efc596",
	'd': "#e0807a",
	'e': "#a67a42",
	'o': "#6b4a22",
	'K': eyeHex,
}

var mascotArt = [mascotHeight]string{
	".........aaaaaaaa.........",
	".......aaaa....aaaa.......",
	"......aa..........aa......",
	".....aa...bbbbbb...aa.....",
	"....a...bbbbbbbbbb...a....",
	"...aa..bbbbbbbbbbbb..aa...",
	"..aa..bbbbbbbbbbbbbb..aa..",
	"..a..bbbbbccccccbbbbb..a..",
	"..a.bbbbccccccccccbbbb.a..",
	".aa.bbbccccccccccccbbb.aa.",
	"aaabbbccccccccccccccbbbaaa",
	"aaabbbcccKccccccKcccbbbaaa",
	"aaabbbcccKccccccKcccbbbaaa",
	"aaabbbcddccccccccddcbbbaaa",
	"aaabbbbccccKccKccccbbbeaaa",
	"aaabbbbbccccKKccccbbbbeaaa",
	"...bbbbbbbccccccbbbbbbe...",
	"...bbbbbbbbbbbbbbbbbbbe...",
	"....ebbbbbbbbbbbbbbbbe....",
	".....ebbbbbbbbbbbbbbe.....",
	"......ebbbbbbbbbbbbe......",
	".......ebbbbbbbbbbe.......",
	"........eebbbbbbee........",
	"..........eeeeee..........",
}

// mascotLetters returns the sprite as letters. With outline, fur cells that
// touch an empty cell become 'o'. With compact, the sprite is first
// downsampled 2x (eyes win a block, otherwise the commonest letter).
func mascotLetters(compact, outline bool) [][]byte {
	g := make([][]byte, mascotHeight)
	for y, row := range mascotArt {
		g[y] = []byte(row)
	}
	if compact {
		g = downsample(g)
	}
	if outline {
		g = outlined(g)
	}
	return g
}

func downsample(g [][]byte) [][]byte {
	out := make([][]byte, len(g)/2)
	for y := range out {
		out[y] = make([]byte, len(g[0])/2)
		for x := range out[y] {
			counts := map[byte]int{}
			for _, c := range []byte{g[2*y][2*x], g[2*y][2*x+1], g[2*y+1][2*x], g[2*y+1][2*x+1]} {
				counts[c]++
			}
			best := byte('.')
			switch {
			case counts['K'] > 0:
				best = 'K'
			default:
				// Fixed order keeps ties deterministic.
				n := 0
				for _, c := range []byte{'a', 'b', 'c', 'd', 'e'} {
					if counts[c] > n {
						best, n = c, counts[c]
					}
				}
			}
			out[y][x] = best
		}
	}
	return out
}

func outlined(g [][]byte) [][]byte {
	empty := func(y, x int) bool {
		return y < 0 || x < 0 || y >= len(g) || x >= len(g[0]) || g[y][x] == '.'
	}
	out := make([][]byte, len(g))
	for y := range g {
		out[y] = append([]byte(nil), g[y]...)
		for x, c := range g[y] {
			if (c == 'b' || c == 'e') && (empty(y-1, x) || empty(y+1, x) || empty(y, x-1) || empty(y, x+1)) {
				out[y][x] = 'o'
			}
		}
	}
	return out
}

// monoHalf draws one text cell without colour. Eye and mouth pixels stay
// empty so the face survives; every other pixel is solid.
func monoHalf(top, bottom pixel) string {
	t := top != "" && top != eyeHex
	u := bottom != "" && bottom != eyeHex
	switch {
	case t && u:
		return "█"
	case t:
		return "▀"
	case u:
		return "▄"
	}
	return " "
}

// renderMascot draws the full mark for dark backgrounds.
func renderMascot(profile termenv.Profile) []string {
	return renderMascotVariant(profile, false, false)
}

// renderMascotVariant draws the mark with half-block glyphs. Colours go through
// the profile, so a 256-colour terminal gets palette indexes; Ascii draws the
// mono glyphs. light picks the light-background palette and outline; compact
// draws the 2x downsampled face (6 rows).
func renderMascotVariant(profile termenv.Profile, light, compact bool) []string {
	color := profile != termenv.Ascii
	palette := mascotPalette
	if light {
		palette = mascotPaletteLight
	}
	sgr := func(p pixel, background bool) string {
		return profile.Color(string(p)).Sequence(background)
	}
	letters := mascotLetters(compact, light)
	grid := make([][]pixel, len(letters))
	for y, row := range letters {
		grid[y] = make([]pixel, len(row))
		for x, c := range row {
			grid[y][x] = palette[c]
		}
	}
	var lines []string
	for y := 0; y < len(grid); y += 2 {
		var b strings.Builder
		for x := range grid[y] {
			top := grid[y][x]
			var bottom pixel
			if y+1 < len(grid) {
				bottom = grid[y+1][x]
			}
			switch {
			case top == "" && bottom == "":
				b.WriteString(" ")
			case !color:
				b.WriteString(monoHalf(top, bottom))
			case bottom == "":
				fmt.Fprintf(&b, "\x1b[%sm▀\x1b[0m", sgr(top, false))
			case top == "":
				fmt.Fprintf(&b, "\x1b[%sm▄\x1b[0m", sgr(bottom, false))
			case top == bottom:
				fmt.Fprintf(&b, "\x1b[%sm█\x1b[0m", sgr(top, false))
			default:
				fmt.Fprintf(&b, "\x1b[%s;%sm▀\x1b[0m", sgr(top, false), sgr(bottom, true))
			}
		}
		lines = append(lines, b.String())
	}
	return lines
}
