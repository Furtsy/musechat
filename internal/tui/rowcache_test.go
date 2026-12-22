package tui

import (
	"slices"
	"testing"
)

// The row cache must never change what buildConv returns.
func TestBuildConvCacheMatchesFresh(t *testing.T) {
	m := benchConvModel(100, 30)
	m.stream = len(m.msgs) - 2
	cw := m.layout().cw
	fresh := func() []string {
		m.conv.cache = nil
		return m.buildConv(cw)
	}
	warm := m.buildConv(cw)
	if !slices.Equal(warm, fresh()) {
		t.Fatal("cached rows differ from fresh render")
	}
	m.buildConv(cw)
	m.msgs[m.stream].Text += "\n\n- grown **reply**"
	if !slices.Equal(m.buildConv(cw), fresh()) {
		t.Fatal("rows stale after streamed text changed")
	}
	m.buildConv(cw)
	if !slices.Equal(m.buildConv(cw-7), func() []string { m.conv.cache = nil; return m.buildConv(cw - 7) }()) {
		t.Fatal("rows stale after width change")
	}
	m.stream = -1
	cached := m.buildConv(cw - 7)
	if !slices.Equal(cached, fresh2(m, cw-7)) {
		t.Fatal("rows stale after streaming ended")
	}
	m.msgs = m.msgs[:3]
	if !slices.Equal(m.buildConv(cw), fresh2(m, cw)) {
		t.Fatal("rows stale after messages dropped")
	}
}

func fresh2(m *Model, cw int) []string {
	m.conv.cache = nil
	return m.buildConv(cw)
}
