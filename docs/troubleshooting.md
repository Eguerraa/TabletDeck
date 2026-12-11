# Troubleshooting

## Where the log is

- **Mac app:** `~/Library/Application Support/tabletdeck/hub.log`, or `agent.log` when the Mac is an agent. The menu bar icon's Show Hub Log (or Show Agent Log) opens it.
- **Windows app:** `%APPDATA%\tabletdeck\hub.log`, or `agent.log` when the PC is an agent. Right-click the tray icon, then Open hub log (or Open agent log).
- **Windows agent set up with install.ps1:** `%APPDATA%\tabletdeck\agent.log` (from this version on; run `install.ps1` again to add it to an existing agent).
- Started with `scripts/autostart.sh install`: `~/Library/Application Support/tabletdeck/hub.log`. Follow it with `scripts/autostart.sh logs`.
- Started by hand: the log goes to the terminal.

Most problems below leave a line in the log.

## The tablet can't reach the hub

- **Same network?** The hub only answers devices on the subnets the Mac is on (`"allowedNetworks": "auto"`). If the tablet is on another VLAN, a guest Wi-Fi or a VPN, add that subnet to `extraNetworks`. A refused device shows up in the log as `refused connection from …`.
- **Right address and port?** Use the Mac's local address and the surface port (4787 by default), for example `http://192.168.1.20:4787`. The admin page shows the address after you click Pair a device.
- **Firewall.** If the macOS firewall is on, allow incoming connections for `tabletdeck`.
- **Wi-Fi client isolation.** Some routers and most guest networks stop devices from talking to each other. Turn it off for the network the tablet uses.

## A computer keeps connecting and disconnecting

The hub's log repeats `agent "name" reconnected; dropping the old connection`, and the computer flickers between online and offline. Two agents with the same identity are running: each one connecting pushes the other off. This happens when the agent runs twice on one computer (for example one started by hand while the sign-in task also runs, or one left over from `install.ps1` next to the app's), or when `agent.json` was copied to a second computer.

- On Windows, the TabletDeck app stops any other agent before it starts its own. To check by hand, open Task Manager → Details, right-click a column heading → Select columns → Command line, and look for more than one `tabletdeck.exe` or `tabletdeck-hub.exe` whose command line has `agent`. End the extra one.
- On a Mac, check Activity Monitor for two `tabletdeck` agent processes.
- A copied `agent.json`: remove it on the second computer and add that computer to the hub as a new machine.

## The tablet shows it's disconnected

The dot next to the title turns grey while the tablet has no connection to the hub. It retries on its own every few seconds (at most 5 s apart), at once when the screen wakes up or the network comes back, and it drops a connection that has gone silent for 15 s. After the hub restarts, the tablet is back within a few seconds; if the hub was updated, the page reloads itself to the new version. If it stays grey, check that the hub is running (`scripts/autostart.sh logs`) and that the tablet is still on the same network.

## Pairing fails

- The QR code and PIN last 5 minutes and work once. After five wrong PINs from one address, that address can't use the PIN again for this offer, but scanning the QR code still works. Click Pair a device again for a new PIN.
- After 20 failed attempts in 10 minutes, the tablet's address is blocked for 10 minutes.

## "The admin page only opens on the hub machine itself"

That's on purpose. Open it on the computer that runs the hub, from the TabletDeck app or with `tabletdeck admin --open`.

## "Open the admin page from the TabletDeck app"

The admin page needs the admin token as well as being on the hub's computer, so a bookmark to `http://127.0.0.1:4787/admin/` shows this message. Open it from the app, or run `tabletdeck admin --open` for a link that works. If the TabletDeck app says the hub isn't running while it is, the app is older than the hub: update both.

## A permission keeps switching itself off

macOS ties Accessibility, Calendars, Automation and Screen Recording to the program's signature. If the build is signed ad hoc, every rebuild looks like a new program. Install a free "Apple Development" certificate from Xcode (Settings → Accounts, sign in with any Apple ID, then Manage Certificates → +) and run `scripts/autostart.sh install` again. `scripts/sign.sh` picks it up on its own.

If a permission was refused once, macOS won't ask again. Turn it on by hand in System Settings → Privacy & Security, then restart the hub.

## Dashboard

**No calendar events.** Check System Settings → Privacy & Security → Calendars → `tabletdeck`. The calendar helper needs macOS 14 and the `autostart.sh` build (a plain `go build` has no permission text). Events from ICS links need the Next meeting integration.

**No weather.** Add the Weather integration, enter a city and click Save. If the city isn't found, the integration shows an error in the admin page; try a larger nearby city or coordinates.

**Music shows a browser tab title but no progress, and the buttons don't act on the tab.** Turn on View → Developer → Allow JavaScript from Apple Events in that browser (Safari: enable the Develop menu in Settings → Advanced first). Without it, TabletDeck can only read the tab title and press the media keys.

**"Allow access to Spotify" (or Music, or a browser).** macOS refused Automation. Turn it on in System Settings → Privacy & Security → Automation → `tabletdeck`.

**No cover art.** Covers come only from the Spotify, YouTube, SoundCloud and Bandcamp image servers. Other sources show the placeholder.

## Buttons

**Nothing happens on a hotkey or window button.** These need Accessibility for `tabletdeck`.

**A shell, script or Docker button reports that it isn't allowed.** Those actions are off until the target machine allows them: `allowShell`, `allowScripts`, `allowDocker` under `localAgent` in `hub.json`, or in Security in the admin page. On another computer, set them in its `agent.json`.

**Media buttons do nothing.** The first press may trigger a macOS permission prompt on the Mac.

## Mirroring

**Black video.** Check Screen & System Audio Recording for `tabletdeck` and restart the hub after turning it on. Protected video (Netflix, Apple TV+) is always black.

**The list of windows is empty.** Mirroring is off until Allow mirroring is turned on in Security.

**Taps don't click.** Clicks and typing need Accessibility.

**"This version of macOS doesn't offer virtual displays".** The second monitor uses a CoreGraphics class that isn't in Apple's public SDK. If a macOS update removes or changes it, the second monitor stops working until TabletDeck is updated; window and screen mirroring still work.

**The second monitor lags.** Switch the toolbar's Quality button to Lighter. Put the tablet and the Mac on 5 GHz or 6 GHz Wi-Fi, not 2.4 GHz, and connect the Mac to the router by cable if you can. On a busy network the picture gets softer for a few seconds while the Mac lowers the bitrate; that's on purpose.

**Windows jumped back to the main screen.** Stopping the second monitor (or the hub restarting) removes the display, and macOS moves its windows to the remaining screens.

## Windows

- **"Windows protected your PC."** The installer and programs aren't signed with a Microsoft certificate. Click **More info**, then **Run anyway**.
- **The window is blank or says WebView2 is missing.** The app uses Microsoft Edge WebView2, which comes with Windows 11 and almost every Windows 10. Install the Evergreen runtime from Microsoft's WebView2 page and open TabletDeck again.
- **The tablet can't reach a Windows hub, or mirroring a PC stays black.** The installer's firewall rule only allows private networks. In Settings → Network & internet → your connection, set the network to **Private**.
- **The tray icon is missing.** It may be in the overflow area next to the clock (the ^ arrow); drag it out to keep it visible. TabletDeck starts at sign-in from the Run key the installer adds; open it from the Start menu if it isn't running.

## Integrations

**An integration shows an error.** The admin page shows the last error next to each integration. Check the address, then the token or password. For services with a self-signed certificate, enter its SHA-256 fingerprint. Switching to `http` is not needed.

## The hub won't start after editing hub.json

If `hub.json` has a mistake, the hub starts with the last version that loaded (`.hub.json.last-good`) and logs the error. Fix the file and it reloads on its own. Deleting `hub.json` makes the hub create a fresh one from the starter config on the next start.
