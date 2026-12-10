//go:build darwin

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#include <stdlib.h>
void tdSetup(void *win, int background);
void tdShowWindow(void);
void tdSetStatus(const char *text, int running);
void tdSetRole(int agent);
*/
import "C"

import "unsafe"

var trayHandler func(tag int)

//export goTrayAction
func goTrayAction(tag C.int) {
	if trayHandler != nil {
		trayHandler(int(tag))
	}
}

const (
	tagOpen  = 1
	tagPair  = 2
	tagStart = 3
	tagStop  = 4
	tagLog   = 5
	tagRole  = 6
	tagQuit  = 9
)

const hasTray = true

func traySetup(window unsafe.Pointer, background bool, handler func(tag int)) {
	trayHandler = handler
	bg := C.int(0)
	if background {
		bg = 1
	}
	C.tdSetup(window, bg)
}

func trayShowWindow() { C.tdShowWindow() }

func traySetStatus(text string, running bool) {
	cs := C.CString(text)
	defer C.free(unsafe.Pointer(cs))
	r := C.int(0)
	if running {
		r = 1
	}
	C.tdSetStatus(cs, r)
}

func traySetRole(agent bool) {
	a := C.int(0)
	if agent {
		a = 1
	}
	C.tdSetRole(a)
}
