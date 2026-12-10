# Installing a release

Ready-made builds are on the [Releases page](https://github.com/Eguerraa/TabletDeck/releases). Each release has:

| File | What it is |
|---|---|
| `TabletDeck-<version>-macos.zip` | The Mac app: the hub, the admin window and the calendar and mirroring helpers, for Apple silicon and Intel |
| `TabletDeck-<version>-windows-setup.exe` | The Windows app: the hub, the admin window and a tray icon, as an installer |
| `TabletDeck-<version>-windows-x64.zip` | The agent for a Windows 10/11 PC, with an install script |
| `tabletdeck-<version>-linux-amd64.tar.gz`, `…-arm64.tar.gz` | The `tabletdeck` program for Linux (hub or agent), with systemd service files |
| `SHA256SUMS.txt` | Checksums to check a download against |

Versions are dates: `2026.12.1` is the first release of December 2026, `2026.12.2` the second.

The builds aren't signed with an Apple or Microsoft certificate (that costs money every year, and this is a free hobby project). They're built by GitHub Actions from the code in this repository, and the steps below get past the warnings. If you'd rather not run them, [build TabletDeck yourself](building.md).

## Mac (the hub)

1. Unzip `TabletDeck-<version>-macos.zip` and drag **TabletDeck** into **Applications**. It has to run from there.
2. Open it. macOS says it can't check the app for malicious software. Click **Done**, then open System Settings → Privacy & Security, scroll down and click **Open Anyway** next to the message about TabletDeck. Or, in Terminal:

   ```bash
   xattr -dr com.apple.quarantine /Applications/TabletDeck.app
   ```

3. Open TabletDeck again. On first launch it installs the hub as a login item, starts it and shows the admin page. A menu bar icon stays after you close the window.
4. Pair the tablet: **Pair a device** in the admin page, then scan the QR code with the tablet. [Getting started](getting-started.md#pair-a-tablet) has the details.

The hub's settings and data live in `~/Library/Application Support/tabletdeck` (`hub.json` is the configuration). Features that need a macOS permission ask for it the first time; the list is in [Getting started](getting-started.md#macos-permissions). In System Settings the entries are called `tabletdeck-hub`, `tabletdeck-mirror` and `tabletdeck-calendar`.

**After an update** macOS treats the new, unsigned programs as different ones, so it asks for Screen Recording, Accessibility and the others again, and may show the old entries as already on without them working. Turn each one off and on again, or remove it with the minus button and let TabletDeck ask afresh. Building TabletDeck yourself with a free Apple Development certificate avoids this; see [Building from source](building.md).

**Updating:** quit TabletDeck from the menu bar icon, replace the app in Applications with the new one, and open it.

**Removing it:**

```bash
launchctl bootout gui/$(id -u)/com.local.tabletdeck
launchctl bootout gui/$(id -u)/com.local.tabletdeck.menubar
rm ~/Library/LaunchAgents/com.local.tabletdeck.plist ~/Library/LaunchAgents/com.local.tabletdeck.menubar.plist
rm -rf /Applications/TabletDeck.app "$HOME/Library/Application Support/tabletdeck"
```

## Windows (the hub)

Use this when the PC runs the hub and your other computers, a Mac for example, connect to it as agents.

1. Run `TabletDeck-<version>-windows-setup.exe`. Windows SmartScreen says it protected your PC: click **More info**, then **Run anyway**. That's the missing Microsoft signature.
2. The installer asks for administrator rights, to install into Program Files and add a firewall rule for private networks.
3. At the end, leave **Open TabletDeck** ticked. On first launch the app sets the hub to start at every sign-in (a Task Scheduler task called "TabletDeck hub"), starts it and shows the admin page.
4. Pair the tablet with **Pair a device**, then add your other computers under **Machines** → **Add a machine**. On a Mac, that means the agent; see [Several computers](multiple-machines.md).

TabletDeck's icon sits in the notification area next to the clock. Click it to open the window, or right-click for the menu: pair a device, start or stop the hub, open its log, quit. Closing the window leaves the icon and the hub running. The hub's settings are in `%APPDATA%\tabletdeck` (`hub.json`), and the log in `%APPDATA%\tabletdeck\hub.log`.

What a Windows hub does differently: the Dashboard's music and unread counts come from the computer picked in the tablet's top bar, so pick your Mac there. The Dashboard calendar still reads only the hub's own machine, so use calendar links (ICS) under Integrations until that changes. Button actions such as opening apps or pressing hotkeys work on Mac agents, not yet on the Windows PC itself. Mirroring the PC's screen works as described in [Installing the agent on Windows](windows.md), including the Virtual Display Driver for the external screen.

The app needs the Microsoft Edge WebView2 Runtime, which comes with Windows 11 and is on almost every Windows 10 PC; it says so if it's missing.

**Updating:** run the new installer. It stops the hub, replaces the files and starts it again; settings are kept.

**Removing it:** Settings → Apps → TabletDeck → Uninstall. It removes the sign-in task and the firewall rule. Your settings stay in `%APPDATA%\tabletdeck`; delete that folder too for a clean slate.

## Windows (an agent)

A Windows PC runs the agent and connects to the hub on your Mac or Linux machine.

1. Unzip `TabletDeck-<version>-windows-x64.zip` into a folder.
2. In the hub's admin page, open **Machines** → **Add a machine** and copy the hub address, the code and the fingerprint from the command it shows.
3. Open PowerShell in the unzipped folder and run, with your values:

   ```powershell
   powershell -ExecutionPolicy Bypass -File .\install.ps1 -Hub 192.168.1.20:4788 -Code K7QM-2XPA -Fingerprint sha256:9f… -AllowMirror
   ```

   Leave out `-AllowMirror` if you don't want mirroring; add `-Name office-pc` to choose the name. Windows may first say the files come from the internet; that's the missing Microsoft signature.

The script copies the programs to `%LOCALAPPDATA%\Programs\TabletDeck`, connects the PC to the hub, starts the agent now and at every sign-in, and adds the firewall rule (Windows asks for administrator rights for that one step). For the external screen, install the Virtual Display Driver as described in [Installing the agent on Windows](windows.md#6-external-screen-install-a-virtual-monitor).

**Updating:** unzip the new version and run `.\install.ps1` again without `-Code`; the connection to the hub is kept.

**Removing it:** `powershell -ExecutionPolicy Bypass -File "$env:LOCALAPPDATA\Programs\TabletDeck\uninstall.ps1"`, then remove the machine in the admin page.

## Linux (hub or agent)

```bash
tar xzf tabletdeck-<version>-linux-amd64.tar.gz
cd tabletdeck-<version>-linux-amd64
mkdir -p ~/.local/bin ~/.config/systemd/user
cp tabletdeck ~/.local/bin/
```

**As an agent:** enroll with the command from the admin page (`~/.local/bin/tabletdeck agent enroll --hub … --code … --fingerprint …`), then:

```bash
cp tabletdeck-agent.service ~/.config/systemd/user/
systemctl --user enable --now tabletdeck-agent
```

**As the hub:**

```bash
cp tabletdeck-hub.service ~/.config/systemd/user/
systemctl --user enable --now tabletdeck-hub
loginctl enable-linger "$USER"     # keep it running when you're logged out
```

The hub keeps its configuration in `~/.config/tabletdeck/hub.json`. The admin page only answers on the machine itself (`http://127.0.0.1:4787/admin/`); on a machine without a screen, reach it with `ssh -L 4787:127.0.0.1:4787 <machine>` and open the same address on your computer. The Dashboard's calendar and music, and mirroring, need a Mac.

**Updating:** replace `~/.local/bin/tabletdeck` and run `systemctl --user restart tabletdeck-agent` (or `tabletdeck-hub`).

## Checking a download

```bash
shasum -a 256 -c SHA256SUMS.txt --ignore-missing
```

On Windows: `Get-FileHash .\TabletDeck-<version>-windows-x64.zip` and compare with the line in `SHA256SUMS.txt`.
