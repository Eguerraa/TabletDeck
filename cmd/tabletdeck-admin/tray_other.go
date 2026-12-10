//go:build !darwin && !windows

package main

import "unsafe"

// The tray (system tray on Windows, status icon on Linux) is not built yet; the app is a
// plain window on these systems for now.

const (
	tagOpen  = 1
	tagPair  = 2
	tagStart = 3
	tagStop  = 4
	tagLog   = 5
	tagRole  = 6
	tagQuit  = 9
)

const hasTray = false

func traySetup(unsafe.Pointer, bool, func(int)) {}
func trayShowWindow()                           {}
func traySetStatus(string, bool)                {}
func traySetRole(bool)                          {}
