package platform

import (
	"fmt"
	"strings"
)

// The Windows shortcut keys, kept free of system calls so they can be tested on any system.

// Mac-style button settings work on Windows too: cmd becomes Ctrl, option becomes Alt.
var winMods = map[string]uint16{"cmd": 0x11, "command": 0x11, "ctrl": 0x11, "control": 0x11, "shift": 0x10,
	"alt": 0x12, "option": 0x12, "win": 0x5B, "windows": 0x5B, "super": 0x5B, "meta": 0x5B}

var winKeys = map[string]uint16{"return": 0x0D, "enter": 0x0D, "tab": 0x09, "space": 0x20, "delete": 0x08, "backspace": 0x08,
	"forwarddelete": 0x2E, "del": 0x2E, "escape": 0x1B, "esc": 0x1B, "left": 0x25, "up": 0x26, "right": 0x27, "down": 0x28,
	"home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22, "insert": 0x2D, "printscreen": 0x2C,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75, "f7": 0x76, "f8": 0x77, "f9": 0x78,
	"f10": 0x79, "f11": 0x7A, "f12": 0x7B}

// keyStep is one key going down or up.
type keyStep struct {
	vk uint16
	up bool
}

// winHotkey builds the key presses for a shortcut on Windows: the modifiers down in the order
// given (each key once, so cmd and ctrl together are one Ctrl), then the ones the key itself
// needs that aren't down yet (Shift for "?"), the key down and up, and the modifiers up in
// reverse. Unknown modifier names are ignored. scan is VkKeyScanW for a single character
// that isn't a named key: the virtual key in the low byte, the modifiers it needs in the high
// byte (1 Shift, 2 Ctrl, 4 Alt), or -1 when the keyboard layout has no key for it.
func winHotkey(key string, modifiers []string, scan func(rune) int16) ([]keyStep, error) {
	var vk uint16
	var extra []uint16 // modifiers the key itself needs
	if v, ok := winKeys[strings.ToLower(key)]; ok {
		vk = v
	} else if r := []rune(key); len(r) == 1 && r[0] < 0x10000 {
		res := scan(r[0])
		if res == -1 {
			return nil, fmt.Errorf("no key for %q on this keyboard layout", key)
		}
		vk = uint16(res) & 0xff
		sh := (uint16(res) >> 8) & 0xff
		if sh&1 != 0 {
			extra = append(extra, 0x10)
		}
		if sh&2 != 0 {
			extra = append(extra, 0x11)
		}
		if sh&4 != 0 {
			extra = append(extra, 0x12)
		}
	} else {
		return nil, fmt.Errorf("unknown key %q", key)
	}
	var mods []uint16
	seen := map[uint16]bool{}
	for _, m := range modifiers {
		if v, ok := winMods[strings.ToLower(m)]; ok && !seen[v] {
			seen[v] = true
			mods = append(mods, v)
		}
	}
	for _, v := range extra {
		if !seen[v] {
			seen[v] = true
			mods = append(mods, v)
		}
	}
	var steps []keyStep
	for _, m := range mods {
		steps = append(steps, keyStep{vk: m})
	}
	steps = append(steps, keyStep{vk: vk}, keyStep{vk: vk, up: true})
	for i := len(mods) - 1; i >= 0; i-- {
		steps = append(steps, keyStep{vk: mods[i], up: true})
	}
	return steps, nil
}
