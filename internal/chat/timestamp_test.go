package chat

import (
	"testing"

	"github.com/Furtsy/musechat/internal/state"
)

func TestTimestamp(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
	}{
		{"", 0},
		{"garbage", 0},
		{"1700000000000000000", 1700000000000000000},
		{"2023-11-14T22:13:20Z", 1700000000000000000},
		{"2023-11-14T22:13:20.5Z", 1700000000500000000},
	} {
		if got := timestamp(tc.in); got != tc.want {
			t.Errorf("timestamp(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestMergeSessionListDropsUnsafeRemoteIDs(t *testing.T) {
	service := &Service{State: &state.State{}}
	got := service.mergeSessionList([]any{
		map[string]any{"session_id": "$(calc)", "title": "bad"},
		map[string]any{"id": "x\x1b]0;t\x07", "title": "bad"},
		map[string]any{"session_id": "good-1", "title": "ok"},
	})
	if len(got) != 1 || got[0].SessionID != "good-1" {
		t.Fatalf("sessions = %#v", got)
	}
}
