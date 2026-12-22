package agent

import (
	"math/rand"
	"strings"
	"testing"
)

func TestUnifiedDiff(t *testing.T) {
	old := "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\nk\nl\n"
	new := "a\nB\nc\nd\ne\nf\ng\nh\ni\nj\nk\nl\nm\n"
	d := UnifiedDiff("x.txt", old, new)
	for _, want := range []string{"--- a/x.txt", "+++ b/x.txt", "-b\n", "+B\n", "+m\n", "@@ -1,5 +1,5 @@"} {
		if !strings.Contains(d, want) {
			t.Errorf("diff lacks %q:\n%s", want, d)
		}
	}
	if strings.Count(d, "@@ -") != 2 {
		t.Errorf("distant changes should make two hunks:\n%s", d)
	}
	if !strings.Contains(UnifiedDiff("n", "", "hello\n"), "+hello") || !strings.Contains(UnifiedDiff("n", "bye\n", ""), "-bye") {
		t.Error("create and delete diffs")
	}
	if got := UnifiedDiff("same", "x\n", "x\n"); strings.Contains(got, "@@") {
		t.Errorf("identical files have no hunks: %s", got)
	}
}

func TestDiffRandomRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 200; i++ {
		a, b := randLines(rng), randLines(rng)
		ops := lineOps(a, b)
		var gotA, gotB []string
		for _, op := range ops {
			if op.kind != '+' {
				gotA = append(gotA, op.text)
			}
			if op.kind != '-' {
				gotB = append(gotB, op.text)
			}
		}
		if strings.Join(gotA, "\n") != strings.Join(a, "\n") || strings.Join(gotB, "\n") != strings.Join(b, "\n") {
			t.Fatalf("ops do not reproduce inputs for %v -> %v", a, b)
		}
		_ = UnifiedDiff("f", strings.Join(a, "\n"), strings.Join(b, "\n"))
	}
}

func randLines(rng *rand.Rand) []string {
	n := rng.Intn(12)
	out := make([]string, n)
	for i := range out {
		out[i] = string(rune('a' + rng.Intn(4)))
	}
	return out
}

func TestDiffHugeFallsBack(t *testing.T) {
	a := strings.Repeat("x\n", 3000)
	b := strings.Repeat("y\n", 3000)
	if d := UnifiedDiff("big", a, b); !strings.Contains(d, "-x") || !strings.Contains(d, "+y") {
		t.Error("large diff should fall back to replace-all")
	}
}

func TestColorDiff(t *testing.T) {
	paint := func(color, text string) string { return "<" + color + ">" + text + "</>" }
	out := ColorDiff("--- a/x\n+++ b/x\n@@ -1 +1 @@\n-old\n+new\n ctx\n", paint)
	for _, want := range []string{"<red>-old</>", "<green>+new</>", "<cyan>@@ -1 +1 @@</>", "<bold>--- a/x</>", " ctx\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
}

func TestDiffNoNewlineAtEndOfFile(t *testing.T) {
	d := UnifiedDiff("f", "a\n", "a")
	if !strings.Contains(d, "@@") || !strings.Contains(d, `\ No newline at end of file`) {
		t.Fatalf("newline-only change not shown:\n%s", d)
	}
	d = UnifiedDiff("f", "a", "a\n")
	if !strings.Contains(d, "-a\n\\ No newline at end of file\n+a\n") {
		t.Fatalf("diff:\n%s", d)
	}
}

func TestDiffShowsCarriageReturns(t *testing.T) {
	d := UnifiedDiff("f", "a\r\nb\r\n", "a\nb\n")
	if !strings.Contains(d, "-a<CR>") || !strings.Contains(d, "+a\n") || strings.Contains(d, "\r") {
		t.Fatalf("CRLF to LF must be visible:\n%q", d)
	}
}

func TestDiffEmptyFileRanges(t *testing.T) {
	if d := UnifiedDiff("f", "", "x\ny\n"); !strings.Contains(d, "@@ -0,0 +1,2 @@") {
		t.Fatalf("new file header:\n%s", d)
	}
	if d := UnifiedDiff("f", "x\ny\n", ""); !strings.Contains(d, "@@ -1,2 +0,0 @@") {
		t.Fatalf("emptied file header:\n%s", d)
	}
}

func TestDiffNeverSilentWhenContentDiffers(t *testing.T) {
	for _, c := range [][2]string{{"a", "a\n"}, {"a\r\n", "a\n"}, {"\n", ""}} {
		d := UnifiedDiff("f", c[0], c[1])
		if !strings.Contains(d, "@@") && !strings.Contains(d, "differ") {
			t.Errorf("%q -> %q shown as identical:\n%s", c[0], c[1], d)
		}
	}
}

func TestDiffHugeInputsDoNotOverflow(t *testing.T) {
	a := strings.Repeat("a\n", 5000)
	b := strings.Repeat("b\n", 5000)
	if d := UnifiedDiff("f", a, b); !strings.Contains(d, "-a") || !strings.Contains(d, "+b") {
		t.Fatal("fallback diff missing")
	}
}
