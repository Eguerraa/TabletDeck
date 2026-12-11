//go:build !darwin

package platform

// isAlias: only macOS has Finder aliases. A Windows shortcut (.lnk) is found by its type.
func isAlias(string) bool { return false }
