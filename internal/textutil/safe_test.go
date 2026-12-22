package textutil

import "testing"

func TestSafe(t *testing.T) {
	input := "hello\x1b]52;c;ZXZpbA==\x07\n\tworld\x00\u202e\u2066ok"
	want := "hello]52;c;ZXZpbA==\n\tworldok"
	if got := Safe(input); got != want {
		t.Fatalf("Safe() = %q, want %q", got, want)
	}
}

func TestSafeKeepsUnicode(t *testing.T) {
	input := "Merhaba dünya ✓ 👋"
	if got := Safe(input); got != input {
		t.Fatalf("Safe() changed ordinary Unicode: %q", got)
	}
}

func TestSafeCleanInputDoesNotAllocate(t *testing.T) {
	input := "plain text\twith\nlayout é ✓"
	if allocs := testing.AllocsPerRun(100, func() { _ = Safe(input) }); allocs != 0 {
		t.Fatalf("Safe allocated %v times on clean input", allocs)
	}
}

func TestSafeReplacesInvalidUTF8(t *testing.T) {
	if got, want := Safe("a\xffb"), "a�b"; got != want {
		t.Fatalf("Safe() = %q, want %q", got, want)
	}
}

func TestSafeDropsCarriageReturn(t *testing.T) {
	if got := Safe("fake\rreal\r\nnext"); got != "fakereal\nnext" {
		t.Fatalf("got %q", got)
	}
}
