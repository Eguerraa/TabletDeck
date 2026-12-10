<#
.SYNOPSIS
  Installs the TabletDeck agent for the current user: copies the programs, connects the PC to the
  hub, starts the agent at sign-in and lets the video through Windows Firewall.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File install.ps1 -Hub 192.168.1.20:4788 -Code K7QM-2XPA -Fingerprint sha256:9f... -AllowMirror

  Copy the hub address, code and fingerprint from the hub's admin page (Machines -> Add a machine).
  Run again without -Code to update the programs and keep the existing connection.
#>
param(
  [string]$Hub,
  [string]$Code,
  [string]$Fingerprint,
  [string]$Name,
  [switch]$AllowMirror,
  [string]$InstallDir = "$env:LOCALAPPDATA\Programs\TabletDeck"
)
$ErrorActionPreference = 'Stop'
$here = Split-Path -Parent $MyInvocation.MyCommand.Path
$task = 'TabletDeck agent'
$exe = Join-Path $InstallDir 'tabletdeck.exe'
$data = Join-Path $env:APPDATA 'tabletdeck'
$agentJson = Join-Path $data 'agent.json'

# 1. Copy the programs (stopping a running agent first, so its files aren't locked).
Write-Host "Installing into $InstallDir"
if (Get-ScheduledTask -TaskName $task -ErrorAction SilentlyContinue) { Stop-ScheduledTask -TaskName $task }
Get-Process tabletdeck, tabletdeck-mirror, tabletdeck-system -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Milliseconds 500
New-Item -ItemType Directory -Force $InstallDir | Out-Null
foreach ($f in 'tabletdeck.exe', 'tabletdeck-mirror.exe', 'tabletdeck-system.exe', 'uninstall.ps1') {
  $src = Join-Path $here $f
  if (Test-Path $src) { Copy-Item $src $InstallDir -Force }
}
Get-ChildItem $InstallDir | Unblock-File

# 2. Connect to the hub (once; the code from the admin page works one time).
if ($Code) {
  if (-not $Hub -or -not $Fingerprint) { throw 'With -Code, also give -Hub and -Fingerprint (copy them from the admin page).' }
  $enroll = @('agent', 'enroll', '--hub', $Hub, '--code', $Code, '--fingerprint', $Fingerprint)
  if ($Name) { $enroll += @('--name', $Name) }
  & $exe @enroll
  if ($LASTEXITCODE -ne 0) { throw 'Enrolling failed; see the message above.' }
} elseif (-not (Test-Path $agentJson)) {
  throw 'This PC is not connected to a hub yet. Run again with -Hub, -Code and -Fingerprint from the admin page (Machines -> Add a machine).'
}

# 3. Mirroring: off unless asked for. Rewrites agent.json as UTF-8 without a byte order mark.
if ($AllowMirror) {
  $cfg = Get-Content $agentJson -Raw | ConvertFrom-Json
  $cfg | Add-Member -NotePropertyName allowMirror -NotePropertyValue $true -Force
  [IO.File]::WriteAllText($agentJson, ($cfg | ConvertTo-Json -Depth 10), (New-Object Text.UTF8Encoding $false))
  Write-Host 'Mirroring allowed on this PC (turn on Allow mirroring in the admin page too).'
}

# 4. Start at sign-in, in this user's session (screen capture needs the signed-in desktop), with no window.
$user = "$env:USERDOMAIN\$env:USERNAME"
# The agent writes its log to agent.log next to agent.json (the console is headless, so nothing else would keep it).
$a = New-ScheduledTaskAction -Execute 'conhost.exe' -Argument "--headless `"$exe`" agent --log `"$(Join-Path $data 'agent.log')`"" -WorkingDirectory $InstallDir
$t = New-ScheduledTaskTrigger -AtLogOn -User $user
$p = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
$s = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
Register-ScheduledTask -TaskName $task -Action $a -Trigger $t -Principal $p -Settings $s -Force | Out-Null
Start-ScheduledTask -TaskName $task
Write-Host "The agent starts at sign-in (Task Scheduler: '$task') and is running now."

# 5. Firewall: the video goes straight to the tablet. Needs administrator rights, so Windows asks.
$rule = "Remove-NetFirewallRule -DisplayName 'tabletdeck.exe' -ErrorAction SilentlyContinue; " +
        "Remove-NetFirewallRule -DisplayName 'TabletDeck agent' -ErrorAction SilentlyContinue; " +
        "New-NetFirewallRule -DisplayName 'TabletDeck agent' -Direction Inbound -Program '$exe' -Action Allow -Profile Private | Out-Null"
try {
  Start-Process powershell -Verb RunAs -Wait -WindowStyle Hidden -ArgumentList '-NoProfile', '-Command', $rule
  Write-Host 'Firewall rule added for private networks. Check that your home network is set to Private.'
} catch {
  Write-Warning 'The firewall rule was not added (the administrator prompt was declined). Mirroring will not reach the tablet until it is; see docs/windows.md.'
}

Write-Host ''
Write-Host 'Done. The PC should now appear on the tablet. For the external screen, install the Virtual Display Driver (docs/windows.md).'
