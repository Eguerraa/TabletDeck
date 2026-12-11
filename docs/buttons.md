# Buttons and pages

![Deck view](images/deck.jpg)

The Deck view shows pages of buttons. Edit them in the admin page (Pages), or in `hub.json` under `pages`. The hub reloads the file when it changes and the tablets update straight away.

```json
{
  "name": "Apps",
  "columns": 4,
  "buttons": [
    { "id": "mail", "label": "Mail", "action": { "type": "open_app", "app": "Mail" } }
  ]
}
```

## Actions

| `type` | Fields | Example |
|---|---|---|
| `open_app` | `app` | `{ "type": "open_app", "app": "Slack" }` (the button shows the app's icon). Use the app's name; a path to a program needs `allowShell` on that computer. |
| `open_url` | `url` | `{ "type": "open_url", "url": "https://example.com" }` |
| `open_path` | `path` (`~/` works) | `{ "type": "open_path", "path": "~/Downloads" }`. Folders and common document, picture, music and video files open freely. Anything else (a program, script, shortcut, alias, installer, app bundle or a file type it doesn't know) and anything on a network share (`\\server\share`) needs `allowShell` on that computer. Use a full path or one starting with `~/`. |
| `builtin` | `name` | `volume_up`, `volume_down`, `mute_toggle`, `mic_toggle`, `media_playpause`, `media_next`, `media_previous`, `screenshot`, `display_sleep`, `lock` |
| `hotkey` | `key`, `modifiers`, optional `app` | `{ "type": "hotkey", "key": "k", "modifiers": ["cmd", "shift"], "app": "Discord" }` |
| `shortcut` | `name` | Runs a Shortcut from the Shortcuts app. A one-step "Set Focus" Shortcut makes a Focus button. |
| `snippet` | `text`, `mode` (`paste` or `type`) | Pastes or types text into the app in front. |
| `applescript` | `script` | `{ "type": "applescript", "script": "tell app \"Music\" to playpause" }` |
| `script` | `path`, optional `args` | Runs a file from the scripts folder (`scriptsDir`; the starter config uses `scripts/`). |
| `shell` | `argv` (array, no shell involved) | `{ "type": "shell", "argv": ["open", "-a", "Notes"] }` |
| `docker` | `name` (`start`, `stop`, `restart`), `container` | Controls a container on that machine. |
| `integration` | `integration`, `name`, `params` | Calls an integration action, such as toggling a Home Assistant light. The admin page fills these in. |
| `page` | `page` | Switches the tablet to another page. |
| `layout` | `layout` | Restores a saved window layout. |
| `mirror`, `browser` | see [mirroring](mirroring.md) | Mirror an app, or open a page in the tablet browser. |

`shell` and `applescript` need `allowShell`, `script` and `shortcut` need `allowScripts`, and `docker` needs `allowDocker` on the target machine (under `localAgent` in `hub.json`, or the same keys in an agent's `agent.json`). The tablet can only trigger buttons that are in the configuration; nothing it sends is run as a command.

## Button options

| Field | What it does |
|---|---|
| `icon` | One of `vol-up vol-down mute mic play prev next camera moon grid left right link folder terminal lock power bolt`. `open_app` buttons use the app's own icon. |
| `color` | A hex colour. |
| `machine` | Run the action on another machine (`"local"` is the hub's own). |
| `confirm` | `true` asks for a second tap. |
| `toggle` | `muted` or `micMuted`: the button lights up while that is on. |
| `steps` | More actions after the first, each with an optional `delayMs` and `machine`. |
| `hold`, `double` | A different action (and steps) for press-and-hold and double tap. |
| `states` | Rules that change the label, colour, icon or lit state while a condition is true. |

## Live values

Labels can include variables in braces: `CPU {local.cpu}%`. Every machine publishes values such as `<machine>.cpu`, `.mem`, `.disk`, `.battery`, `.volume`, `.muted`, `.mic_muted` and `.online`. Integrations add their own, for example `checks.nas.up` or `ha.light.kitchen`. The admin page lists every live value under Integrations.

State rules use the same variables:

```json
"states": [
  { "when": "local.cpu > 90", "color": "#e5484d", "label": "CPU hot" },
  { "when": "checks.nas.up == false", "icon": "power" }
]
```

The first rule that matches wins.

## Pages, folders and automatic switching

- **Folders.** Tick "Folder" on a page to hide it from the page bar. Open it with a `page` button; a Back pill brings you out.
- **Automatic switching.** List apps under "Show automatically for apps" on a page and turn the feature on in General. The tablet then follows the app in front on that page's machine and goes back when you leave it.

## Screens and window layouts

When the Mac has more than one display, the deck shows an **Open on** bar. Choose a display and app buttons open the app and move its window there; "Move active window" moves whatever is in front. Rename displays under `localAgent.displayNames`.

Under Screens in the admin page you can capture where your windows are and restore that arrangement later with a `layout` button. Moving windows needs the Accessibility permission.

## Monitoring cards

`widgets` in `hub.json` sets which cards the Monitoring view shows and in what order: `clock cpu memory network disk battery volume top`.

When several machines are connected, the Monitoring view switches to one compact panel per machine (the hub first, then the agents by name) so you can see all of them at once. The Split view keeps the full cards for the machine picked in the top bar.

![Monitoring with three machines](images/monitoring.jpg)
