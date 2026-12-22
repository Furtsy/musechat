package cli

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestChatListTitleCutsRunesAndDropsControls(t *testing.T) {
	long := strings.Repeat("ş", maxChatTitleLen+10)
	got := chatListTitle(long)
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) != maxChatTitleLen {
		t.Fatalf("title = %q (%d runes)", got, utf8.RuneCountInString(got))
	}
	if got := chatListTitle("a\n b\x1b[31m\t c"); got != "a b[31m c" {
		t.Fatalf("title = %q", got)
	}
}
