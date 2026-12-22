package cli

import (
	"sort"
	"strings"
)

// suggestCommand returns the known command closest to a mistyped name, or ""
// when nothing is close enough to be a plausible typo. Short names allow one
// edit, longer ones two, so "chta" finds "chat" but "x" finds nothing.
func suggestCommand(name string) string {
	name = strings.ToLower(name)
	if name == "" {
		return ""
	}
	names := make([]string, 0, len(commandTable()))
	for known := range commandTable() {
		names = append(names, known)
	}
	sort.Strings(names) // ties resolve the same way on every run
	limit := 1
	if len([]rune(name)) > 4 {
		limit = 2
	}
	best, bestDistance := "", limit+1
	for _, known := range names {
		if d := editDistance(name, known); d < bestDistance {
			best, bestDistance = known, d
		}
	}
	return best
}

// editDistance is the Damerau-Levenshtein distance (optimal string alignment)
// between a and b, so a swapped pair of letters counts as one edit.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev2 := make([]int, len(rb)+1)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				cur[j] = min(cur[j], prev2[j-2]+1)
			}
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[len(rb)]
}
