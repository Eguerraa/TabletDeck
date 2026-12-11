# Architecture

TabletDeck is a working name. It turns a tablet, phone or spare screen into a control deck and dashboard for the computers on your network. One machine runs the hub. Every machine you want to watch or control runs the agent. Tablets and phones pair with the hub by scanning a QR code.

This is the design document written before the Go version was built. Most of it is in place now; some parts are still plans, and a few details changed along the way (configuration is a JSON file, `hub.json`, rather than SQLite, and tablets talk to the hub over plain HTTP on the local network). For what works today, see [how-it-works.md](how-it-works.md), the [README](../README.md) and the other guides in this folder. Mentions of "the prototype" refer to an earlier Node.js version that has since been removed.

## Goals

- One download per OS (Windows, macOS, Linux, amd64 and arm64). Nothing else to install.
- Watch and control several machines from one tablet: stats, app launching, window placement, maintenance actions.
- Pair a tablet in a few seconds by scanning a QR code.
- A desktop admin app on each OS to manage machines, buttons, integrations, notifications and what each paired screen shows.
- Safe defaults. Nothing that runs arbitrary commands is on unless the owner turns it on.

Not goals for the first version: access from outside the local network without a VPN, multiple user accounts, mobile apps in the stores.

## Components

```
        Tablet / phone / browser            (surfaces)
                    │  HTTPS + WebSocket
                    ▼
   ┌────────────────────────────────────┐
   │ Hub                                │  pairing, config, web UI,
   │   admin UI · surface UI · SQLite   │  alert rules, integrations
   └────────────────────────────────────┘
          ▲                     ▲
          │ WebSocket (TLS),    │ agents dial out to the hub
          │                     │
   ┌─────────────┐       ┌─────────────┐
   │ Agent (Mac) │       │ Agent (Win) │  stats, actions,
   └─────────────┘       └─────────────┘  local maintenance page
```

All of this ships as **one binary**, `tabletdeck`. The role is chosen at install time or in the admin app:

| Role | What it does | Typical machine |
|---|---|---|
| `hub` + `agent` | Serves the tablet, stores config, and is itself a controlled machine | Your main desktop |
| `agent` | Reports stats and runs actions for the hub | Every other PC or server |
| `hub` only | Runs headless, for example in Docker on a NAS | Home server |

### Hub

The hub holds all configuration in SQLite (`modernc.org/sqlite`, which is pure Go, so cross-compiling needs no C toolchain). It serves two web UIs from files embedded with `go:embed`:

- the **surface UI**, which is what a paired tablet shows;
- the **admin UI**, which is what the desktop app shows.

It keeps one WebSocket open to every agent and one to every surface. Stats flow from agents to the hub and on to the surfaces; nothing polls. When a button is pressed, the hub checks that the surface may use it and forwards the request to the right agent.

A Docker image is published for the hub only. Agents never run in containers: on Windows and macOS a container sees Docker's Linux VM, not the real machine, and cannot open apps or restart the host.

### Agent

The agent collects stats with `gopsutil` (CPU, memory, disks, network, battery, processes, uptime) and runs actions from a fixed catalogue. It **dials out** to the hub, so the agent machine needs no open port and Windows Firewall never prompts.

Some actions need the logged-in user's desktop session (open an app, move a window, lock the screen). Others need system rights (restart a service, install updates). A Windows service runs in session 0 and cannot touch the user's desktop, so the agent runs as two processes on Windows and Linux:

| Process | Runs as | Handles |
|---|---|---|
| `tabletdeck agent` | Windows service / systemd system unit | Hub connection, stats, power, services, updates, logs |
| `tabletdeck session` | Started at user login | Apps, windows, displays, lock, media keys, notifications |

The two talk over a local named pipe (Windows) or Unix socket (Linux). On macOS a single LaunchAgent in the user session does both, as the Node prototype did does today.

### Local maintenance page

Each agent can serve its own maintenance page, so a machine can be checked from a browser without the hub. It shows stats, services, recent errors from the system log and update status, and has buttons for the maintenance actions. It listens on `127.0.0.1` by default. Opening it to the LAN is a setting, and LAN access then requires pairing like any surface.

### Desktop app

The desktop app is the admin UI in a native window, plus a tray (menu bar) icon showing whether the hub and agent are running. The first version (`cmd/tabletdeck-admin`) uses [webview_go](https://github.com/webview/webview_go) directly, without Wails or the tray. It needs cgo, so it is a separate binary from the CGO-free `tabletdeck` and is built natively on each OS. It is built with [Wails](https://wails.io), which wraps the same web UI in the system webview: WebView2 on Windows, WKWebView on macOS, WebKitGTK on Linux. On a headless Linux box the same admin UI is available in a browser at `http://127.0.0.1:<port>/admin`.

The admin UI covers:

- **Machines:** add an agent (shows an enrollment code and QR), see status, rename, remove.
- **Surfaces:** paired tablets and phones, the mode each one runs in, revoke access.
- **Apps and buttons:** build deck pages. The agent lists the apps installed on its machine, with icons, so adding one is a click.
- **Integrations:** enable, configure and remove them.
- **Notifications:** alert rules and where alerts go.
- **Security:** tokens, which optional action types are enabled, the action log.

The admin UI is only served on `127.0.0.1`. A tablet cannot change configuration unless the owner explicitly gives that surface the admin permission.

## Surface modes

Every paired surface has a mode, set in the admin app:

| Mode | Shows | Example |
|---|---|---|
| Deck | Button pages only, full screen | Tablet next to the keyboard as a Stream Deck |
| Dashboard | Stats and widgets only, no buttons | Wall-mounted screen |
| Control | Machine list; pick a machine, then manage it (power, services, apps, windows) | Phone used for maintenance |
| Mixed | Dashboard and deck side by side, as in the Node prototype's Split view | Default for a new tablet |

A mode is a preset over the same building blocks: pages, widgets, and which machines and actions the surface may use. A Dashboard surface cannot trigger actions even if someone edits the page in the browser, because the hub enforces permissions per surface.

## Pairing and authentication

### Surfaces (QR code)

1. In the admin app, the owner clicks **Pair a device**. The hub creates a pairing secret (32 random bytes, valid for 5 minutes, single use) and shows a QR code containing
   `https://<hub-address>:<port>/pair#s=<secret>`.
2. The tablet scans it with its camera app and opens the link. The secret is in the URL fragment, so it is never sent in a request line or written to access logs.
3. The page posts the secret to `/api/pair` along with a device name.
4. The hub shows "Allow *Galaxy Tab S9*?" in the admin app. On approval it issues a device credential, which is a random token. The hub stores only its hash.
5. The tablet keeps the token and uses it for every request and for its WebSocket. Revoking the device in the admin app disconnects it immediately.

Devices without a camera can use a 6-digit PIN shown beside the QR code. The rules are the same: 5 minutes and single use. Each address gets 5 tries at the PIN, and 30 wrong PINs in all end it; the QR code still works.

### Agents (enrollment code)

Adding a machine in the admin app shows an enrollment code and a one-line command:

```
tabletdeck agent enroll https://192.168.1.10:4777 --code K7QM-2XPA --fingerprint sha256:9f…
```

The agent saves the hub's certificate fingerprint on first contact and refuses any other certificate afterwards. Each agent gets its own key, which the owner can revoke without affecting the other machines. In the desktop app the same thing is a form: paste the code and the fingerprint is filled in.

### TLS

Go clients (agents) can pin a self-signed certificate, so agent traffic is always encrypted and verified. Browsers cannot pin, so there are three options for surfaces:

1. **Plain HTTP on the LAN.** The Node prototype did this, and the Go version does too for now. It's simple, but anyone on the network can read the traffic.
2. **Self-signed HTTPS.** The tablet shows a certificate warning once, which the user accepts.
3. **A real certificate.** Tailscale (`tailscale cert`) or the owner's own domain.

The default is option 2, and option 3 is documented. This is still an open question (see the end of this document).

## Network access

TabletDeck is for internal networks only. It never opens ports on the router (no UPnP), never registers with a relay or cloud service, and refuses connections from outside the networks the owner allows. Tokens are still required on top of this: a network check says *where* a request may come from, a token says *who* it is.

### Settings

The admin app has a **Network** page with these settings. They are only editable on the machine itself (the admin UI is on `127.0.0.1`), so a wrong setting can't lock the owner out.

| Setting | Default | Notes |
|---|---|---|
| Listen on | All interfaces with a private address | Pick interfaces by name (`en0`, `Ethernet`, `tailscale0`). Interfaces added later are not used until selected. |
| Allowed networks for surfaces | The subnets of the selected interfaces | A "current networks" switch plus a list where the owner adds other networks (another VLAN, a VPN subnet) with **Add network**. Each entry has a name and a CIDR, for example *Office VLAN* `192.168.50.0/24`. |
| Allowed networks for agents | Same as surfaces | Separate list, so agents on a server VLAN can connect while tablets on that VLAN cannot. |
| Maintenance page access | `127.0.0.1` only | Optional CIDR list for opening an agent's page to the LAN. |
| Allow public addresses | Off | When off, any address outside the private ranges (`10/8`, `172.16/12`, `192.168/16`, `100.64/10`, `fc00::/7`, `fe80::/10`) is refused even if it is in a list. Turning it on shows a warning. |
| Trusted reverse proxy | None | Only when set does the hub read `X-Forwarded-For`. Otherwise the TCP peer address is used. |

Loopback (`127.0.0.1`, `::1`) is always allowed.

### Enforcement

- The check runs right after the TCP connection is accepted, before the TLS handshake or any HTTP parsing. Refused connections are closed with no response, so a scan from a blocked network sees nothing.
- It applies to every listener: surface UI, agent WebSocket, maintenance pages, pairing.
- Agents check the other direction too. An agent only connects to a hub address inside its own allowed list, so a changed DNS name can't send it somewhere else.
- When the machine joins a new network (for example a laptop on hotel Wi-Fi), nothing new is allowed automatically. The admin app shows "New network detected: 10.0.5.0/24. Allow?".
- Refused attempts are counted per source and shown on the Network page, with the last 100 entries in the log.
- Discovery (mDNS, so tablets can find the hub by name) is off by default and, when on, only announces on the selected interfaces.

Integrations are covered separately: each one declares the hosts it talks to in its manifest (`permissions.network`), and the hub blocks anything else.

## Protocol

Agent to hub and surface to hub use WebSocket with JSON messages. Every message has a `type` and an `id`; replies carry the request `id`.

```json
{ "type": "stats",          "machine": "win-pc", "cpu": 12.5, "mem": { "used": 8123456512, "total": 34359738368 } }
{ "type": "action.request", "id": "a91", "machine": "win-pc", "action": "service.restart", "args": { "name": "Spooler" } }
{ "type": "action.result",  "id": "a91", "ok": true }
{ "type": "event",          "machine": "win-pc", "level": "warn", "text": "Disk C: below 10% free" }
```

REST endpoints cover what doesn't need to be live: pairing, config, app icons. The message schema is versioned (`"v": 1` in the hello message) so old agents keep working with a newer hub.

## Actions

Actions are a fixed catalogue implemented per OS. Arguments are validated against a schema. Nothing a surface sends is passed to a shell.

| Action | Windows | macOS | Linux |
|---|---|---|---|
| `app.open` | `ShellExecute` | `open -b <bundle id>` | `gtk-launch` / `xdg-open` |
| `app.list` (installed, with icons) | Start menu shortcuts | `/Applications`, Spotlight | `.desktop` files |
| `window.move` (to a display) | `SetWindowPos` | System Events (Accessibility) | `wmctrl` on X11; limited on Wayland |
| `display.list` | `EnumDisplayMonitors` | `NSScreen` | `xrandr` / compositor |
| `session.lock` | `LockWorkStation` | `pmset displaysleepnow` | `loginctl lock-session` |
| `power.sleep` / `restart` / `shutdown` | `shutdown.exe`, `SetSuspendState` | `pmset`, System Events | `systemctl` |
| `audio.volume` / `mute` / `mic` | Core Audio API | AppleScript | `wpctl` / `pactl` |
| `media.key` | `SendInput` | NSEvent media keys | `playerctl` |
| `service.list` / `restart` | Service Control Manager | `launchctl` | `systemctl` |
| `updates.status` | Windows Update Agent COM API | `softwareupdate -l` | apt / dnf, by distribution |
| `logs.errors` | Event Log (`wevtapi`) | `log show` | `journalctl -p err` |
| `cleanup.temp` | `%TEMP%`, Windows temp folder | user caches | `/tmp`, user caches |

Two action types are **off by default** and are enabled per machine in the admin app: `shell` (run a command the owner wrote in the config) and `script` (run a script file). Restart and shutdown always ask for confirmation on the tablet. Every action is written to the action log with the surface, the machine and the result.

## Integrations

An integration adds actions, widgets, or both. Some are built into the binary:

- HTTP request / webhook (call any URL, show a JSON value as a widget)
- MQTT (publish on press, subscribe for widgets)
- Home Assistant
- OBS Studio (obs-websocket)

External integrations are separate executables, in any language, that talk JSON over stdin/stdout. Each has a manifest:

```yaml
id: github-actions
name: GitHub Actions
version: 0.1.0
command: ./github-actions          # started by the hub
settings:
  - { key: token, type: secret, label: Personal access token }
  - { key: repo,  type: string, label: owner/repo }
actions:
  - { id: rerun-failed, label: Re-run failed jobs }
widgets:
  - { id: last-run, label: Last workflow run, refresh: 60s }
permissions:
  network: [api.github.com]
```

The admin app shows the manifest's permissions before an integration is enabled. Secrets are stored encrypted in the hub database and are never sent to surfaces.

## Notifications

Alerts come from rules the owner sets in the admin app, from integrations, and from agents:

- machine offline for more than N minutes
- CPU above N% for N minutes
- disk free below N%
- a watched service stopped
- updates pending for more than N days

Each rule picks one or more destinations:

- banner on chosen surfaces
- desktop notification on chosen machines
- [ntfy](https://ntfy.sh) topic
- generic webhook (covers Discord, Slack, Teams incoming webhooks)

Alerts have a cooldown so a flapping service doesn't send fifty messages.

## Security summary

- Separate, revocable credentials for each surface and each agent. Only hashes are stored.
- Pairing secrets expire after 5 minutes, work once, and need approval in the admin app.
- Agents dial out and pin the hub's certificate.
- Connections are accepted only from allowed networks, checked before TLS; public addresses are refused by default.
- The admin UI listens only on `127.0.0.1`.
- Fixed action catalogue with validated arguments. `shell` and `script` are opt-in per machine.
- Permissions are checked by the hub for every request, per surface and per machine.
- Rate limiting on pairing and authentication.
- An action log that the tablet cannot clear.
- `SECURITY.md` describes how to report a vulnerability privately.

## Repository layout

```
cmd/tabletdeck/        main: subcommands hub, agent, session, enroll, install
internal/hub/          pairing, config store, WebSocket fan-out, alert rules
internal/agent/        stats, action dispatch, hub connection
internal/platform/     per-OS code: darwin/, windows/, linux/ (build tags)
internal/integrations/ built-in integrations and the external plugin runner
internal/protocol/     message types shared by hub and agent
web/surface/           tablet UI
web/admin/             admin UI
desktop/               Wails wrapper and tray
docs/                  install, pairing, writing an integration
```

Install as a service with `tabletdeck install --role agent` (or `hub`, or both). It registers a Windows service plus a login task for the session process, a systemd unit, or a launchd agent.

## Release and packaging

The project has no budget, so everything here uses free services: GitHub Actions (free for public repositories), the open-source edition of GoReleaser, GitHub Releases, a Homebrew tap and a Scoop bucket (both are just GitHub repositories), and the GitHub Container Registry for the hub's Docker image.

- GoReleaser in GitHub Actions builds every OS and architecture from one workflow on each tag.
- Published as: GitHub Releases, a Homebrew tap, a Scoop bucket, a winget manifest, `.deb`/`.rpm`, and a Docker image for the hub.

### Unsigned binaries

Builds are not signed with a paid certificate. That matters only when a file is downloaded through a browser, because browsers mark downloads so the OS checks them:

| Install method | macOS | Windows |
|---|---|---|
| Homebrew formula / Scoop / winget | Runs normally | Runs normally |
| `curl … \| sh` or PowerShell install script | Runs normally | Runs normally |
| `go install` (builds locally) | Runs normally | Runs normally |
| Downloaded in a browser | Blocked until allowed in System Settings → Privacy & Security → Open Anyway | SmartScreen warning: More info → Run anyway |

The README leads with the package-manager and script installs and explains the browser case. Go already gives macOS binaries the ad-hoc signature Apple Silicon requires, at no cost.

The desktop app is a `.app` bundle on macOS. Through a Homebrew cask it will hit the Gatekeeper prompt once, so the docs show the "Open Anyway" step with a screenshot.

If the project grows, [SignPath Foundation](https://signpath.org) signs Windows builds for open-source projects for free after an application. Apple has no free equivalent for notarization.

## Roadmap

1. **Core.** Hub and agent in Go, with the same features as the Node prototype on macOS. Surface UI ported, WebSocket instead of polling, QR pairing.
2. **Windows.** Agent and session process, maintenance page, services, event log errors, update status, window placement.
3. **Desktop app.** Admin UI in Wails with tray icon, machine enrollment, surface modes, button editor with installed-app picker.
4. **Notifications and integrations.** Alert rules, ntfy and webhook destinations, HTTP/MQTT/Home Assistant/OBS, external plugin runner.
5. **Linux and packaging.** Linux agent, Docker hub image, signed releases, docs.

## Open questions

- **Name.** "TabletDeck" may already be taken. Check GitHub and the package registries before publishing.
- **License.** Decided: MIT.
- **Wails version.** Wails v3 has a built-in tray and multiple windows, but check whether it has reached a stable release. Wails v2 is stable but needs a separate tray library, which conflicts with the macOS main thread.
- **Frontend framework** for the admin UI. The surface UI can stay plain JavaScript. The admin UI has forms and editors, so Svelte or Preact (built with Vite, embedded in the binary) would make it easier to maintain.
- **Default for tablet traffic.** Self-signed HTTPS with a one-time warning, or plain HTTP on the LAN with a clear notice in the admin app.
