// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package tui

// enableVirtualTerminal is a no-op on non-Windows platforms, where terminals
// process ANSI escape sequences natively.
func enableVirtualTerminal() (restore func(), ok bool) {
	return nil, true
}
