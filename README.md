# TabletDeck

TabletDeck turns an old tablet into a desk screen and control deck for the computers on your home network. It shows a clock, your calendar, the weather and what's playing, plus stats for each machine and a grid of buttons that open apps, run scripts and control things like Home Assistant or OBS. You can also mirror a window from the Mac onto the tablet.

Everything runs on your own network. No account, no cloud service and nothing to pay for.

![Dashboard in landscape](docs/images/dashboard-landscape.jpg)

<p align="center"><img src="docs/images/dashboard-portrait.jpg" alt="Dashboard in portrait" width="360"></p>

<p align="center"><img src="docs/images/deck.jpg" alt="Deck view" width="49%"> <img src="docs/images/monitoring.jpg" alt="Monitoring view with three machines" width="49%"></p>

<p align="center"><img src="docs/images/external-screen.jpg" alt="Tablet as an external screen" width="49%"> <img src="docs/images/split.jpg" alt="Split view" width="49%"></p>

*The screenshots use sample data.*

## What it does

- **Dashboard.** A large clock, a bar showing your day, the next meeting with a countdown and a Join button, today's and tomorrow's agenda (the last two past events, the line for now, then the rest of the day), the weather for the next eight hours, and a music card for Spotify, Music or a YouTube/Spotify/SoundCloud tab, with cover art (or the live frame of a YouTube video), playback controls and system volume. The background and cards take their colours from the cover art, or from the current frame of a YouTube video. See [docs/dashboard.md](docs/dashboard.md).
- **Deck.** Pages of buttons that open apps, websites and folders, press hotkeys, run scripts, Shortcuts or AppleScript, or call an integration. A button can show live values (`CPU {local.cpu}%`), change colour on a condition, and do different things on tap, hold and double tap. See [docs/buttons.md](docs/buttons.md).
- **Monitoring.** CPU, memory, network, disk, battery, volume and top processes. With more than one machine connected, the Monitoring view shows a panel for each of them side by side, the hub first.
- **Several machines.** One computer runs the hub. Other computers run the agent and show up on the same tablet.
- **Integrations.** Home Assistant, MQTT, OBS Studio, Proxmox, Pi-hole, AdGuard Home, Uptime Kuma, up/down checks, Wake-on-LAN, calendars, weather, Elgato Key Light, WLED, Jellyfin, VLC, mpv, GitHub Actions, GitLab CI and more. See [docs/integrations.md](docs/integrations.md).
- **Alerts.** Rules such as "CPU above 90% for 5 minutes" that show a banner on the tablet or go to ntfy or a webhook.
- **External screen (macOS and Windows, experimental).** The tablet becomes an extra display for the computer over Wi-Fi: drag windows onto it and use them by touch. A Quality button switches between full sharpness and a lighter, faster stream while you use it.
- **Mirroring (macOS and Windows, experimental).** Show a whole screen (or, on a Mac, one window) on the tablet and control it by touch, or open a separate browser window that the tablet drives without taking over your mouse. See [docs/mirroring.md](docs/mirroring.md), and [docs/windows.md](docs/windows.md) to set up a Windows PC.

## Platform support

| | macOS | Windows | Linux |
|---|---|---|---|
| Hub | yes | yes, with an installer and tray icon (new, experimental) | yes, no desktop app |
| Desktop app as hub or agent (choose in the app or installer) | yes | yes | no |
| Agent: stats | yes | yes | yes |
| Agent: actions (apps, hotkeys, windows) | yes | yes | not yet |
| Dashboard music | yes (macOS 14+) | yes (Spotify, browsers and other players in Windows' media controls) | not yet |
| Dashboard calendar | yes (macOS 14+) | from a Mac agent, or calendar links | from a Mac agent, or calendar links |
| Dashboard unread counts | yes | no | no |
| Mirroring and external screen | yes (macOS 14+) | yes (whole screen) | no |

The tablet side is a web page, so any tablet or phone with a current browser works. It was built on an Android tablet in landscape.

## Quick start (macOS)

**Download:** get `TabletDeck-<version>-macos.dmg` from the [Releases page](https://github.com/Eguerraa/TabletDeck/releases), open it, drag TabletDeck onto Applications and open it from there. The builds aren't signed with an Apple certificate, so macOS asks you to allow it once; [docs/install.md](docs/install.md) shows how, and covers the Windows and Linux downloads too.

### The "unverified app" warning

The downloads aren't signed with an Apple or Microsoft certificate (those cost money every year), so the first launch shows a warning. This is the whole way past it:

- **Mac:** open TabletDeck from Applications. macOS says it can't check it for malicious software. Click **Done**, open **System Settings → Privacy & Security**, scroll down to the line about TabletDeck and click **Open Anyway**, then confirm with your password or Touch ID. Open TabletDeck again and it starts. You do this once.
- **Windows:** run the setup file. A blue "Windows protected your PC" box appears. Click **More info**, then **Run anyway**.

Every download is listed with its SHA-256 in `SHA256SUMS.txt` on the release page, and [docs/install.md](docs/install.md#checking-a-download) shows how to check yours. The code is all here, so you can also build it yourself.

**Or build it yourself:** you need [Go](https://go.dev/dl/) and the Xcode command line tools (`xcode-select --install`).

```bash
git clone https://github.com/Eguerraa/TabletDeck.git
cd TabletDeck
scripts/autostart.sh install
```

This builds everything into `bin/`, signs it, and installs a LaunchAgent so the hub starts at login. On first run it creates `hub.json` with a few sample pages. [docs/building.md](docs/building.md) covers building the release app, Windows and Linux.

Then:

1. Open the admin page on the Mac: from the TabletDeck app, or with `bin/tabletdeck admin --open` in a source checkout.
2. Click **Pair a device** and scan the QR code with the tablet, or open the address on the tablet and type the PIN.
3. On the tablet, add the page to the home screen (Chrome: ⋮ → Add to Home screen) or use a kiosk browser such as Fully Kiosk Browser.

[docs/getting-started.md](docs/getting-started.md) has the details: running by hand, the Mac app, adding other machines and the macOS permissions each feature needs.

## Security in short

- The hub only accepts connections from the local networks the Mac is on (or ones you add). Public addresses are refused before anything is read.
- The admin page only opens on the hub machine itself.
- Each tablet pairs with a one-time QR code or PIN and gets its own token, which you can revoke. Only token hashes are stored.
- Agents connect to the hub over TLS and pin its certificate.
- Passwords and tokens for integrations stay on the hub and are never sent to a tablet.
- Shell commands, scripts, Docker control and mirroring are off until you turn them on.
- Tablet traffic is plain HTTP, so use it on a network you trust (or over a VPN such as Tailscale).

More in [docs/security.md](docs/security.md).

## Documentation

Using it:

- [Installing a release](docs/install.md)
- [Getting started](docs/getting-started.md)
- [Building from source](docs/building.md)
- [Setting up the tablet](docs/tablet-setup.md)
- [Dashboard](docs/dashboard.md)
- [Buttons and pages](docs/buttons.md)
- [Integrations and alerts](docs/integrations.md)
- [Several computers](docs/multiple-machines.md)
- [Installing the agent on Windows](docs/windows.md)
- [Mirroring and the tablet browser](docs/mirroring.md)
- [Configuration reference](docs/configuration.md)
- [Security](docs/security.md)
- [Troubleshooting](docs/troubleshooting.md)

Working on it:

- [How it works](docs/how-it-works.md)
- [Writing an integration](docs/writing-an-integration.md)
- [Contributing](CONTRIBUTING.md)
- [Roadmap](docs/roadmap.md), [changelog](CHANGELOG.md) and the original [design document](docs/design.md)

## Building and testing

```bash
go build -o bin/tabletdeck ./cmd/tabletdeck
go test ./...
```

Cross-compile the agent for another OS:

```bash
GOOS=windows GOARCH=amd64 go build -o bin/tabletdeck.exe ./cmd/tabletdeck
```

Releases are built by GitHub Actions when a version tag is pushed; versions are dates (`2026.12.1`). See [docs/building.md](docs/building.md#how-a-release-is-made).

## Status

This is a personal project that I use every day, shared as is. Expect rough edges, especially outside macOS. Issues and pull requests are welcome; see [CONTRIBUTING.md](CONTRIBUTING.md). Report security problems privately as described in [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
