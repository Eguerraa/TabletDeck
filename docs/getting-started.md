# Getting started

TabletDeck has three parts:

- the **hub**, which serves the tablet page and the admin page and keeps the configuration;
- the **agent**, which reports a computer's stats and runs its button actions (the hub has one built in for its own machine);
- the **surface**, which is whatever tablet, phone or browser you pair.

All three come from one binary, `tabletdeck`.

This page sets TabletDeck up from the source folder. To use a downloaded release instead, see [Installing a release](install.md); the pairing and permissions sections below apply to both.

## Requirements

- macOS 12 or later for the hub. The calendar, music and mirroring helpers need macOS 14 or later.
- [Go](https://go.dev/dl/), at the version in `go.mod` or later.
- Xcode command line tools (`xcode-select --install`) to build the Swift helpers.

## Install and start at login

```bash
scripts/autostart.sh install
```

This builds `bin/tabletdeck` and the two Swift helpers (`bin/tabletdeck-calendar`, `bin/tabletdeck-mirror`), signs them, and installs a LaunchAgent that starts the hub at login and restarts it if it stops. The hub reads `hub.json` in the project folder and keeps its state (paired devices, agents, certificate, secrets) in `~/Library/Application Support/tabletdeck`.

```bash
scripts/autostart.sh logs        # follow the log
scripts/autostart.sh uninstall   # stop and remove the LaunchAgent
```

Run the same `install` command again after pulling changes.

## Run by hand

```bash
go build -o bin/tabletdeck ./cmd/tabletdeck
./bin/tabletdeck hub
```

Options: `--config` (default `hub.json`) and `--data` (default: your user config folder). If `hub.json` does not exist, the hub creates it from [internal/config/starter.json](../internal/config/starter.json).

A hand-built binary has no calendar permission text inside it, so the Dashboard calendar only works with the `autostart.sh` build.

## The Mac app

```bash
scripts/build-mac-app.sh
```

This builds `TabletDeck.app` and installs it in /Applications. (`--release` builds the self-contained app that releases use instead; see [Building from source](building.md).) It opens the admin page in its own window, adds a menu bar icon, and offers to start the hub if it isn't running. Closing the app leaves the hub running.

## Pair a tablet

1. Open the admin page on the hub machine: from the TabletDeck app, or with `tabletdeck admin --open` from a source checkout. It refuses connections from anywhere else, and needs the admin link the app and that command give you.
2. Click **Pair a device**. A QR code and a 6-digit PIN appear, valid for 5 minutes.
3. Scan the QR code with the tablet, or open `http://<hub address>:4787` on the tablet and type the PIN.

From a terminal, `./bin/tabletdeck pair` prints the same QR code and PIN.

For browser settings, keeping the screen on and mounting, see [Setting up the tablet](tablet-setup.md).

The top bar has four views: **Dashboard** (clock, calendar, weather and music), **Split** (Monitoring and Deck side by side), **Monitoring** (machine stats) and **Deck** (buttons). The **Screen** menu next to them opens the second monitor or the list of apps to mirror. Pick the default view in the admin page under General → Layout.

## Add another computer

1. In the admin page, click **Add a machine**. It shows a one-time enrollment command.
2. Build or copy `tabletdeck` to the other computer and run that command there (`tabletdeck agent enroll …`). The agent saves the hub's certificate fingerprint and refuses any other certificate afterwards.
3. Run `tabletdeck agent` on that computer.

Its stats appear on the tablet, and buttons can target it with `"machine": "<agent name>"`. [Several computers](multiple-machines.md) covers starting the agent at login and what works on Windows and Linux.

## macOS permissions

Each feature asks for what it needs the first time. If you miss a prompt, turn it on in System Settings → Privacy & Security.

| Feature | Permission |
|---|---|
| Hotkeys, moving windows, window layouts, clicks and typing while mirroring | Accessibility → `tabletdeck` |
| Dashboard calendar | Calendars → `tabletdeck` |
| Dashboard music (Spotify, Music, browsers) | Automation → `tabletdeck` → each app |
| Mirroring and second monitor | Screen & System Audio Recording → `tabletdeck` (restart the hub afterwards) |
| Media keys, screenshots | asked on first use |

macOS ties these permissions to the program's signature. `scripts/sign.sh` signs with the first code-signing identity in your keychain, so they survive rebuilds. A free "Apple Development" certificate from Xcode (sign in with any Apple ID) is enough; set `TABLETDECK_SIGN_ID` to choose one. Without a certificate, builds are signed ad hoc and you have to turn the permissions on again after every rebuild.

## Configuration

Most things are set in the admin page, which writes `hub.json` ([reference](configuration.md)). You can also edit the file by hand; the hub reloads it when it changes. If the file is broken when the hub starts, it uses the last version that loaded (`.hub.json.last-good`) and says so in the log.
