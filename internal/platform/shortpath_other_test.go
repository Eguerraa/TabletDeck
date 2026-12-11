//go:build !windows

package platform

func shortPathForTest(string) string { return "" }
