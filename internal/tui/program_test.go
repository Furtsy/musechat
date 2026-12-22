package tui

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"
)

// syncBuffer lets the test read the screen while the program writes to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestProgramRunsEndToEnd drives the real Bubble Tea loop with scripted
// input: type a message, wait for the streamed reply, quit with Ctrl+C.
func TestProgramRunsEndToEnd(t *testing.T) {
	backend := NewDemoBackend(fixedNow)
	backend.(*demoBackend).delay = time.Millisecond
	m := NewModel(Options{Backend: backend, Color: true, Profile: termenv.TrueColor, Demo: true})
	reader, writer := io.Pipe()
	var out syncBuffer
	program := tea.NewProgram(m, tea.WithInput(reader), tea.WithOutput(&out), tea.WithAltScreen(), tea.WithMouseCellMotion())
	done := make(chan error, 1)
	go func() {
		_, err := program.Run()
		done <- err
	}()
	go func() {
		program.Send(tea.WindowSizeMsg{Width: 100, Height: 30})
		time.Sleep(100 * time.Millisecond)
		_, _ = writer.Write([]byte("hi\r"))
		// Quit once the last words of the reply are on screen, however slow the
		// machine is; the short pause lets the stream's final message land.
		for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if strings.Contains(out.String(), "tomorrow morning") {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
		_, _ = writer.Write([]byte{0x03})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("program error: %v", err)
		}
	case <-time.After(10 * time.Second):
		program.Kill()
		t.Fatal("program did not exit")
	}
	if !strings.Contains(out.String(), "Happy to help") {
		t.Fatalf("the streamed reply never reached the screen: %.300q", out.String())
	}
	if len(m.msgs) < 6 || m.msgs[len(m.msgs)-2].Text != "hi" {
		t.Fatalf("messages = %#v", m.msgs[max(len(m.msgs)-3, 0):])
	}
}
