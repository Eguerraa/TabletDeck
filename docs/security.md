# Security

TabletDeck is built for a home or office network. It never opens ports on the router, never registers with a relay or cloud service, and refuses connections from outside the networks you allow. The design is described in more depth in [design.md](design.md#pairing-and-authentication).

## Network access

- With `"allowedNetworks": "auto"` (the default) the hub accepts only the subnets the machine is on right now. Add other networks (a VLAN, a VPN subnet) in `extraNetworks`, for example `["192.168.50.0/24", "100.64.0.0/10"]`, or replace `"auto"` with a fixed list.
- Public addresses are refused unless `"allowPublic": true`.
- The check runs as soon as a connection is accepted, before anything is read, and refused attempts are logged.
- Loopback always works. The admin page only answers on `127.0.0.1` from the machine itself, so a wrong network setting can't lock you out.
- Being on the machine isn't enough for the admin page: it also needs the admin token, a random secret in `admin-token` in the hub's data folder, readable only by your user. The desktop app opens the page with it, and `tabletdeck admin` prints a link with it. Other programs and other users on the same computer, and the tablet browser (which runs on it), get a page that says how to open it instead.

## Tablets

- Pairing uses a QR code (a 32-byte secret in the URL fragment, so it isn't sent in the request line or logged) or a 6-digit PIN. Both expire after 5 minutes and work once. An address that gets the PIN wrong 5 times can't use the PIN again for that offer, and 30 wrong PINs in all end the PIN. The QR code keeps working, since its secret can't be guessed.
- Each paired tablet gets its own random token. The hub stores only its SHA-256 hash. Revoke a tablet in the admin page and it is disconnected immediately.
- The token changes every time the tablet connects, and every 6 hours while it stays connected. As soon as the tablet has saved a new token, the one before stops working, so a token copied from the network or a backup is useless once the tablet has its next one. A tablet that hasn't been connected for 30 days (counting time the hub was off) is unpaired and has to pair again.
- After 20 failed attempts from one address in 10 minutes, that address is blocked for 10 minutes.
- Tablet traffic is plain HTTP. Anyone who can read your network traffic could read it, including each new token as it is sent, and use the tablet's access until the tablet next connects. Someone who copies a token and connects with it before the tablet does gets tokens of their own and can stay connected until you remove the device in the admin page. If a tablet you didn't remove asks to be paired again, remove its old entry and pair it afresh. Use TabletDeck on a network you trust, or over a VPN such as Tailscale.

## Agents

- An agent enrolls with a one-time code and saves the hub's certificate fingerprint. From then on it connects over TLS and refuses any other certificate.
- Each agent has its own key, stored as a hash, and can be revoked on its own.
- Agents connect out to the hub, so agent machines need no open port.
- An agent enforces its own limits whatever the hub asks: `allowShell`, `allowScripts`, `allowDocker` and `allowMirror` are off unless set on that machine.
- `allowShell` also covers opening programs. Without it, `open_path` opens only folders and known document and media types (PDFs, text, Office files, pictures, music, video). A program, script, shortcut, Finder alias, installer, app bundle, a type it doesn't know or anything on a `\\server\share` path is refused, since the system opens a file with whatever app is registered for it. `open_app` and a hotkey's app take only an app's name, not a path.
- Hotkeys and snippets need no switch, but they press keys in whatever app is in front. If that's a terminal, they can run commands there, so give buttons to tablets you trust.

## What the tablet can do

- It can only trigger buttons that exist in the configuration. Nothing it sends is run as a command.
- Mirroring is the exception: with `allowMirror` on, a computer's screen and windows show on the tablet, and the tablet can click and type in them, much like a remote desktop. Turn it on only for computers you'd be happy to control from the tablet.
- `shell` actions run an argument list directly, with no shell, so there is no command injection through arguments. `script` actions only run files from the scripts folder.
- Integration secrets and meeting links stay on the hub. The tablet gets values to display and IDs to press.

## Internet traffic

By default the hub talks only to your local network. These features reach the internet when you turn them on:

| Feature | Sends |
|---|---|
| Weather (Open-Meteo) | the location you entered |
| Dashboard cover art | requests for cover images to Spotify, YouTube, SoundCloud, Bandcamp or Apple image servers; for Music tracks the app doesn't share a cover for, the artist and title to Apple's iTunes Search |
| Next meeting (ICS) | requests to your calendar provider for the ICS links you added |
| GitHub Actions, GitLab CI | API requests for the repositories you listed |
| ntfy.sh, webhooks | the alert text, to the address you set |

## Reporting a vulnerability

See [SECURITY.md](../SECURITY.md). In short: report it privately through the repository's **Security** tab, not in a public issue.
