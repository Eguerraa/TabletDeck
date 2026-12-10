//go:build !darwin && !windows

package main

import "os/exec"

// On Linux the hub runs as a systemd user service (scripts/linux), set up by hand.

func bundledHub() string     { return "" }
func serviceInstalled() bool { return true }
func startHub() string {
	return "Start the hub with: systemctl --user start tabletdeck-hub (see docs/install.md)"
}
func stopHub()            { exec.Command("systemctl", "--user", "stop", "tabletdeck-hub").Run() }
func openLog(path string) { exec.Command("xdg-open", path).Run() }
