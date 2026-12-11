# How TabletDeck works

This is the technical overview of TabletDeck as the code stands today. It covers the parts of the system, the network listeners, pairing, the WebSocket messages, and where state is kept. The original plan is in [design.md](design.md); parts of it were never built or changed along the way, so treat it as history.

## The three parts

TabletDeck has three parts:

- **Hub.** Serves the tablet UI, pairs tablets, enrolls agents, holds the config, runs integrations and alerts, and routes button presses to the right machine.
- **Agent.** Runs on each controlled computer. It samples stats and runs actions, window moves, media commands and mirroring for the hub.
- **Surface.** The tablet UI: a single-page web app (`web/surface/`) that runs in the tablet's browser and talks to the hub over one WebSocket.

All of this is one binary, `tabletdeck`, with subcommands:

| Command | What it does |
|---|---|
| `tabletdeck hub [--config hub.json] [--data DIR]` | Runs the hub plus an in-process agent for the hub's own machine |
| `tabletdeck agent [--data DIR]` | Runs a standalone agent that connects to a hub |
| `tabletdeck agent enroll --hub HOST:PORT --code CODE --fingerprint sha256:... [--name NAME]` | Exchanges a one-time code for agent credentials |
| `tabletdeck pair [--config hub.json]` | Asks the local hub for a pairing offer and prints a QR code and PIN in the terminal |
| `tabletdeck version` | Prints the version |

The hub's own machine does not need a separate agent process. The hub creates an `agent.Agent` in-process and registers it as the machine with id `local`. Calls to it are plain function calls; calls to other machines go over their WebSocket.

A second binary, `tabletdeck-admin` (`cmd/tabletdeck-admin`), is the desktop admin app. It needs cgo, so it is built separately. It shows the hub's admin page in a native webview and finds the hub through `hub-info.json` in the data folder.

On macOS two Swift helpers sit next to the binary: `tabletdeck-mirror` (screen capture and encoding for mirroring) and `tabletdeck-calendar` (reads the Calendar app through EventKit). Their sources are in `helpers/`. On Windows, `tabletdeck-system.exe` (C++, `helpers/system-windows`) plays the same part for what Go can't reach without WinRT or COM: what's playing and the play controls (Windows' media sessions), the volume and microphone (Core Audio), and app icons (the shell). The agent runs it once per request and reads one line of JSON. Apps, keys, windows and displays are plain Win32 calls from Go.

```
   Tablet browser (surface)
        |  HTTP + WebSocket /ws          port (default 4787)
        v
  +-----------------------------------------------+
  | Hub                                           |
  |  surface UI, /api/pair, /api/icon, /ws        |
  |  /admin/ (loopback only, same listener)       |
  |  config, vars, integrations, alerts           |
  |  in-process agent for this machine ("local")  |
  +-----------------------------------------------+
        ^                                ^
        | wss /agent, TLS 1.3,           |  agents dial out;
        | pinned self-signed cert        |  port (default 4788)
  +-------------+                  +-------------+
  |   Agent     |                  |   Agent     |
  +-------------+                  +-------------+
        :
        :  WebRTC media (mirroring), straight from agent to tablet
        v
     Tablet
```

## Ports and listeners

The hub opens two TCP listeners on `host` from `hub.json` (empty means all interfaces):

| Listener | Default port | Protocol | Serves |
|---|---|---|---|
| Surface | `port`, 4787 | Plain HTTP | Tablet UI files, `GET /pair`, `POST /api/pair`, `GET /api/icon/{id}`, `GET /ws`, and the admin page under `/admin/` |
| Agent | `agentPort`, default `port + 1` | HTTPS, TLS 1.3 minimum | `POST /enroll`, `GET /agent` (WebSocket) |

`port` and `agentPort` must differ. Changing either, or `host`, through the admin app saves the config but needs a hub restart.

The agent listener uses a self-signed ECDSA P-256 certificate created on first run (`hub-cert.pem`, `hub-key.pem`, valid for 20 years). Agents do not check it against a CA. They compare its SHA-256 fingerprint with the one they were given at enrollment and refuse any other certificate.

The admin page has no listener of its own. It is served by the surface listener under `/admin/`, behind a check (`localOnly` in `internal/hub/http.go`) that:

- rejects any request whose TCP peer is not `127.0.0.1` or `::1`;
- rejects any request whose `Host` header is not `127.0.0.1`, `localhost` or `::1`, which blocks DNS-rebinding pages in a local browser;
- requires an `X-TabletDeck: 1` header on every non-GET request, which a cross-site form cannot send.

Behind that, `adminGate` requires the admin token, so other programs and users on the same machine (and the tablet browser, which runs there) can't use the admin page. The hub keeps the token in `admin-token` in its data folder (mode 0600) and writes it to `hub-info.json` next to the admin address. The desktop app opens `/admin/?t=TOKEN`; the hub checks it, sets an `HttpOnly`, `SameSite=Strict` cookie for `/admin/` and redirects to the address without the token. `tabletdeck admin` prints the same link, and `tabletdeck pair` sends the token in an `X-TabletDeck-Admin` header. Without it, API calls get 401 and the page explains how to open it.

Every response from the surface listener carries `Cache-Control: no-store`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff` and a Content-Security-Policy that only allows content from the hub itself, plus `data:` images.

## Network guard

`internal/netguard` decides which source addresses may connect. Both hub listeners are wrapped in `netguard.Listener`, which checks the remote address right after `Accept` and closes the connection if it is not allowed. This happens before any TLS handshake or HTTP parsing, so a blocked client gets no response at all.

The policy comes from `hub.json`:

- `allowedNetworks` is `"auto"` (the default) or a list, and `extraNetworks` adds more entries. Each entry is `auto` (the private subnets of this machine's interfaces when the policy is built), a CIDR, or a single address;
- loopback is always allowed;
- addresses outside the private ranges (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `fc00::/7`, `fe80::/10`) are refused even if listed, unless `allowPublic` is set.

When the config file changes, the hub builds a new policy and swaps it in without restarting the listeners. Refused connections are logged on the first attempt from an address and every 50th after that.

The same private-range check is used in two other places:

- A standalone agent refuses to connect to a hub at a public address unless `allowPublic` is set in its `agent.json`.
- During mirroring, the WebRTC stack on the agent only gathers ICE candidates on private and loopback addresses.

On top of the network guard, the hub counts failed authentication and pairing attempts per IP. After 20 failures within 10 minutes, that IP gets `429` on pairing, enrollment, `/ws` and `/agent` until the window passes.

## Pairing and authentication

### Tablets

1. On the hub machine, the admin page (or `tabletdeck pair`) calls `POST /admin/api/pair`. The hub creates one pairing offer: a 32-byte random secret and a 6-digit PIN, both valid for 5 minutes. A new offer replaces the old one.
2. The hub returns a QR code for `http://<lan-address>:<port>/pair#s=<secret>`. The secret is in the URL fragment, so the browser never sends it in a request line.
3. The tablet opens the link. `app.js` reads the secret from the fragment, removes it from the address bar, and asks for a device name. Without a QR code, the user opens the hub address and types the PIN.
4. The tablet posts `{secret, pin, name}` to `POST /api/pair`. The hub compares in constant time. The request must be JSON with a secret or a PIN. A match consumes the offer. Only wrong PINs are counted (the 32-byte secret can't be guessed): after 5 from one address, that address can't use the PIN, and 30 in all end the PIN. The QR code keeps working either way, so nobody else on the network can stop the tablet from pairing with the QR code.
5. The hub creates a device record with a 32-byte random token, stores only the token's SHA-256 hash in `state.json`, and returns the token once.
6. The tablet keeps the token in `localStorage` and opens `/ws`. Browsers cannot set headers on a WebSocket, so the first message must be `{"type":"auth","data":{"token":"..."}}` within 5 seconds. A bad token closes the socket with code 4001; the tablet then deletes its token and shows the pairing screen again.

Removing a device in the admin page deletes its record and closes its open WebSocket connections at once.

### Agents

1. The admin page calls `POST /admin/api/enroll`. The hub creates a one-time code (`XXXX-XXXX`, base32, valid 15 minutes) and returns a ready-made command line containing the hub address, the agent port, the code and the certificate fingerprint.
2. On the other machine, `tabletdeck agent enroll ...` posts `{code, name}` to `https://<hub>:<agentPort>/enroll` through an HTTP client that only accepts the pinned fingerprint.
3. The hub checks the code (single use), refuses a name that is already enrolled, creates an agent record with a 32-byte random key, stores the key's SHA-256 hash, and returns `{id, key}`.
4. The agent writes `agent.json` (mode 0600) with the hub address, the fingerprint, its id and key, and its local settings.
5. `tabletdeck agent` then dials `wss://<hub>/agent` with `Authorization: Bearer <id>:<key>`. If the hub answers 401, the agent stops and asks to be enrolled again. On other errors it reconnects with a backoff that starts at 1 second and doubles up to about a minute.

If an agent reconnects while an old connection for the same id is still open, the hub closes the old one. Removing an agent in the admin page deletes its record and closes its connection.

## WebSocket messages

Every message on both sockets is a JSON envelope (`internal/protocol/protocol.go`):

```json
{ "type": "press", "id": "r12", "machine": "local", "data": { ... }, "error": "" }
```

Requests carry an `id`; the reply has the same `id`. `machine` says which machine a message is about.

### Surface and hub

The tablet sends requests with `request(type, machine, data)` in `app.js` and waits up to 35 seconds for a `result` envelope with the same id. The hub answers every request it handles with a `result`, putting a failure in `error`.

| Type | Direction | Carries |
|---|---|---|
| `auth` | tablet to hub | `{token}`, first message |
| `ready` | hub to tablet | Device name and the build hash of the tablet UI. If the hash differs from the one the page loaded with, the tablet reloads. |
| `config` | hub to tablet | Public config: title, default layout, widgets, pages and buttons (label, icon, color, machine, flags), screensaver settings, `autoPages`. No action details or secrets. |
| `machines` | hub to tablet | List of machines: id, name, OS, online, local |
| `stats` | hub to tablet | One machine's latest stats sample, with the last 60 CPU and network values |
| `states` | hub to tablet | Live look (label, color, icon, on) of buttons that depend on variables |
| `alert` | hub to tablet | An alert event to show as a banner |
| `press` | tablet to hub | `{button, display, gesture}`; gesture is `tap`, `hold` or `double` |
| `displays` | tablet to hub | List a machine's displays |
| `moveWindow` | tablet to hub | `{display}`: move the front window of a machine to that display |
| `mirrorList` | tablet to hub | List what can be mirrored on a machine |
| `mirrorStart` | tablet to hub | `{target, audio, maxW, maxH, scale}`; `target` may be `{extend, extendW, extendH}` for a second monitor. The reply is a WebRTC offer `{session, sdp}` |
| `mirrorAnswer` | tablet to hub | `{session, sdp}` |
| `mirrorStop` | tablet to hub | `{session}` |
| `home` | tablet to hub | `{haveArt}`; the reply is the Dashboard data |
| `homeMedia` | tablet to hub | `{cmd, player}`: play/pause, next, previous, volume up/down, mute |
| `homeJoin` | tablet to hub | `{id}`: open the meeting link of a calendar event |
| `result` | hub to tablet | Reply to any request |

Right after authentication the hub queues `ready`, `config`, `machines`, `states`, and the last `stats` of every machine, then adds the tablet to the broadcast list.

Each tablet has an outgoing queue of 64 messages. If it is full, the hub drops the message instead of blocking; stats arrive again two seconds later. The hub pings every 30 seconds and drops the connection if a ping or write takes more than 10 seconds. Incoming messages are limited to 64 KB.

### Hub and agents

Agents send `hello` once (version, name, OS, architecture, hostname), then `stats` every 2 seconds. The hub sends `call` envelopes with `{method, params}`; the agent runs each call in its own goroutine and answers with a `result` carrying the same id. The hub waits up to 30 seconds for an answer.

| Method | Params | Returns |
|---|---|---|
| `action` | `{action, display}` | Nothing. Runs one button action (see below). |
| `displays` | none | Displays with id, label, size and usable area |
| `moveWindow` | `{display}` | Nothing. Moves the front window. |
| `icon` | `{app}` | PNG bytes of an app icon |
| `apps` | none | Installed apps, for the admin page's button picker |
| `shortcuts` | none | macOS Shortcuts by name |
| `windows` | none | Visible windows with positions |
| `applyLayout` | `{windows}` | `{moved}`: how many windows were put back in place |
| `mirrorList` | none | Windows, displays and the tablet browser name |
| `mirrorStart` | `{target, audio, maxW, maxH, scale}` | `{session, sdp}` |
| `mirrorAnswer` | `{session, sdp}` | Nothing |
| `mirrorStop` | `{session}` | Nothing |
| `calendar` | `{days}` | Calendar app events |
| `nowPlaying` | none | What a music app or browser tab is playing, plus the system volume |
| `media` | `{cmd, player}` | Nothing |

The local machine gets the same methods through `Agent.Call` without a socket.

## A button press, from tap to action

1. The tablet sends `press` with the button id, the gesture, and for an app button a target display picked on the tablet. A button marked `confirm` needs a second tap within 2.5 seconds before anything is sent.
2. The hub looks the button up in the current config. A `hold` or `double` gesture uses that gesture's action and steps instead; a button without one returns an error.
3. The hub runs the first action, then each step in order. A step can wait first (at most 60 seconds) and can name a different machine. The first failure stops the sequence and its error goes back to the tablet.
4. For each action, the hub either handles it itself or sends it to a machine:
   - `page`: the result tells the tablet to switch to that page;
   - `integration`: the hub calls the integration's action directly;
   - `layout`: the hub looks up the saved window layout and calls `applyLayout` on the layout's machine;
   - `mirror` and `browser`: the result tells the tablet to open the mirror view, because the tablet has to set up WebRTC itself;
   - anything else: the hub resolves the machine (by id or name) and sends a `call` with method `action`. The display is only passed for `open_app`.
5. On the agent, `runAction` checks the machine's own settings before running anything:
   - `shell` and `applescript` need `allowShell`, and so does anything that opens a program: `open_path` on anything but a folder or a known document or media type (programs, scripts, shortcuts, aliases, installers, app bundles, unknown types) or on a network share, and `open_app` or a hotkey's `app` given as a path rather than a name;
   - `script` and `shortcut` need `allowScripts`, and a script must be inside the scripts folder;
   - `docker` needs `allowDocker` and talks to the Docker Engine over its local Unix socket;
   - `open_app` and a hotkey's `app` by name, `open_url`, `open_path` on a folder or a known document or media type, `builtin`, `hotkey` and `snippet` need no switch. A hotkey or snippet types into whatever app is in front, a terminal included, so it can do anything the person at the keyboard could.
   
   These checks run on the agent, so a hub config cannot turn on something the machine's owner did not allow. For the hub's own machine the settings come from `localAgent` in `hub.json`; for a standalone agent they come from its `agent.json`.
6. After an action the agent resamples its slow stats, so a mute button shows its new state quickly.
7. The tablet flashes the button green or red. When the press switches page or opens the mirror view, the hub's reply carries that (`page`, `mirror`), and the tablet acts on it.

The hub logs every press with the device that sent it.

## Stats and live variables

- Each agent samples CPU, memory, disk, network rate, uptime, load and the front app every 2 seconds. Battery, volume, top processes and Docker containers are sampled every 5 seconds and reused in between.
- The hub keeps the last 60 CPU, network-in and network-out values per machine, adds them to the sample, stores it as the machine's latest stats, and broadcasts a `stats` message to every tablet.
- The hub also turns each sample into variables in the `vars` store, under a prefix per machine: `local` for the hub's machine, otherwise the agent name in lower case with dashes (for example `office-pc`). Examples: `local.cpu`, `local.muted`, `office-pc.disk_free_gb`, `local.docker.running`. When an agent disconnects, its `online` variable becomes false.
- Integrations publish their own variables under their instance id.
- Any change in the variables triggers `recomputeStates`. For every button whose label has a template, or that has state rules or a toggle, the hub works out its current look. If anything changed, it broadcasts a `states` message.
- The alerts engine watches the same variables. When a rule fires, it sends an `alert` message to tablets and, depending on the rule, posts to ntfy or a webhook. Alert history is kept in `alerts-history.json`.
- When `autoPages` is on, the tablet watches the `front` field of the stats. When a page for that machine lists the app now in front, the tablet switches to it, and switches back when the app leaves the front.

## Dashboard

The tablet asks for Dashboard data with a `home` request for the selected machine. It does this when the Dashboard opens, every 4 seconds while it is visible, when the tab becomes visible again, and shortly after a media button.

The hub builds the reply like this:

1. **Calendar.** It takes events from the ICS calendar integrations and from the Calendar app on a Mac: the hub's own machine when it's a Mac, else the first Mac agent online, or the machine set in `calendarMachine`. The Calendar app is read through the `calendar` method on that machine's agent, which runs the `tabletdeck-calendar` helper. That read runs in the background (the first one may wait on a macOS permission prompt) and is refreshed when the cached copy is older than a minute. If it fails, the last good events stay and the error is listed under `problems`.
2. **Merge.** Events are limited to today and tomorrow, sorted by start time, and de-duplicated on lower-case title plus start time. When a meeting appears twice, the copy with a meeting link wins.
3. **Meeting links.** The hub keeps each event's link in memory and sends only `hasLink: true`. A `homeJoin` with the event id makes the hub look up the link and send an `open_url` action to the selected machine.
4. **Weather.** Taken from the weather integration, if one is configured.
5. **Now playing.** The hub calls `nowPlaying` on the selected machine (10-second timeout). On macOS the agent asks Spotify, Music and supported browsers' media tabs through JavaScript for Automation, and adds the system volume.
6. **Cover art.** The tablet's CSP only allows images from the hub or `data:` URLs, so the hub sends covers inline:
   - the art key is the first 8 bytes of the SHA-256 of the art URL, in hex. If the tablet already has that key (`haveArt`), no image is sent;
   - for a normal cover URL, the hub fetches it itself, only over HTTPS and only from a fixed list of Spotify, YouTube, SoundCloud and Bandcamp image hosts. It accepts JPEG, PNG or WebP up to 1 MB, caches the last one, and returns it as a `data:` URL;
   - for a YouTube video playing in a browser tab, the agent grabs the current video frame as a JPEG `data:` URL (at most 640 px wide). The hub passes it on if it is under 1 MB and marks it `artLive`, so the tablet replaces it on every poll.
7. **Media commands.** `homeMedia` becomes a `media` call. Volume up, volume down and mute use the system volume builtins. Play/pause, next and previous go to the named browser tab, Spotify or Music when possible, and otherwise to the system media keys.

If the machine does not support now-playing, the reply has `media: false`. If the call fails for another reason, `media` stays true as long as the machine is online, because the media keys may still work.

## Mirroring, second monitor and the tablet browser

Mirroring streams a window, an app's main window, a whole display or a new virtual display from a machine to the tablet. It works on macOS and Windows (whole screens and the external screen only) and needs `allowMirror` on that machine.

- **Signalling through the hub.** The tablet sends `mirrorStart`; the hub forwards it to the agent and remembers which tablet owns the session. Only that tablet can send `mirrorAnswer` or `mirrorStop` for it. When the tablet disconnects, the hub stops all of its sessions.
- **Capture.** The agent runs `tabletdeck-mirror stream`, which captures with ScreenCaptureKit and encodes H.264 video (VideoToolbox, real-time, no frame reordering or delay) and, if asked, Opus audio. The stream is scaled to fit the tablet screen size sent in `maxW` and `maxH`, and to `scale` (0.4 to 1) for the lighter stream. While the screen is still, the helper resends the last frame about every 66 ms, because some tablet decoders only show a frame when the next one arrives.
- **Capture on Windows.** `tabletdeck-mirror.exe` (C++, `helpers/mirror-windows`) captures with DXGI Desktop Duplication, converts to NV12 on the GPU with the D3D11 video processor, and encodes with the GPU's hardware H.264 encoder through Media Foundation, in low-latency CBR mode with no B-frames and the fastest preset. It speaks the same stdin and stdout protocol as the Mac helper, so the agent treats both alike. The pointer isn't in the captured image; the helper sends its position and shape separately, as on the Mac.
- **Second monitor.** With `target.extend`, the helper first creates a virtual display (`CGVirtualDisplay`, declared in `helpers/mirror/VirtualDisplay.h` because the class isn't in the public SDK) of the tablet's pixel size in HiDPI, waits for ScreenCaptureKit to see it, and streams it at full size, 60 fps and 16 Mbps. The display lives as long as the helper process; when the stream stops, it disappears and macOS moves its windows back. On Windows the helper finds the monitor added by the Virtual Display Driver and sets it to the tablet's size; it stays connected after the stream stops.
- **Transport.** The agent wraps the encoded packets in a WebRTC peer connection (pion), creates an offer, and returns it. It packetizes the H.264 itself so each frame's RTP timestamp is its own capture time; after a still moment the tablet's jitter buffer would otherwise grow and add delay. The media goes straight from the agent to the tablet on the local network, not through the hub. The tablet has 30 seconds to answer and connect. Each machine allows at most 3 sessions.
- **Bitrate.** The agent passes the loss in the tablet's RTCP receiver reports to the helper (`{"t":"loss"}`). Above 2% loss the helper cuts the encoder bitrate by a quarter, down to a floor; after three clean reports it raises it again by 15%, up to the configured rate. Key frames come every 10 seconds, or at once when the tablet sends a PLI.
- **Quality.** A `quality` message from the tablet (`q` 1 or 0.75) makes the helper rebuild the encoder and capture at the new size without stopping, so a virtual display stays in place.
- **Input.** Pointer moves and scrolling go over an unordered data channel named `moves` that never resends; everything else (clicks, presses, typing, quality) goes over the ordered `input` channel. The agent drops messages over 4 KB, unknown event types, and text or URLs over a size limit, then passes the rest to the helper.

The tablet browser is a separate Chromium-based browser (Brave, Chrome, Edge or Chromium, or the one in `TABLETDECK_BROWSER`) that the agent starts with its own profile in `<data>/tablet-browser`. The agent controls it over the DevTools protocol through a pipe, not a network port. Its window is mirrored like any other, but input goes in as DevTools events, so the computer's own pointer and front app are not disturbed. It accepts a few extra events (navigate, back, forward, reload, close, show, hide), and navigation only allows web addresses.

## Configuration and state on disk

The hub config is `hub.json`, by default in the current directory (`--config` changes it). If it does not exist, the hub writes a starter config. The hub checks the file's modification time every second and reloads it when it changes. A reload updates the local agent's settings, the network policy, integrations, the tablets' config and the button states. Each config that loads is copied to `.hub.json.last-good` next to it; if `hub.json` is broken at startup, the hub starts from that copy. The admin page writes the config with `PUT /admin/api/config`, which validates it and saves it atomically.

Everything else is in the data folder (`--data`, default `tabletdeck` inside the user config directory that Go's `os.UserConfigDir` returns):

| File or folder | Written by | Contents |
|---|---|---|
| `state.json` | hub | Paired devices and enrolled agents, with SHA-256 hashes of their tokens and keys, plus last-seen times |
| `hub-cert.pem`, `hub-key.pem` | hub | Self-signed certificate and private key for the agent port |
| `secrets.json` | hub | Integration and alert secrets (mode 0600). The admin page can set and clear values but never read them back. |
| `alerts-history.json` | hub | Recent alert events |
| `hub-info.json` | hub | Admin page URL, port and process id, for the desktop admin app |
| `agent.json` | standalone agent | Hub address, pinned fingerprint, agent id and key, local settings |
| `icons/` | agent | Cached app icon PNGs |
| `scripts/` | agent | Default folder for `script` actions, unless `scriptsDir` is set |
| `tablet-browser/` | agent | Profile of the tablet browser |

The hub also keeps some state in memory only: the current pairing offer, enrollment codes, failure counters, the icon cache per button, the last computed button states, and the Dashboard caches.

## Code layout

| Path | Contents |
|---|---|
| `cmd/tabletdeck` | Main binary: `hub`, `agent`, `agent enroll`, `pair`, `version` |
| `cmd/tabletdeck-admin` | Desktop admin app: the admin page in a native webview (cgo) |
| `internal/hub` | HTTP and WebSocket servers, pairing, enrollment, press routing, button states, Dashboard data, admin API |
| `internal/agent` | Stats sampling, action dispatch and local policy checks, Docker client, hub connection and enrollment |
| `internal/protocol` | Envelope, message types, call methods and the data structures they carry |
| `internal/netguard` | Allowed-network policy and the listener wrapper that drops other connections |
| `internal/store` | `state.json` (devices and agents) and the hub certificate |
| `internal/config` | `hub.json` loading, validation and reload on change |
| `internal/platform` | OS-specific code behind one interface; macOS is implemented, other systems return "not supported" for most actions |
| `internal/mirror` | WebRTC mirroring sessions and the tablet browser |
| `internal/vars` | Live variables, label templates and condition evaluation |
| `internal/alerts` | Alert rules, delivery to tablets, ntfy and webhooks |
| `internal/integrations` | Built-in integrations (calendar, weather, Home Assistant, MQTT, OBS and others) and secret storage |
| `internal/meetlink` | Finds Teams, Zoom, Meet and Webex links in event text |
| `helpers/mirror`, `helpers/calendar` | Swift helpers for macOS screen capture and Calendar access |
| `web/surface` | Tablet UI (HTML, CSS, plain JavaScript) |
| `web/admin` | Admin page |
| `web/embed.go` | Embeds both UIs in the binary and computes the tablet UI build hash |
| `scripts` | Build and autostart scripts |
