package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// usLayout stands in for VkKeyScanW on a US keyboard.
func usLayout(r rune) int16 {
	switch {
	case r >= 'a' && r <= 'z':
		return int16(r - 'a' + 'A')
	case r >= 'A' && r <= 'Z':
		return 0x100 | int16(r) // Shift
	case r >= '0' && r <= '9':
		return int16(r)
	case r == '/':
		return 0xBF
	case r == '?':
		return 0x100 | 0xBF // Shift + /
	case r == '€':
		return 0x600 | 0x45 // Ctrl+Alt+E, as AltGr on some layouts
	}
	return -1
}

const (
	vkShift = 0x10
	vkCtrl  = 0x11
	vkAlt   = 0x12
	vkWin   = 0x5B
)

func stepsString(steps []keyStep) string {
	var parts []string
	for _, s := range steps {
		dir := "↓"
		if s.up {
			dir = "↑"
		}
		parts = append(parts, fmt.Sprintf("%s%02X", dir, s.vk))
	}
	return strings.Join(parts, " ")
}

func TestWinHotkey(t *testing.T) {
	for _, c := range []struct {
		key  string
		mods []string
		want string
	}{
		// cmd is Ctrl on Windows; option is Alt.
		{"c", []string{"cmd"}, "↓11 ↓43 ↑43 ↑11"},
		{"c", []string{"option"}, "↓12 ↓43 ↑43 ↑12"},
		// Modifier names in any case.
		{"c", []string{"CMD", "Shift"}, "↓11 ↓10 ↓43 ↑43 ↑10 ↑11"},
		// cmd and ctrl are the same key, pressed once.
		{"c", []string{"cmd", "ctrl", "control", "command"}, "↓11 ↓43 ↑43 ↑11"},
		// Released in reverse order.
		{"t", []string{"ctrl", "alt", "shift", "win"}, "↓11 ↓12 ↓10 ↓5B ↓54 ↑54 ↑5B ↑10 ↑12 ↑11"},
		// Unknown modifiers are skipped.
		{"c", []string{"hyper", "cmd", ""}, "↓11 ↓43 ↑43 ↑11"},
		// Named keys, in any case, with no modifier.
		{"Return", nil, "↓0D ↑0D"},
		{"esc", nil, "↓1B ↑1B"},
		{"F12", []string{"shift"}, "↓10 ↓7B ↑7B ↑10"},
		{"Space", []string{"meta"}, "↓5B ↓20 ↑20 ↑5B"},
		// A character that needs Shift gets it, after the ones asked for.
		{"?", []string{"cmd"}, "↓11 ↓10 ↓BF ↑BF ↑10 ↑11"},
		// ... and only once when Shift was asked for too.
		{"?", []string{"shift", "cmd"}, "↓10 ↓11 ↓BF ↑BF ↑11 ↑10"},
		{"A", nil, "↓10 ↓41 ↑41 ↑10"},
		{"/", nil, "↓BF ↑BF"},
		// AltGr characters need Ctrl and Alt.
		{"€", nil, "↓11 ↓12 ↓45 ↑45 ↑12 ↑11"},
		{"€", []string{"alt"}, "↓12 ↓11 ↓45 ↑45 ↑11 ↑12"},
	} {
		steps, err := winHotkey(c.key, c.mods, usLayout)
		if err != nil {
			t.Errorf("%q %v: %v", c.key, c.mods, err)
			continue
		}
		if got := stepsString(steps); got != c.want {
			t.Errorf("%q %v:\n got  %s\n want %s", c.key, c.mods, got, c.want)
		}
	}
}

func TestWinHotkeyErrors(t *testing.T) {
	called := false
	never := func(rune) int16 { called = true; return 0 }
	for _, key := range []string{"", "pgup", "ab", "😀"} {
		if _, err := winHotkey(key, []string{"cmd"}, never); err == nil {
			t.Errorf("%q: no error", key)
		}
	}
	if called {
		t.Error("asked the keyboard layout about a key that isn't one character")
	}
	if _, err := winHotkey("ж", nil, usLayout); err == nil || !strings.Contains(err.Error(), "keyboard layout") {
		t.Errorf("a character the layout lacks: %v", err)
	}
}

func TestExpandPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home folder:", err)
	}
	t.Setenv("TD_TEST_DIR", "C:\\Data")
	for _, c := range []struct{ goos, in, want string }{
		{"darwin", "~/Documents", filepath.Join(home, "Documents")},
		{"darwin", "~", "~"},
		{"darwin", "~other/x", "~other/x"},
		{"darwin", "/tmp/~/x", "/tmp/~/x"},
		// Environment variables are a Windows thing; elsewhere a $ or % is part of the name.
		{"darwin", "/Volumes/$TD_TEST_DIR/%TD_TEST_DIR%", "/Volumes/$TD_TEST_DIR/%TD_TEST_DIR%"},
		{"linux", `~\x`, `~\x`},
		{"windows", `~\Documents`, filepath.Join(home, "Documents")},
		{"windows", "~/Documents", filepath.Join(home, "Documents")},
		{"windows", `%TD_TEST_DIR%\file.txt`, `C:\Data\file.txt`},
		{"windows", `$TD_TEST_DIR\file.txt`, `C:\Data\file.txt`},
		{"windows", `${TD_TEST_DIR}\file.txt`, `C:\Data\file.txt`},
		{"windows", `%td_test_dir_unset%\x`, `\x`},
		{"windows", `100% sure.txt`, `100% sure.txt`},
		{"windows", `C:\Program Files\App\app.exe`, `C:\Program Files\App\app.exe`},
	} {
		if got := expandPathFor(c.goos, c.in); got != c.want {
			t.Errorf("%s %q = %q, want %q", c.goos, c.in, got, c.want)
		}
	}
}
