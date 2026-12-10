# Changelog

Notable changes, newest first. Versions are dates: `2026.12.1` is the first release of December 2026. A release's notes on GitHub come from its section here, so when making one, rename **Unreleased** to the version number.

## Unreleased

### Windows
- A Windows app for running the hub on a PC: `TabletDeck-<version>-windows-setup.exe` installs the hub, the admin window and a tray icon. On first launch it sets the hub to start at sign-in. The tray menu opens the admin page, pairs a device, starts and stops the hub and opens its log. Dashboard music, calendar and button actions such as opening apps still need a Mac agent.
- `tabletdeck hub` and `tabletdeck agent` take `--log FILE`, for runs without a terminal.

## 2026.12.1

First public version.

### Releases
- Ready-made downloads for macOS (one app with the hub and helpers, Apple silicon and Intel), Windows (the agent with an install script) and Linux, built by GitHub Actions from a version tag. Not signed with an Apple or Microsoft certificate; docs/install.md explains how to open them and docs/building.md how to build them yourself.

### Tablet
- A quiet "instrument" look for the tablet and the admin page: black, thin dividing lines and one accent colour taken from what's playing. On the Dashboard, a slow glow in the colours of the cover moves behind the content.
- A Screen menu in the top bar: External screen (the tablet as a second monitor) or Mirror apps.
- Drag or tap the music progress bar to jump in the track.
- Unread counts from Outlook, Mail, Teams, Slack and other chat apps on the Dashboard (from their Dock badges); tap to open the app.
- Windows: mirroring a whole screen and the external screen from a Windows PC (DXGI capture, hardware H.264, the Virtual Display Driver for the extra monitor), with the same Quality toggle, connection details and pointer handling as on a Mac. Setup in docs/windows.md.
- Monitoring shows every connected computer at once, one panel each, the hub first.
- The Screen menu lists the connected computers, so you can choose the Mac or the Windows PC right there.
- External screen: the Mac's pointer is drawn by the tablet from its position, without the video's delay; one finger works like a mouse, two fingers scroll; a connection details panel.
- Dashboard view: clock, day bar, next meeting with a Join button, agenda, weather with an hourly forecast, and a music card with cover art, playback controls and system volume. Covers from the Music app, read locally, or found on iTunes Search for streamed tracks. Live frames for YouTube videos. Colours follow the cover or the video.
- Split, Monitoring (machine stats) and Deck views; wall-panel screensaver; folders and automatic page switching.

### Buttons
- Actions for apps, URLs, folders, hotkeys, Shortcuts, snippets, AppleScript, scripts, shell commands, Docker, integrations, pages and window layouts.
- Live values in labels, state rules, sequences with delays, hold and double-tap gestures.

### Integrations and alerts
- Up/down checks, Wake-on-LAN, Home Assistant, MQTT, OBS Studio, Proxmox VE, Pi-hole, AdGuard Home, Network UPS Tools, Uptime Kuma, calendars (ICS), Open-Meteo weather, world clocks, focus timer, Elgato Key Light, WLED, Jellyfin, VLC, mpv, GitHub Actions and GitLab CI.
- Alert rules to the tablet, ntfy or webhooks.

### Machines
- Hub with a built-in agent for its own computer; standalone agents with TLS and certificate pinning. Stats on macOS, Windows and Linux; actions on macOS.

### macOS
- Calendar and now-playing helpers.
- Window and screen mirroring, and a tablet-driven browser (experimental).
- The tablet as a second monitor over Wi-Fi (experimental): 60 fps, adaptive bitrate, and a Quality switch (Full or Lighter) in the mirroring toolbar that changes size without stopping.
- Mac admin app with a menu bar icon.
