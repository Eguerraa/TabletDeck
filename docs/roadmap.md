# Roadmap

This list came from five research passes in December 2026 (smart home and media, homelab and IT monitoring, desk productivity, competing products, machine maintenance). Effort is S, M or L. Items marked *unverified* rest on details that still need checking against the official docs before they are built.

Every add-on follows the same rules: local network only, no paid services, no required cloud account (optional cloud is labelled), secrets stay on the hub and never reach a tablet, and destructive actions ask for confirmation.

## Phase 1: core features (done)

These make every later add-on better, so they come first.

| Feature | Notes | Effort | Status |
|---|---|---|---|
| Variables | Live values from machines (`local.cpu`) and integrations (`check.nas.up`) | M | done |
| Live button state | Labels with `{variables}`, and rules that change colour, icon or label (`{local.cpu} > 90`) | M | done |
| Tap, double-tap, hold | A different action for each gesture | S | done |
| Multi-action buttons | A sequence of actions with optional delays | S | done |
| Integration framework | Built-in integrations with their own settings, actions and variables; secrets in a separate file on the hub | M | done |
| Up/down checks | HTTP, TCP port; latency and TLS days left | S | done |
| Wake-on-LAN | Magic packet sent by the hub | S | done |
| Alerts | Thresholds with a duration ("CPU over 90% for 5 min"), sent to ntfy or a webhook, with history | M | done |
| Wall-panel mode | Dim or clock screensaver, folders, tappable page bar | S | done |
| Automatic page switching | Follow the app in front on the controlled machine | S–M | done |

## Phase 2: integrations (done)

| Integration | Why | Effort | Status |
|---|---|---|---|
| Home Assistant | Reaches Hue, Sonos, Chromecast, Spotify and the rest through HA | M | done (tested against a protocol fake) |
| Next meeting with Join | ICS link read on the hub, works with any calendar | M | done |
| Window layout presets | Save and restore window positions across monitors | M | done (needs Accessibility) |
| OBS Studio | obs-websocket v5 | M | done (tested against a protocol fake) |
| Docker | Through each machine's agent, local socket only | S–M | done (macOS/Linux; Windows later) |
| Proxmox VE | Scoped API token, pinned certificate | M | done (tested against a fake) |

## Phase 3: quick wins (done)

| Item | How | Status |
|---|---|---|
| Run a Shortcut | New "Run a Shortcut" action; the editor lists the machine's Shortcuts. A one-step "Set Focus" Shortcut toggles a Focus mode. Follows the scripts switch. | done (list tested live) |
| Snippet buttons | New "Type a snippet" action: paste (via the clipboard) or type key by key | done (not tried live) |
| Focus timer (Pomodoro) | Hub-side countdown with work/break cycles and a plain timer | done (tested live) |
| World clocks | IANA time zones, offsets, hour for conditions | done (tested live) |
| Weather | Open-Meteo, free and keyless; city or coordinates; marked as contacting the internet | done (tested live) |
| MQTT | Subscriptions to variables (with a JSON field), publish action | done (tested against an in-process broker) |
| Elgato Key Light, WLED | Local HTTP APIs: on/off, brightness, colour temperature, WLED presets | done (tested against fakes) |
| Pi-hole, AdGuard Home | Stats and "pause blocking for N minutes"; Pi-hole v6 API only | done (tested against fakes) |
| UPS (NUT) | Plain-text NUT protocol: charge, runtime, on battery | done (tested against a fake) |
| Uptime Kuma | Public status page JSON | done (tested against a fake) |
| Jellyfin | Now playing and play/pause/next/stop | done (tested against a fake) |
| VLC, mpv | VLC web interface; mpv JSON IPC socket on the hub's machine | done (tested against fakes) |
| GitHub Actions, GitLab CI | Latest run per repo/branch; "open the latest run" | done (tested against fakes) |

None of the device and service integrations has been tried against real hardware or servers yet.

## Mirroring (prototype, macOS and Windows)

Stream one window or a whole screen to the tablet, with sound, and control it by touch and keyboard. A Swift helper (`helpers/mirror`) captures with ScreenCaptureKit, encodes H.264 on the GPU and Opus with AudioToolbox, and posts mouse and keyboard events. The agent wraps the stream in WebRTC (pion); the hub only relays the offer and answer. Off by default (`allowMirror`).

The tablet browser (Brave, Chrome, Edge or Chromium in its own profile, controlled over a DevTools pipe) gives control without touching the Mac's pointer or front app. Sending mouse events to a background app's process was tried and doesn't work: macOS still moves the pointer and apps ignore the clicks.

Done since: a quality setting, the external screen, and Windows (whole screens and the external screen, through DXGI Desktop Duplication). Next: pinch to zoom, the Mac's own speakers muted while the sound plays on the tablet, sound and single windows on Windows, then Linux (PipeWire portal).

## Dashboard (done, macOS)

A desk screen like a stream-deck LCD: clock, next meeting with Join, today's and tomorrow's agenda (Calendar app through EventKit plus ICS feeds), now playing from Spotify or Music with controls, and media keys for other players. Browser tabs (YouTube and the like) are read over AppleScript, because macOS 15.4 closed the system "now playing" API to other apps. Weather and unread counts are there now. Windows music now comes from its media controls (SMTC), which covers Spotify, every browser and most players; a Windows or Linux hub reads the calendar from a Mac agent. Not yet: Firefox on the Mac, and Linux music (MPRIS).

## Windows (agent, hub and installer done)

Done: the Windows agent (stats, apps, hotkeys, snippets, window layouts, volume, music through the media controls), a Windows hub, and an installer that sets the PC up as the hub or as an agent, with a tray icon. The Mac app can also run as an agent. Next: Docker buttons on Windows agents, and single-window mirroring and sound.

## Maintenance (planned)

Disk SMART health, OS updates with a reboot-required badge, power actions, Defender status, event log errors, allowlisted service restarts, winget updates, backup status. Windows temperatures only as an opt-in, because the usual driver is flagged by Defender.

## Not planned

- Spotify, Sonos and Plex as direct integrations: they need cloud accounts. Home Assistant covers them.
- Teams mute state: undocumented local API, possibly being retired.
- Mirroring system notifications: blocked by macOS and a privacy problem on a shared screen.
- Automatic temp-file cleanup: a bad rule deletes user data.
- TrueNAS: its REST API is being removed; revisit when the replacement settles.

## Second monitor (prototype, macOS)

Done: the tablet as an extended display over Wi-Fi, a virtual display on the Mac streamed through the mirroring pipeline at 60 fps, with adaptive bitrate, an unordered channel for pointer moves and a Quality switch (Full or Lighter) in the toolbar. Wi-Fi only for now. A USB mode (adb reverse, WebSocket transport, WebCodecs decoding on the tablet) is possible if Wi-Fi ever isn't enough. Next: a choice of scaling.
