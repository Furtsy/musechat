//go:build windows

package tui

import "golang.org/x/sys/windows"

// cpUTF8 is the UTF-8 console code page; x/sys/windows has no constant for it.
const cpUTF8 = 65001

// enableVT turns on ANSI escape processing for Windows consoles that still
// default to the legacy renderer. Windows Terminal already has it enabled.
func enableVT() {
	// Go writes UTF-8. Windows consoles often start on an OEM code page, which
	// turns the block mascot and the ellipsis into mojibake.
	_ = windows.SetConsoleOutputCP(cpUTF8)
	_ = windows.SetConsoleCP(cpUTF8)
	handle, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE)
	if err != nil {
		return
	}
	var mode uint32
	if err := windows.GetConsoleMode(handle, &mode); err != nil {
		return
	}
	if mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING == 0 {
		_ = windows.SetConsoleMode(handle, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
	}
}
