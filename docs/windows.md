# Installing the agent on Windows

A Windows PC joins TabletDeck as an agent: the hub runs on another computer (a Mac, another PC or a Linux machine), the PC connects to it, and the tablet can then show its stats, run its buttons, play its music on the Dashboard, mirror its screen and act as an external screen for it.

This page sets up an agent by hand, without the app. The Windows installer does it for you, as the hub or as an agent; see [Installing a release](install.md#windows-hub-or-agent).

**The quick way:** download the Windows zip from the [Releases page](https://github.com/Eguerraa/TabletDeck/releases) and run its `install.ps1`, as described in [Installing a release](install.md#windows-an-agent). It does steps 1 to 5 below for you. This page explains each step, for building it yourself or doing it by hand.

This guide takes about 20 minutes the first time. You need Windows 10 or 11 (64-bit), an administrator account for a few of the steps, and a hub that is already running (see [Getting started](getting-started.md)).

## What you get on Windows

| | Windows |
|---|---|
| CPU, memory, disk and network on the Monitoring view | yes |
| `shell` and `script` buttons | yes |
| Mirroring a whole screen | yes |
| External screen (the tablet as a second monitor) | yes, with the Virtual Display Driver |
| Quality toggle, connection details, pointer drawn on the tablet, bitrate that backs off when Wi-Fi drops packets | yes |
| Opening apps, files and links, hotkeys, text snippets, media keys, volume and microphone buttons | yes |
| Window layouts, and opening an app on a chosen screen | yes |
| Dashboard music: Spotify, browser tabs, Media Player and any other app that shows in Windows' media controls | yes |
| Top processes and battery on the Monitoring view | yes |
| Dashboard calendar | from a Mac, or calendar links (see below) |
| Mirroring one window, the tablet browser, sound | not yet |
| Unread counts, `applescript` and `shortcut` buttons | no, these are Mac features |

Button settings written for a Mac work on the PC: `cmd` in a hotkey becomes Ctrl and `option` becomes Alt, and `open_app` takes the app's name as the Start menu shows it ("Google Chrome", "Calculator"). Windows only opens its own Calendar to Store apps, so a Windows PC can't supply the Dashboard's calendar; the hub reads it from a Mac instead, or from calendar links. See [Dashboard](dashboard.md#calendar).

The streaming path is the same as on a Mac: the screen is captured on the GPU, encoded by the GPU's hardware H.264 encoder in low-latency mode with no B-frames, and sent straight to the tablet over WebRTC. The pointer travels on its own channel and the tablet draws it, so it moves without waiting for the next video frame.

## 1. Get the three programs

The agent is three files that sit in one folder. This guide uses `C:\TabletDeck`.

- `tabletdeck.exe`, the agent itself, written in Go.
- `tabletdeck-mirror.exe`, the screen capture helper, written in C++. Only needed for mirroring and the external screen.
- `tabletdeck-system.exe`, a small C++ helper for music, volume and app icons. Without it those three don't work, and everything else does.

**`tabletdeck.exe`.** Build it on any machine with Go (the version in `go.mod`), from the repository folder:

```bash
GOOS=windows GOARCH=amd64 go build -o tabletdeck.exe ./cmd/tabletdeck
```

On the PC itself, `go build -o tabletdeck.exe ./cmd/tabletdeck` is enough.

**`tabletdeck-mirror.exe`.** It has to be built on Windows:

1. Install the free [Visual Studio Build Tools](https://visualstudio.microsoft.com/visual-cpp-build-tools/) and tick **Desktop development with C++**.
2. Copy the `helpers\mirror-windows` folder from the repository to the PC.
3. Run `build.cmd` in that folder. It finds the compiler on its own and writes `tabletdeck-mirror.exe` next to it.

**`tabletdeck-system.exe`.** The same way, from the `helpers\system-windows` folder. It needs the Windows SDK that comes with the Build Tools (version 10.0.17763 or newer).

Put the three files in `C:\TabletDeck`.

## 2. Connect the PC to the hub

1. In the hub's admin page, open **Machines** and click **Add a machine**. It shows a command like this:

   ```text
   tabletdeck agent enroll --hub 192.168.1.20:4788 --code K7QM-2XPA --fingerprint sha256:9f…
   ```

2. On the PC, open PowerShell in `C:\TabletDeck` and run that command with `.\` in front, adding a name if you like:

   ```powershell
   .\tabletdeck.exe agent enroll --hub 192.168.1.20:4788 --code K7QM-2XPA --fingerprint sha256:9f… --name office-pc
   ```

   The code works once. The agent saves the hub's address, its own key and the hub's certificate fingerprint in `%APPDATA%\tabletdeck\agent.json`.

3. Try it by hand first:

   ```powershell
   .\tabletdeck.exe agent
   ```

   The PC shows up in the top bar on the tablet and on the Monitoring view. Stop it with Ctrl+C once you've seen it.

## 3. Allow mirroring

Mirroring is off until you turn it on, on the hub and on the PC.

- On the hub: admin page → **Security** → **Allow mirroring**.
- On the PC: open `%APPDATA%\tabletdeck\agent.json` in Notepad and add `"allowMirror": true` inside the outer braces. The agent accepts the file with or without the byte order mark Notepad adds.

## 4. Start the agent when you sign in

Screen capture only sees the desktop of a signed-in user, so the agent can't run as a Windows service. A Task Scheduler task starts it at sign-in, in your session, with no console window. Run this in PowerShell as your normal user (not as administrator), changing the path if you used another folder:

```powershell
$a = New-ScheduledTaskAction -Execute "conhost.exe" -Argument "--headless C:\TabletDeck\tabletdeck.exe agent" -WorkingDirectory "C:\TabletDeck"
$t = New-ScheduledTaskTrigger -AtLogOn -User "$env:COMPUTERNAME\$env:USERNAME"
$p = New-ScheduledTaskPrincipal -UserId "$env:COMPUTERNAME\$env:USERNAME" -LogonType Interactive -RunLevel Limited
$s = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
Register-ScheduledTask -TaskName "TabletDeck agent" -Action $a -Trigger $t -Principal $p -Settings $s
Start-ScheduledTask -TaskName "TabletDeck agent"
```

`Stop-ScheduledTask` and `Start-ScheduledTask` with the same name stop and start it later.

## 5. Let the video through Windows Firewall

The video goes straight from the PC to the tablet, so Windows Firewall has to let `tabletdeck.exe` receive connections. In PowerShell as administrator:

```powershell
Remove-NetFirewallRule -DisplayName "tabletdeck.exe" -ErrorAction SilentlyContinue
New-NetFirewallRule -DisplayName "TabletDeck agent" -Direction Inbound -Program "C:\TabletDeck\tabletdeck.exe" -Action Allow -Profile Private
```

The first line removes the *Block* rules Windows creates when its "allow this app?" prompt appears while nobody is at the screen. The rule only applies on private networks, so check that your home network is marked **Private** in Settings → Network & internet → your connection.

## 6. External screen: install a virtual monitor

Windows has no built-in way for a program to add a monitor, so the external screen uses the open-source, signed [Virtual Display Driver](https://github.com/VirtualDrivers/Virtual-Display-Driver).

1. Install its control app: `winget install VirtualDrivers.Virtual-Display-Driver`, then open it and click **Install driver**. Windows asks you to trust the driver publisher; this needs someone at the screen or in a Remote Desktop session, not SSH.
2. Add your tablet's resolution to `C:\VirtualDisplayDriver\vdd_settings.xml`, for example `2560 × 1600`, and restart the driver from the app.

On the tablet, open **Screen**, pick the PC in the row of computers at the top of the menu, then **External screen**. The agent sets the virtual monitor to the tablet's size and streams it at 60 fps. Drag windows onto it as you would with any monitor; Settings → System → Display arranges it next to your others.

Unlike on a Mac, the virtual monitor stays connected between sessions. On a PC with no monitor plugged in, it's also what makes mirroring possible at all.

## Using it

- **Screen → Mirror apps** lists the PC's screens. Pick one and it plays full screen on the tablet; tap, drag, scroll and type to control it.
- **Quality** in the toolbar switches between full size and a lighter stream (75% of the size) that has less delay on a busy network.
- The chart button shows the connection details: delay, frame rate, decode time, bitrate and lost packets.

## If you only reach the PC by Remote Desktop

A Remote Desktop session can't be captured: Windows gives it its own display that Desktop Duplication can't see. Sign in over RDP, then hand the session over to the PC's own console and disconnect at the same time. In PowerShell as administrator:

```powershell
qwinsta                              # note the ID of your session
tscon <session id> /dest:console
```

The RDP window closes and your desktop keeps running on the PC, where the agent can capture it.

## Updating

```powershell
Stop-ScheduledTask -TaskName "TabletDeck agent"
# copy the new tabletdeck.exe, tabletdeck-mirror.exe and tabletdeck-system.exe into C:\TabletDeck
Start-ScheduledTask -TaskName "TabletDeck agent"
```

`agent.json` is kept, so there's no need to enroll again.

## Removing it

```powershell
Unregister-ScheduledTask -TaskName "TabletDeck agent" -Confirm:$false
Remove-NetFirewallRule -DisplayName "TabletDeck agent"
Remove-Item -Recurse C:\TabletDeck, "$env:APPDATA\tabletdeck"
```

Then remove the machine in the hub's admin page, which revokes its key. Uninstall the Virtual Display Driver from its control app if you installed it.

## Problems

**The PC doesn't appear on the tablet.** Run `.\tabletdeck.exe agent` by hand and read what it prints. "not enrolled yet" means step 2 didn't finish. "the hub rejected this agent's key" means the machine was removed in the admin page: enroll again with a new code.

**The Screen menu says the PC is offline, or mirroring never starts.** Check that **Allow mirroring** is on in both places (step 3), that the task runs in your session (`Get-Process tabletdeck | Select-Object Id, SessionId` shows a session ID other than 0) and that the firewall rule exists (step 5).

**"The external screen needs the Virtual Display Driver".** The driver isn't installed or is turned off in its control app.

**Black or frozen picture.** Nobody is signed in on the console, the PC is locked on the secure desktop, or the session is a Remote Desktop one. See [the section on Remote Desktop](#if-you-only-reach-the-pc-by-remote-desktop).

**"no hardware H.264 encoder on this GPU".** The helper needs a GPU with a hardware encoder (Intel Quick Sync, NVIDIA NVENC or AMD VCE/VCN). Update the graphics driver; a basic display adapter in a virtual machine won't work.

**The pointer isn't drawn on the tablet.** Windows hides the pointer when no mouse is connected, so there's nothing to draw. Plug a mouse in.
