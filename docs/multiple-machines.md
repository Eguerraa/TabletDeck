# Several computers

One computer runs the hub. Every other computer you want to watch or control runs the agent and connects to the hub. Their stats appear on the tablet, and buttons can target them.

The Mac and Windows apps do the setup below for you: choose **As an agent** (in the Windows installer, or **Hub or agent…** in the app's menu bar or tray icon) and paste the command from **Add a machine**. The rest of this page is for setting it up by hand, and for Linux.

## What works where

| | macOS | Windows | Linux |
|---|---|---|---|
| Stats: CPU, memory, disk, network | yes | yes | yes |
| Stats: battery, volume, top processes | yes | yes | no |
| Docker containers as values and buttons | yes | not yet | yes |
| Opening apps, URLs and folders | yes | yes | not yet |
| Hotkeys, snippets, window placement | yes | yes | not yet |
| Volume, media keys, screenshot, display sleep | yes | yes | not yet |
| Shortcuts, AppleScript | yes | no | no |
| `shell` and `script` actions | yes | yes | yes |
| Dashboard music | yes | yes | not yet |
| Dashboard calendar (the Calendar app) | yes | no, read from a Mac or calendar links | no, read from a Mac or calendar links |
| Dashboard unread counts | yes | no | no |
| Mirroring a whole screen, external screen | yes | yes | no |
| Mirroring one window, tablet browser | yes | not yet | no |

Any of the three can run the hub. Linux actions and music, and the rest of Windows mirroring, are on the [roadmap](roadmap.md).

## Adding a computer

1. Build the binary for that computer, on any machine with Go:

   ```bash
   GOOS=windows GOARCH=amd64 go build -o tabletdeck.exe ./cmd/tabletdeck
   GOOS=linux GOARCH=amd64 go build -o tabletdeck ./cmd/tabletdeck
   GOOS=darwin GOARCH=arm64 go build -o tabletdeck ./cmd/tabletdeck
   ```

2. In the hub's admin page, click **Add a machine**. It shows a command like:

   ```text
   tabletdeck agent enroll --hub 192.168.1.20:4788 --code K7QM-2XPA --fingerprint sha256:9f…
   ```

   The code works once. Add `--name office-pc` to choose the name buttons and values use.

3. Run that command on the new computer. The agent saves the hub's address, its own key and the hub's certificate fingerprint in `agent.json` in its data folder.
4. Start the agent:

   ```bash
   tabletdeck agent
   ```

The computer appears in the admin page and on the tablet. Its values are published as `<name>.cpu`, `<name>.online` and so on.

## Starting the agent automatically

There's no installer yet. Until there is:

- **macOS:** copy `scripts/autostart.sh` and change the program arguments from `hub` to `agent`, or add `tabletdeck agent` as a login item.
- **Windows:** a Task Scheduler task that runs the agent at log on, in your session (see [Installing the agent on Windows](windows.md)).
- **Linux:** a systemd user service:

  ```ini
  # ~/.config/systemd/user/tabletdeck-agent.service
  [Unit]
  Description=TabletDeck agent
  After=network-online.target

  [Service]
  ExecStart=%h/bin/tabletdeck agent
  Restart=on-failure

  [Install]
  WantedBy=default.target
  ```

  Then `systemctl --user enable --now tabletdeck-agent`.

## Windows

[Installing the agent on Windows](windows.md) walks through the whole setup: building the two programs, enrolling, starting at sign-in, the firewall rule, the virtual monitor for the external screen, and Remote Desktop.

## Buttons for another computer

Set `"machine": "<name>"` on a button, or on a single step of a sequence. The admin page offers the list of connected machines.

## What an agent allows

Each agent decides for itself whether it runs `shell`, `script` and Docker actions, whatever the hub sends. They are off by default. Turn them on in that computer's `agent.json`:

```json
{
  "allowShell": false,
  "allowScripts": true,
  "allowDocker": true,
  "scriptsDir": "scripts"
}
```

Restart the agent after changing it.

## Network and security

- The agent connects out to the hub's agent port (4788 by default), so the agent computer needs no open port.
- The connection uses TLS, and the agent refuses any certificate other than the one it saw at enrollment.
- The agent's address has to be in the hub's allowed networks.
- Revoking a machine in the admin page disconnects it and invalidates its key. Enroll it again to bring it back.
