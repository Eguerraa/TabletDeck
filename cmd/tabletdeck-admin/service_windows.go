//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// The hub, or the agent, runs as a Task Scheduler task at sign-in, in the user's session:
// mirroring captures the signed-in desktop, which a Windows service can't see. conhost
// --headless keeps it without a console window, as the agent's install script does.
const (
	hubTask   = "TabletDeck hub"
	agentTask = "TabletDeck agent"
)

// This PC can be the hub or an agent of a hub elsewhere.
var canAgent = true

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

func taskExists(name string) bool { return hidden("schtasks", "/Query", "/TN", name).Run() == nil }

// taskIsOurs says whether a task runs this app's copy of the program, and not an agent set up
// earlier with install.ps1 from another folder.
func taskIsOurs(name string) bool {
	out, err := hidden("schtasks", "/Query", "/TN", name, "/XML").Output()
	if err != nil {
		return false
	}
	// schtasks writes the XML as UTF-16; drop the zero bytes to search it.
	xml := strings.ToLower(strings.ReplaceAll(string(out), "\x00", ""))
	return strings.Contains(xml, strings.ToLower(bundledHub()))
}

func serviceInstalled() bool  { return taskExists(hubTask) }
func agentInstalled() bool    { return taskExists(agentTask) && taskIsOurs(agentTask) }
func agentPlistCurrent() bool { return agentInstalled() } // the task has no settings to update

const registerScript = `$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force $env:TD_DATA | Out-Null
$a = New-ScheduledTaskAction -Execute 'conhost.exe' -Argument ('--headless "{0}" {1}' -f $env:TD_EXE, $env:TD_ARGS) -WorkingDirectory $env:TD_DATA
$u = "$env:USERDOMAIN\$env:USERNAME"
$t = New-ScheduledTaskTrigger -AtLogOn -User $u
$p = New-ScheduledTaskPrincipal -UserId $u -LogonType Interactive -RunLevel Limited
$s = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
Register-ScheduledTask -TaskName $env:TD_TASK -Action $a -Trigger $t -Principal $p -Settings $s -Force | Out-Null`

func registerTask(name, args string) string {
	exe := bundledHub()
	if exe == "" {
		return "tabletdeck-hub.exe isn't installed next to this app; reinstall TabletDeck"
	}
	c := hidden("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", registerScript)
	c.Env = append(os.Environ(), "TD_EXE="+exe, "TD_ARGS="+args, "TD_DATA="+dataDir(), "TD_TASK="+name)
	if out, err := c.CombinedOutput(); err != nil {
		return "Could not set TabletDeck to start at sign-in: " + strings.TrimSpace(string(out))
	}
	return ""
}

func runTask(name, what string) string {
	if out, err := hidden("schtasks", "/Run", "/TN", name).CombinedOutput(); err != nil {
		return "Could not start the " + what + ": " + strings.TrimSpace(string(out))
	}
	return ""
}

// endTask stops a task's program. schtasks /End only ends conhost, the windowless console the
// task starts, and leaves the program inside it running; so the program is stopped by its
// command line too: every tabletdeck program whose first argument is "hub", or "agent" (an
// agent set up with install.ps1 included, since two agents with one identity push each other
// off the hub). Windows ignores case in names, so TabletDeck.exe (this app) has the same name;
// its first argument is never one of those.
func endTask(name string) {
	hidden("schtasks", "/End", "/TN", name).Run()
	mode := "hub"
	if name == agentTask {
		mode = "agent"
	}
	script := `Get-CimInstance Win32_Process | Where-Object { ($_.Name -eq 'tabletdeck.exe' -or $_.Name -eq 'tabletdeck-hub.exe') -and $_.CommandLine -match '\.exe"?\s+` + mode + `(\s|$)' -and $_.CommandLine -notmatch '\senroll(\s|$)' } | Invoke-CimMethod -MethodName Terminate | Out-Null`
	hidden("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script).Run()
}

func removeTask(name string) {
	endTask(name)
	hidden("schtasks", "/Delete", "/TN", name, "/F").Run()
}

// startHub starts the hub task, creating it first for the hub that ships with this app.
func startHub() string {
	if !serviceInstalled() {
		d := dataDir()
		args := `hub --config "` + filepath.Join(d, "hub.json") + `" --data "` + d + `" --log "` + filepath.Join(d, "hub.log") + `"`
		if err := registerTask(hubTask, args); err != "" {
			return err
		}
	}
	return runTask(hubTask, "hub")
}

// stopHub stops the hub until it is started again (or the next sign-in).
func stopHub() { endTask(hubTask) }

// removeHub stops the hub and no longer starts it at sign-in (this PC became an agent).
func removeHub() { removeTask(hubTask) }

// startAgent starts the agent task, creating it (or taking over one made by install.ps1).
func startAgent() string {
	if !agentInstalled() {
		removeTask(agentTask) // an agent from install.ps1, if any: this app's copy takes over
		d := dataDir()
		if err := registerTask(agentTask, `agent --data "`+d+`" --log "`+filepath.Join(d, "agent.log")+`"`); err != "" {
			return err
		}
	}
	endTask(agentTask) // never two agents: a copy started by hand or left over would push this one off
	return runTask(agentTask, "agent")
}

func stopAgent()   { endTask(agentTask) }
func removeAgent() { removeTask(agentTask) }

// runCLI runs the bundled tabletdeck program and returns what it printed.
func runCLI(args ...string) (string, error) {
	out, err := hidden(bundledHub(), args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func openLog(path string) { hidden("notepad", path).Start() }
