package platform

import (
	"encoding/binary"

	"golang.org/x/sys/unix"
)

// isAlias reports whether a file is a Finder alias, or is marked as an application by its
// Finder type code. Opening either runs its target whatever the file is called, so
// "Invoice.pdf" can be an alias to a script.
func isAlias(p string) bool {
	buf := make([]byte, 32)
	n, err := unix.Getxattr(p, "com.apple.FinderInfo", buf)
	if err != nil || n < 10 {
		return false
	}
	if string(buf[0:4]) == "APPL" {
		return true
	}
	return binary.BigEndian.Uint16(buf[8:10])&0x8000 != 0 // kIsAlias
}
