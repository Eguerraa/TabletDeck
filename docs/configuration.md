# Configuration reference

![The admin page](images/admin.jpg)

TabletDeck has two config files:

- `hub.json`, read by the hub (`tabletdeck hub`). It holds everything the tablets show, plus the settings of the agent built into the hub.
- `agent.json`, read by a standalone agent (`tabletdeck agent`) on another computer.

## hub.json

The hub reads the file given with `--config` (default: `hub.json` in the folder the hub starts from). State that is not config, such as paired tablets, enrolled agents, the hub certificate and `secrets.json`, lives in the data folder (`--data`, default: your user config folder plus `tabletdeck`).

How the file is handled:

- **First run.** If the file does not exist, the hub writes it from [internal/config/starter.json](../internal/config/starter.json): sample pages, the eight Monitoring cards and the Dashboard as the default view.
- **Admin page.** The admin page (opened from the TabletDeck app, or with `tabletdeck admin`) writes the whole file when you save. It rejects unknown keys, and because it writes the file from the parsed config, any key the hub does not know is dropped. A hand-edited file with an unknown key still loads; the key is ignored.
- **Hot reload.** The hub checks the file once a second and reloads it when it changes. Tablets get the new pages straight away. Changes to `port`, `agentPort` and `host` need a hub restart.
- **Broken file.** After every successful load the hub copies the file to `.hub.json.last-good` in the same folder. If `hub.json` fails to load at startup, the hub starts with that copy and logs an error. If it fails on a reload, the hub keeps the running config and logs `config not reloaded`.

Secrets are never stored in `hub.json`. They go in `secrets.json` in the data folder; see [integrations](integrations.md).

### Top-level keys

| Key | Type | Default | What it does |
|---|---|---|---|
| `title` | string | `"TabletDeck"` | Name shown on the tablet and in the admin page. |
| `port` | number | `4787` | HTTP port for tablets and the admin page. |
| `agentPort` | number | `port` + 1 | TLS port that agents connect to. Must differ from `port`; both must be 1 to 65535. |
| `host` | string | `""` (all interfaces) | Address the hub listens on, for both ports. The starter file sets `"0.0.0.0"`. |
| `layout` | string | `"split"` | Default tablet view: `home` (Dashboard), `split` (Monitoring and Deck), `dash` (Monitoring only) or `deck` (Deck only). The values keep their original names so existing files stay valid. A tablet keeps the view the user picked until this value changes. |
| `allowedNetworks` | string or array | `"auto"` | Who may connect. `"auto"` means the private subnets this machine is on. A list can mix `"auto"`, CIDR ranges (`"192.168.1.0/24"`) and single addresses. Loopback is always allowed. See [security](security.md). |
| `extraNetworks` | array of strings | `[]` | More CIDR ranges or addresses, added to `allowedNetworks`. |
| `allowPublic` | boolean | `false` | Accept connections from public (non-private) addresses that match the network list. Without it, public addresses are refused even if listed. |
| `localAgent` | object | see [localAgent](#localagent) | Settings for the agent built into the hub (the machine called `local`). |
| `widgets` | array of strings | all widgets | Dashboard tiles, in order. Values: `clock`, `cpu`, `memory`, `network`, `disk`, `battery`, `volume`, `top`. Leaving the key out shows all of them; an empty list shows none. |
| `pages` | array | `[]` | Deck pages and their buttons. See [pages](#pages). |
| `integrations` | array | none | Integration instances. See [integrations](#integrations). |
| `alerts` | object | none | Alert rules and where they are sent. See [alerts](#alerts). |
| `panel` | object | see [panel](#panel) | Screensaver for wall-mounted tablets. |
| `autoPages` | boolean | `false` | Switch the tablet to the page whose `apps` list contains the app in front on that page's machine. |
| `calendarMachine` | string | `""` | The machine (`"local"` or an agent's name) whose Calendar app feeds the Dashboard. Empty means the hub's own machine when it's a Mac, else the first Mac agent online. |
| `layouts` | array | none | Saved window layouts. See [layouts](#layouts). |

### localAgent

Settings that the hub's own agent enforces, whatever a button asks for. A standalone agent has the same keys in its `agent.json`. The hub applies changes on reload.

| Key | Type | Default | What it does |
|---|---|---|---|
| `name` | string | computer name | Name of this machine in the tablet UI and the admin page. Buttons still target it with `"local"`. |
| `allowShell` | boolean | `false` | Allow `shell` and `applescript` actions. |
| `allowScripts` | boolean | `false` | Allow `script` actions (files inside `scriptsDir`). |
| `allowDocker` | boolean | `false` | Allow `docker` actions (start, stop, restart a container). |
| `allowMirror` | boolean | `false` | Allow streaming windows to tablets and accepting their touch input. See [mirroring](mirroring.md). |
| `scriptsDir` | string | `scripts` inside the data folder | Folder that `script` actions may run files from. A relative path is resolved from the folder the hub starts in. A script path that points outside this folder is refused. |
| `displayNames` | object | none | Labels for displays, keyed by display ID (the display's name as the OS reports it, with ` #2`, ` #3` added for duplicates). Displays without a label show their ID, or `Main` for the main display. |

The starter file sets `allowShell: false`, `allowScripts: true`, `allowMirror: true` and `scriptsDir: "scripts"`.

### pages

Each entry is one page of buttons. [Buttons](buttons.md) describes how they behave on the tablet.

| Key | Type | Default | What it does |
|---|---|---|---|
| `name` | string | required | Page name in the page bar. `page` actions use it. |
| `columns` | number | `4` | Buttons per row, 1 to 8. |
| `machine` | string | `"local"` | Default machine for buttons on this page: `"local"` or an agent name. |
| `hidden` | boolean | `false` | Folder page: left out of the page bar, opened with a `page` button. |
| `apps` | array of strings | none | With `autoPages` on, show this page while one of these apps is in front on the page's machine. Matching ignores case. |
| `buttons` | array | `[]` | The buttons, in order. |

### buttons

| Key | Type | Default | What it does |
|---|---|---|---|
| `id` | string | required | Unique across all pages. Letters, digits, `-` and `_`, up to 64 characters. |
| `label` | string | `""` | Text on the button. May contain variables such as `{local.cpu}`. |
| `icon` | string | none | Built-in icon name; the list is in [buttons](buttons.md#button-options). `open_app` buttons show the app's own icon. |
| `color` | string | none | Hex colour, for example `"#3e63dd"`. |
| `toggle` | string | none | `"muted"` or `"micMuted"`: the button lights up while the target machine's output or microphone is muted. |
| `confirm` | boolean | `false` | Ask for a second tap before running. |
| `machine` | string | the page's `machine` | Machine the action runs on: `"local"` or an agent name. |
| `action` | object | required | What a tap does. See [action](#action). |
| `steps` | array | none | More actions after `action`. See [steps](#steps). |
| `hold` | object | none | What press-and-hold does: `{ "action": {...}, "steps": [...] }`. |
| `double` | object | none | What a double tap does, same shape as `hold`. Buttons with a double-tap action wait briefly after a tap to tell the two apart. |
| `states` | array | none | Rules that change the look while a condition is true. See [states](#states). |

### action

The `action` object of a button, step or gesture. `type` is required; the other keys depend on it. [Buttons](buttons.md#actions) has an example for each type.

| Key | Type | Used by | What it does |
|---|---|---|---|
| `type` | string | all | `open_app`, `open_url`, `open_path`, `builtin`, `hotkey`, `shell`, `script`, `applescript`, `shortcut`, `snippet`, `integration`, `page`, `docker`, `layout`, `mirror`, `browser`. |
| `app` | string | `open_app`, `hotkey`, `mirror` | App to open, the app to send a hotkey to (optional), or the app to mirror. |
| `url` | string | `open_url`, `browser` | Address. `open_url` requires `http://` or `https://`. An empty `browser` URL opens the tablet browser's start page. |
| `path` | string | `open_path`, `script` | File or folder to open (`~/` works), or a script file inside `scriptsDir`. |
| `name` | string | `builtin`, `shortcut`, `integration`, `docker` | Builtin name, Shortcut name, integration action name, or `start`/`stop`/`restart` for Docker. |
| `argv` | array of strings | `shell` | Command and arguments. No shell is involved. |
| `args` | array of strings | `script` | Arguments passed to the script. |
| `script` | string | `applescript` | AppleScript source. |
| `key` | string | `hotkey` | Key to press. |
| `modifiers` | array of strings | `hotkey` | Modifier keys, for example `["cmd", "shift"]`. |
| `text` | string | `snippet` | Text to paste or type, up to 10,000 characters. |
| `mode` | string | `snippet` | `"paste"` (default) or `"type"`. |
| `timeoutMs` | number | `shell`, `script` | Time limit in milliseconds. Defaults: 30 s for `shell`, 60 s for `script`. |
| `integration` | string | `integration` | Integration instance `id`. |
| `params` | object | `integration` | Parameters of the integration action. The admin page fills these in. |
| `page` | string | `page` | Page to switch the tablet to. |
| `container` | string | `docker` | Container name. |
| `layout` | string | `layout` | Name of a saved window layout. |
| `audio` | boolean | `mirror`, `browser` | Play the sound on the tablet. |

`integration`, `page`, `layout`, `mirror` and `browser` actions are handled by the hub. The others are sent to the target machine's agent, which refuses `shell`, `applescript`, `script` and `docker` unless its settings allow them.

### steps

Each step runs after the previous one finishes. If a step fails, the rest are skipped.

| Key | Type | Default | What it does |
|---|---|---|---|
| `action` | object | required | Same shape as [action](#action). |
| `machine` | string | the button's machine | Machine this step runs on. |
| `delayMs` | number | `0` | Pause before this step, in milliseconds. Capped at 60,000. |

### states

The first rule whose condition is true sets the button's look. Keys a rule leaves out keep the button's own value.

| Key | Type | Default | What it does |
|---|---|---|---|
| `when` | string | required | Condition on variables, for example `"local.cpu > 90"` or `"checks.nas.up == false"`. |
| `label` | string | none | Label while the condition holds. May contain variables. |
| `color` | string | none | Colour while the condition holds. |
| `icon` | string | none | Icon while the condition holds. |
| `on` | boolean | `false` | Light the button up while the condition holds. |

### integrations

One entry per integration instance. The list of types and what each one publishes is in [integrations](integrations.md); the admin page shows the settings form for each type.

| Key | Type | Default | What it does |
|---|---|---|---|
| `id` | string | required | Instance ID and the prefix of its variables (`<id>.<name>`). Letters, digits, `-` and `_` only. Must be unique and cannot be `local`. |
| `type` | string | required | Integration type from the catalog, for example `checks` or `wol`. |
| `name` | string | none | Display name. |
| `disabled` | boolean | `false` | Keep the entry but don't run it. |
| `settings` | object | none | Type-specific settings, without secrets. For `checks`: `intervalSec` (default 30, minimum 5) and `targets`, a list of `{ "name", "address" }`. |

### alerts

```json
"alerts": { "rules": [ ... ], "destinations": [ ... ] }
```

Rules:

| Key | Type | Default | What it does |
|---|---|---|---|
| `id` | string | required | Unique. Letters, digits, `-` and `_`. |
| `name` | string | `""` | Name used as the notification title. |
| `when` | string | required | Condition, same syntax as button `states`. |
| `forSec` | number | `0` | How long the condition must stay true before the alert fires. `0` fires at once. |
| `cooldownSec` | number | `900` | Minimum time between two notifications for this rule. |
| `message` | string | `name (when)` | Notification text. May contain variables. |
| `notify` | array of strings | all destinations | Destination IDs to send to. Each must exist. |
| `resolved` | boolean | `false` | Also notify when the condition clears ("Back to normal: ..."). |
| `disabled` | boolean | `false` | Keep the rule but don't evaluate it. |

Destinations:

| Key | Type | Default | What it does |
|---|---|---|---|
| `id` | string | required | Unique. Letters, digits, `-` and `_`. Rules refer to it in `notify`. |
| `name` | string | none | Display name. |
| `type` | string | required | `tablet` (banner on every connected tablet), `ntfy` or `webhook`. |
| `server` | string | `https://ntfy.sh` | ntfy only: server URL. Must start with `http://` or `https://`. |
| `format` | string | `json` | Webhook only: `json`, `discord`, `slack` (also for Teams workflows) or `text`. |

The ntfy topic and token and the webhook URL are set in the admin page and stored in `secrets.json`.

### panel

| Key | Type | Default | What it does |
|---|---|---|---|
| `screensaver` | string | `"clock"` | `clock` (large clock), `dim` (black screen) or `off`. |
| `idleSec` | number | `300` | Seconds without a touch before the screensaver starts. |

See [wall-panel mode](integrations.md#wall-panel-mode) for how it behaves.

### layouts

Saved window arrangements, used by `layout` actions. The admin page (Screens) captures them; editing by hand is rarely needed.

| Key | Type | Default | What it does |
|---|---|---|---|
| `name` | string | required | Unique name, compared without regard to case. |
| `machine` | string | `"local"` | Machine whose windows this layout moves. |
| `windows` | array | `[]` | One entry per window: `app` (process name), optional `title`, and position and size `x`, `y`, `w`, `h` in screen points. |

### Example

```json
{
  "title": "Desk",
  "port": 4787,
  "agentPort": 4788,
  "host": "0.0.0.0",
  "layout": "split",
  "allowedNetworks": "auto",
  "extraNetworks": ["192.168.1.0/24"],
  "allowPublic": false,
  "localAgent": {
    "allowShell": false,
    "allowScripts": true,
    "allowMirror": true,
    "scriptsDir": "scripts",
    "displayNames": { "External Display": "Left" }
  },
  "widgets": ["clock", "cpu", "memory", "network"],
  "pages": [
    {
      "name": "Apps",
      "columns": 4,
      "buttons": [
        { "id": "mail", "label": "Mail", "action": { "type": "open_app", "app": "Mail" } },
        {
          "id": "downloads",
          "label": "Downloads",
          "action": { "type": "open_path", "path": "~/Downloads" },
          "hold": { "action": { "type": "open_url", "url": "https://example.com" } }
        },
        {
          "id": "cpu",
          "label": "CPU {local.cpu}%",
          "icon": "bolt",
          "action": { "type": "builtin", "name": "screenshot" },
          "states": [{ "when": "local.cpu > 90", "color": "#e5484d" }]
        }
      ]
    }
  ],
  "integrations": [
    {
      "id": "checks",
      "type": "checks",
      "name": "Up/down checks",
      "settings": { "intervalSec": 30, "targets": [{ "name": "nas", "address": "192.168.1.10:22" }] }
    }
  ],
  "alerts": {
    "rules": [{ "id": "nas-down", "name": "NAS down", "when": "checks.nas.up == false", "forSec": 60, "resolved": true }],
    "destinations": [{ "id": "tablets", "type": "tablet" }]
  },
  "panel": { "screensaver": "dim", "idleSec": 600 }
}
```

## agent.json

A standalone agent reads `agent.json` from its data folder (`--data`, default: your user config folder plus `tabletdeck`). `tabletdeck agent enroll` creates it with permissions `0600`. The agent reads it once at startup, so restart the agent after editing it.

After enrollment every `allow*` key is `false`. Edit the file on that computer to turn features on; the hub cannot change them.

| Key | Type | Default | What it does |
|---|---|---|---|
| `name` | string | computer name | Machine name. Set by `--name` at enrollment. Buttons target this agent with it. |
| `hub` | string | set at enrollment | Hub address, `host:agentPort`. |
| `fingerprint` | string | set at enrollment | `sha256:` fingerprint of the hub certificate. The agent refuses any other certificate. |
| `id` | string | set at enrollment | Agent ID issued by the hub. |
| `key` | string | set at enrollment | Agent key issued by the hub. Treat it as a password. If the hub removes the agent, enroll again. |
| `allowPublic` | boolean | `false` | Allow connecting to a hub at a public address. Without it, the agent only connects to private and loopback addresses. |
| `allowShell` | boolean | `false` | Same as in [localAgent](#localagent). |
| `allowScripts` | boolean | `false` | Same as in localAgent. |
| `allowDocker` | boolean | `false` | Same as in localAgent. |
| `allowMirror` | boolean | `false` | Same as in localAgent. |
| `scriptsDir` | string | `scripts` inside the data folder | Same as in localAgent. A relative path is resolved from the folder the agent starts in. |
| `displayNames` | object | none | Same as in localAgent. |

Example:

```json
{
  "name": "studio-pc",
  "hub": "192.168.1.20:4788",
  "fingerprint": "sha256:<64 hex characters>",
  "id": "<from enrollment>",
  "key": "<from enrollment>",
  "allowPublic": false,
  "allowShell": false,
  "allowScripts": true,
  "allowDocker": true,
  "allowMirror": false
}
```

See [getting started](getting-started.md#add-another-computer) for enrollment and [security](security.md) for what the agent accepts.
