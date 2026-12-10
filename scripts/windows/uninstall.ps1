<#
.SYNOPSIS
  Removes the TabletDeck agent installed by install.ps1. Add -KeepSettings to keep agent.json
  (the hub connection), for example before reinstalling.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File uninstall.ps1
#>
param(
  [switch]$KeepSettings,
  [string]$InstallDir = "$env:LOCALAPPDATA\Programs\TabletDeck"
)
$task = 'TabletDeck agent'
if (Get-ScheduledTask -TaskName $task -ErrorAction SilentlyContinue) {
  Stop-ScheduledTask -TaskName $task
  Unregister-ScheduledTask -TaskName $task -Confirm:$false
}
Get-Process tabletdeck, tabletdeck-mirror, tabletdeck-system -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Milliseconds 500
try {
  Start-Process powershell -Verb RunAs -Wait -WindowStyle Hidden -ArgumentList '-NoProfile', '-Command', "Remove-NetFirewallRule -DisplayName 'TabletDeck agent' -ErrorAction SilentlyContinue"
} catch { Write-Warning 'The firewall rule "TabletDeck agent" was not removed (administrator prompt declined).' }
# The folder holds this script too: remove it once the script has exited.
Start-Process cmd -WindowStyle Hidden -ArgumentList '/c', "timeout /t 2 >nul & rmdir /s /q `"$InstallDir`""
if (-not $KeepSettings) { Remove-Item -Recurse -Force (Join-Path $env:APPDATA 'tabletdeck') -ErrorAction SilentlyContinue }
Write-Host 'TabletDeck agent removed. Remove the machine in the hub''s admin page to revoke its key.'
