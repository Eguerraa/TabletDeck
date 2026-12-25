# Changelog

Notable changes, newest first. Versions are dates: `2026.12.1` is the first release of December 2026. A release's notes on GitHub come from its section here, so when making one, rename **Unreleased** to the version number.

## Unreleased

### Install
- Every download now comes with a build attestation, so `gh attestation verify <file> --repo Eguerraa/TabletDeck` can show it was built by this repository's release workflow and not swapped afterwards. [Installing a release](docs/install.md#checking-a-download) has the details. Before publishing, the release workflow also runs the hub and agent it built and checks the others are built for the right processors, and builds with fixed versions of its tools. (#79, #80, #81)

### Calendar
- Extra dates added to a meeting series (RDATE) now show up. They were left out, and so was every date after the first of a meeting set up only with a list of dates.
- When one meeting of a series is moved with "this and all following" (RANGE=THISANDFUTURE), the later meetings now move too and take the new title. Before, only that one meeting moved.
- Deleted meetings in a series no longer come back when the feed lists a deleted date in a form the hub couldn't read. One such date used to bring back every deleted meeting in that series.
- A meeting that is in two of your calendars, such as an invite in both the work and the personal one, now counts once in the meetings left today and shows once. It's taken as the same meeting when it starts at the same time and has the same invite ID or the same title. If only one copy has the video link, the link is kept. (#66)

### Alerts
- Restarting the hub no longer sends every alert that is still true a second time. The hub now remembers which alerts are firing, and when each was last sent, in `alerts-state.json` in its data folder. An alert that cleared while the hub was off sends its "back to normal" message after the restart. While the hub waits for the network after a reboot, an alert that was firing gives its value 10 more minutes to come back before it counts as over. (#63)

### Integrations
- After a failed update an integration now tries again after 10 seconds, then 30 seconds, then a minute, waiting longer each time up to its normal interval. Before, it waited the whole interval, so a hub that started before the network was up showed no weather for 15 minutes. This covers the calendar and Proxmox too. A refused request, such as a wrong token or a rate limit, still waits the whole interval. (#67)

### Up/down checks
- A check that is down now says why in `<name>.error`, for example `connection refused`, `timed out`, `unknown host name` or `HTTP 503`, so a button or an alert can show it. It's empty while the check is up. An address with no port that isn't a web address now says so instead of failing quietly. (#68)
- Two targets whose names become the same variable, such as "My NAS" and "my-nas", overwrote each other's values. Saving them is now refused with a message naming both. A hub.json edited by hand still runs the first of the two and shows the problem under Integrations, and the admin page won't save other changes until the names are fixed. (#68)

### Dashboard
- The Dashboard can be changed on the tablet itself. Tap the pencil (or press and hold an empty spot) to remove cards, change their size, drag them around and add new ones: machine cards (CPU, memory, disk, network, battery, audio, top processes), a single value such as a check that's up or down, and buttons from the deck. Each tablet keeps its own layout on the hub. A newly paired tablet can copy another tablet's layout, including one that was unpaired in the last 90 days. [The Dashboard guide](docs/dashboard.md#changing-whats-on-it) has the details.

### Hub
- The Dashboard no longer waits on app icons and music covers. The hub now fetches them in the background and sends them with the next update, downloads each cover once even when two tablets ask for it, and waits a minute before trying an icon, or 5 minutes before trying a cover, that failed again. Before, each app whose icon couldn't be read held up every Dashboard update for up to 5 seconds. (#26)
- Answers to a tablet's button presses and Dashboard requests are no longer lost when the tablet is slow to read. Only the live stats are dropped now; an answer waits up to 10 seconds for room. One tablet can have at most 8 requests running at once; a ninth gets a "busy" answer straight away. (#27)
- A request to the hub's own machine now stops waiting when the tablet disconnects. Before, the hub waited for the program it ran to finish, up to two and a half minutes for the calendar. (#28)
- Removing an agent now removes its variables, so its name leaves the variable picker, and the Dashboard forgets its music and icons. (#29)
- After 20 failed sign-ins or PIN tries, an address is now blocked for 10 minutes from the 20th try, as the troubleshooting guide says. Before, the block ended 10 minutes after the first try. Unused agent codes and old failure counts are now cleared from memory. (#30)

### Settings page
- Decks can now be built with the keyboard. The buttons on the Deck page and **+ Add button** can be reached with Tab and opened with Enter or Space, and Alt with the left or right arrow key moves a button. The **Move** buttons keep the focus, so they can be pressed several times in a row. (#56)

## 2026.12.5

### Security
- A tablet's token worked until the tablet was removed, so one copied from the network (the tablet port is plain HTTP) worked for good. The token now changes every time the tablet connects and every 6 hours while it stays connected, the old one stops working as soon as the tablet has saved the new one, and a tablet that hasn't connected for 30 days is unpaired. Open tablets pick this up on their own when the hub is updated. (GHSA-44v5-2q4p-2w3r)

### Install
- The README shows the exact clicks past the Mac and Windows warnings for the unsigned downloads.

### Calendar
- Outlook meetings in a time zone Outlook calls "Customized Time Zone" no longer disappear. The hub now reads the zone's rules from the feed, so these meetings show at the right time, daylight saving included, and cancelled or moved occurrences in them are handled again. A zone that can't be read at all is taken as this computer's time instead of dropping the meeting. (#64)

## 2026.12.4

### Security
- `open_path` ran programs, scripts, shortcuts, aliases, installers and files on network shares, and `open_app` or a hotkey's app given as a path started that program, without `allowShell`. Without `allowShell`, `open_path` now opens only folders and known document, media and archive types, by full path or `~/`, and apps open by name. If a button opens a program by its path, turn on `allowShell` for that computer or use the app's name. (GHSA-863x-gq25-hmpx)

### Tablet
- Full screen on iPhone. Safari on iPhone can't put a web page in full screen, so the button now says how to add TabletDeck to the Home Screen, where it opens without Safari's bars. The Home Screen copy needs pairing once more, with the PIN. On older iPads the button now works too. Banners and messages stay clear of the iPhone's clock and home bar.

### Install
- `scripts/autostart.sh install` on a Mac without Go or the Xcode command line tools now says what's missing and points to the ready-made app, instead of stopping at `go: command not found`.

## 2026.12.3

### Security
- A tablet could ask the hub to open an app by any name that started like a mail or chat app, and a Windows agent would run a name with a path in it as a program. The hub now opens only an app it listed itself in that computer's unread row, exactly as listed. (GHSA-pmm9-6vfm-x7c9)
- Errors no longer quote secret links. When a calendar feed, webhook or ntfy alert failed, Go's error repeated the whole address, so a private calendar link could show on the tablet or in the admin page, and webhook tokens went into the log and the alert history. Addresses in errors now keep only the server name. (GHSA-xmfw-j8w4-rc89)
- Anyone on the network could cancel a pairing offer with five wrong PINs, or have a web page in someone's browser do it. Now only wrong PINs count, per address (5 each; 30 in all end the PIN), the QR code keeps working whatever happens to the PIN, requests with no PIN don't count, and pairing only accepts JSON. (GHSA-69f9-4fpv-7jfv)
- The admin page needs an admin token as well as being on the hub's computer. Other programs and users on that computer, and the tablet browser (which runs there), could otherwise change the configuration, for example turn on shell actions. The TabletDeck app opens the page with the token; from a source checkout, `tabletdeck admin` prints a link with it (`--open` opens it). Update the app and the hub together. (GHSA-h2gm-jxq9-8c99, GHSA-485j-p92j-w2rj)
- docs/security.md now says plainly that `allowMirror` lets the tablet see and control that computer's screen.

### Dashboard
- The music card no longer empties for a moment between songs. During an Apple Music AutoMix or a Spotify crossfade the player briefly reports no track, and a read of the computer's players can stall; the card now keeps the last track for up to 10 s in the first case and 30 s in the second. Pausing still shows at once.

### Tablet
- An offline computer no longer shows its last CPU, memory and network figures as if they were live. (#45)
- After the tablet wakes, a dead connection is noticed at once, so the first taps don't wait up to 20 s. (#46)
- The Monitoring cards aren't rebuilt while they're hidden in the Dashboard or Deck view, and a card is only redrawn when it changed. (#48)
- A computer connecting or disconnecting no longer rebuilds the Deck: a confirm button keeps waiting for its second tap, and app icons don't reload. (#49)
- A confirm button's "tap again" lasts its full 2.5 s every time. (#50)

### Alerts
- A value hovering around an alert's limit sends one alert and one "Back to normal", not a "Back to normal" every few seconds while the cooldown holds the next alert back. (#61)
- A variable that's missing for a moment, for example while an integration restarts after you save its settings, no longer counts as "Back to normal". If it stays missing (the integration was removed, the computer is offline), the alert ends after its delay plus 2 minutes instead of firing forever. (#62)

### Releases
- A release stops instead of publishing without notes when CHANGELOG.md has no section for its version, and the version reaches the build scripts through the environment. (#82)

### Docs
- Troubleshooting covers Windows (logs, SmartScreen, WebView2, private networks, the tray icon) and a computer that keeps connecting and disconnecting because two agents share one identity. (#88)
- The roadmap shows the Windows agent, hub and installer as done. (#87)
- An agent set up with `install.ps1` writes its log to `%APPDATA%\tabletdeck\agent.log`; before, the log went nowhere. Run `install.ps1` again to add it. (#88)
- The "What works where" table and the install pages match what Windows does now. (#85)
- The Mac uninstall steps also remove the agent. (#86)
- The Windows install steps no longer repeat step 4. (#89)

### Hub
- When an agent reconnects, the old connection closing no longer clears the new one's values or marks it offline, so button states don't flicker and alerts on `online` don't fire. (#22)
- A button press or Dashboard read waiting on an agent that drops fails at once ("that machine went offline") instead of after 30 s. (#23)
- Calls to an agent keep the caller's own deadline, so the first calendar read can wait for the permission prompt instead of being cut off at 30 s and started again. (#24)
- A failed background read keeps the last music a computer reported, so switching to it on the Dashboard doesn't show nothing. (#25)
- With allowed networks set to "auto", the hub checks the networks it's on every 30 s, so a hub that started before Wi-Fi was up, or a laptop that changed networks, lets its tablets in. (#31)

### Apps (hub or agent)
- **Hub or agent…** no longer jumps back to the admin page after 3 seconds on a running hub, so the choice can be made. (#32)
- **Connect to a different hub** checks the new code before stopping the agent that works, so a wrong or expired code leaves it running. (#33)
- On the agent page, the actions are disabled while a step runs, instead of silently doing nothing. Open agent log stays available. (#34)
- Choosing **As an agent** on a computer that was connected before asks first, naming that hub, and offers to connect to a different one. The question, and the one before switching back to the hub, now show on the Mac too, where the app's web view ignored JavaScript confirm dialogs. (#35)
- Mac agent mode: restarting the agent or switching mirroring no longer fails with launchctl error 5. (#38)
- Mac agent mode: an agent removed in the hub, or not enrolled, stops instead of restarting every 10 s, and agent.log starts over once it passes 10 MB when the agent starts. (#39)
- The Mac app says it needs macOS 14, which its helpers do; on an older system the calendar error now says why. (#44)

### Development
- Pull requests and pushes to main run checks on Linux, Windows and macOS: `gofmt`, `go vet` and the tests (with the race detector on Linux). A release is published only when they pass. (#78)

### Windows
- The Windows agent no longer crashes after about an hour. It made a new Windows callback every time it listed windows or checked the app in front, and Go stops a program after about 2000; with a Store app such as Calculator in front that took about an hour. (#3)
- Hotkeys and layouts find minimized windows: a hotkey for a minimized app brings it back instead of opening a second copy, and a layout restores and places it. (#4)
- Paste snippets no longer fail now and then: the clipboard is opened, filled and closed on one Windows thread, and its memory is freed if Windows refuses it. (#5)
- Opening a program by its path no longer lists the Start menu first, and the list is read again at most once a minute, by one PowerShell at a time. (#8)
- The music card starts one helper process per poll: a track's cover is tried at most five times, at least 2 s apart. (#10)
- Calendar links with named time zones (TZID=Europe/Berlin and the like) work on a Windows hub: the program now carries its own time-zone data, since Windows has none unless Go is installed.
- A refused connection is recognised in Windows' wording too, so a closed VLC shows as closed and integration errors stay short.
- The tray icon comes back after Windows Explorer restarts. (#7)

## 2026.12.2

### Tablet
- Each computer's name has a small mark for its system (Apple, Windows or Linux) in the top bar, the Screen menu, Monitoring and the admin page's Machines list. The hub remembers each agent's system, so the mark stays while it's offline.
- Switching between computers in the top bar changes the Dashboard's music at once. The hub keeps the last reading of every connected computer while a Dashboard is open, and fetches their covers ahead of time.
- The Up next ring was wrong for meetings more than an hour away: it showed an almost empty ring and a decimal ("3.7 hours"). It now shows hours and minutes (3:42) on a 12-hour ring, and minutes on a 60-minute ring under an hour. During a meeting it shows the time left.

### Windows
- A Windows app: `TabletDeck-<version>-windows-setup.exe` installs TabletDeck as the hub or as an agent of a hub on another computer; the installer asks which. As the hub, it starts the hub at sign-in and shows the admin page. As an agent, you paste the command from the hub's Add a machine page and the window shows whether it's connected. The tray menu starts and stops it, opens its log, and switches between hub and agent.
- Buttons work on Windows: opening apps (by their Start menu name, with their icons), files and links, hotkeys (`cmd` becomes Ctrl), text snippets, media keys, volume and microphone, screen off, lock, screenshots, window layouts and opening an app on a chosen screen.
- Dashboard music on Windows, from Windows' media controls: Spotify, browser tabs, Media Player and most music apps, with cover art, controls and the system volume. A new helper, `tabletdeck-system.exe`, does this part.
- Monitoring shows top processes and the battery for Windows PCs.
- With the hub on Windows or Linux, the Dashboard calendar comes from a Mac agent; choose which under General → Dashboard calendar from. The admin page says "This PC" instead of "This Mac" on a Windows hub.
- `tabletdeck hub` and `tabletdeck agent` take `--log FILE`, for runs without a terminal.

### macOS
- The Mac app can be an agent too: it asks on first launch, and Hub or Agent… in the menu bar icon switches later.
- The Mac download is a disk image (`TabletDeck-<version>-macos.dmg`) instead of a zip: open it and drag TabletDeck onto the Applications shortcut. It has a short read-me with the steps to open an unsigned app.
- The app icon no longer has a white square behind its rounded corners, on Windows and on the Mac.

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
