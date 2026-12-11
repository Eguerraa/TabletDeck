//go:build windows

package platform

import "golang.org/x/sys/windows"

func shortPathForTest(p string) string {
	in, _ := windows.UTF16PtrFromString(p)
	buf := make([]uint16, 512)
	n, err := windows.GetShortPathName(in, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}
