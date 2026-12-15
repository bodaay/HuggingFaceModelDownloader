// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package tui

import (
	"os"

	"golang.org/x/sys/windows"
)

// enableVirtualTerminal switches the Windows console attached to stdout into
// VT (ANSI escape sequence) mode. Without it, legacy conhost prints cursor
// movement and screen-control sequences as literal text, which makes the live
// progress view scroll continuously instead of updating in place.
//
// The returned restore function puts the console back into its previous mode
// and is nil when nothing needed changing. ok is false when stdout is a console
// that cannot be switched to VT mode (pre-Windows 10 consoles); callers should
// fall back to plain line output.
func enableVirtualTerminal() (restore func(), ok bool) {
	h := windows.Handle(os.Stdout.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return nil, false
	}
	if mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING != 0 {
		return nil, true
	}
	newMode := mode | windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING
	if err := windows.SetConsoleMode(h, newMode); err != nil {
		return nil, false
	}
	return func() {
		_ = windows.SetConsoleMode(h, mode)
	}, true
}
