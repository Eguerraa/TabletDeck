//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// The hub runs as a Task Scheduler task at sign-in, in the user's session: mirroring captures
// the signed-in desktop, which a Windows service can't see. conhost --headless keeps it
// without a console window, as the agent's install script does.
const hubTask = "TabletDeck hub"

func bundledHub() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	hub := filepath.Join(filepath.Dir(exe), "tabletdeck-hub.exe")
	if _, err := os.Stat(hub); err != nil {
		return ""
	}
	return hub
}

// hidden runs a program without flashing a console window (this app has none of its own).
func hidden(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	return c
}

func serviceInstalled() bool { return hidden("schtasks", "/Query", "/TN", hubTask).Run() == nil }

const registerScript = `$ErrorActionPreference = 'Stop'
$d = $env:TD_DATA
New-Item -ItemType Directory -Force $d | Out-Null
$arg = '--headless "{0}" hub --config "{1}" --data "{2}" --log "{3}"' -f $env:TD_HUB, (Join-Path $d 'hub.json'), $d, (Join-Path $d 'hub.log')
$a = New-ScheduledTaskAction -Execute 'conhost.exe' -Argument $arg -WorkingDirectory $d
$u = "$env:USERDOMAIN\$env:USERNAME"
$t = New-ScheduledTaskTrigger -AtLogOn -User $u
$p = New-ScheduledTaskPrincipal -UserId $u -LogonType Interactive -RunLevel Limited
$s = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
Register-ScheduledTask -TaskName '` + hubTask + `' -Action $a -Trigger $t -Principal $p -Settings $s -Force | Out-Null`

// startHub starts the hub task, creating it first for the hub that ships with this app.
func startHub() string {
	if !serviceInstalled() {
		hub := bundledHub()
		if hub == "" {
			return "The hub isn't installed next to this app. Start it with: tabletdeck hub"
		}
		c := hidden("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", registerScript)
		c.Env = append(os.Environ(), "TD_HUB="+hub, "TD_DATA="+dataDir())
		if out, err := c.CombinedOutput(); err != nil {
			return "Could not set the hub to start at sign-in: " + strings.TrimSpace(string(out))
		}
	}
	if out, err := hidden("schtasks", "/Run", "/TN", hubTask).CombinedOutput(); err != nil {
		return "Could not start the hub: " + strings.TrimSpace(string(out))
	}
	return ""
}

// stopHub stops the hub until it is started again (or the next sign-in).
func stopHub() { hidden("schtasks", "/End", "/TN", hubTask).Run() }

func openLog(path string) { hidden("notepad", path).Start() }
