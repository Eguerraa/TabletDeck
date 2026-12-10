# Contributing

Thanks for wanting to help. Bug reports, fixes, new integrations and documentation are all welcome.

## Ground rules

Every change has to keep these, because they are the point of the project:

- **Local network only.** No relay, no cloud service, no ports opened on the router.
- **Nothing paid.** No feature may need a paid service or account.
- **Optional cloud is labelled.** If a feature talks to the internet (weather, cover art, ntfy.sh), the docs and the admin page say so, and it's off until the user sets it up.
- **Secrets stay on the hub.** Tokens, passwords and private links never reach a tablet.
- **Destructive actions are guarded.** An action that shuts down, reboots or deletes something says so in its label and help text, and the docs suggest putting it on a button with "Ask for a second tap" turned on.
- **Safe defaults.** Anything that runs commands is off until the owner turns it on.

## Building and testing

You need Go, at the version in `go.mod` or later. On macOS, the Xcode command line tools build the Swift helpers. [docs/building.md](docs/building.md) has the full build for each OS.

```bash
go build ./...
go vet ./...
go test ./...
```

`scripts/autostart.sh install` builds and installs everything on a Mac, including the helpers. To try the agent for another OS:

```bash
GOOS=windows GOARCH=amd64 go build -o bin/tabletdeck.exe ./cmd/tabletdeck
GOOS=linux GOARCH=arm64 go build -o bin/tabletdeck-linux ./cmd/tabletdeck
```

Tests must not need the network or real services. Use `httptest` servers for HTTP APIs; the integration tests in `internal/integrations` show the pattern.

## Code layout

| Path | What's there |
|---|---|
| `cmd/tabletdeck` | The binary: `hub`, `agent`, `pair` subcommands |
| `cmd/tabletdeck-admin` | The macOS admin app (window and menu bar icon) |
| `internal/hub` | HTTP and WebSocket server, pairing, admin API, Dashboard data |
| `internal/agent` | Stats, action dispatch, connection to the hub |
| `internal/platform` | Per-OS code (`darwin.go`, `media_darwin.go`, `other.go`) |
| `internal/integrations` | Built-in integrations and secret storage |
| `internal/protocol` | Message and action types shared by hub, agent and tablet |
| `internal/config` | `hub.json` and `agent.json` types, defaults and validation |
| `internal/netguard` | The allowed-networks check |
| `internal/store` | Paired devices, agents, certificate |
| `internal/mirror` | Mirroring and the tablet browser |
| `internal/alerts`, `internal/vars` | Alert rules and live variables |
| `helpers/` | Swift helpers for the calendar and mirroring (macOS), and the C++ screen capture helper for Windows (`helpers/mirror-windows`) |
| `scripts/` | Build, sign and install scripts; `scripts/windows` and `scripts/linux` go into the release files |
| `web/surface`, `web/admin` | The tablet page and the admin page (plain HTML, CSS and JavaScript, embedded in the binary) |

[docs/how-it-works.md](docs/how-it-works.md) explains how the parts talk to each other.

## Style

- Run `gofmt`. Keep dependencies few; ask in an issue before adding one.
- The web pages use no framework and no build step. They run under a strict Content Security Policy: no inline scripts, no inline `style` attributes in markup (set styles from JavaScript instead), no external fonts or images.
- Write user-facing text plainly: say what happens and what the user has to do.

## Adding an integration

Read [docs/writing-an-integration.md](docs/writing-an-integration.md). In short: one file in `internal/integrations`, a definition with fields and actions, values published as `<id>.<name>`, secrets through the secret store, and a test with a fake server.

## Pull requests

You can't push to this repository directly. Fork it on GitHub, push a branch to your fork, and open a pull request from there; I review it and merge it, or ask for changes in the comments.

- One topic per pull request, with a short description of what changed and how you tested it.
- Every pull request runs the checks in [.github/workflows/ci.yml](.github/workflows/ci.yml): `gofmt`, `go vet` and the tests on Linux, Windows and macOS. They have to pass before it's merged. On Linux, `go test -race` runs too.
- Update the docs when behaviour or configuration changes, and add a line to [CHANGELOG.md](CHANGELOG.md).
- Screenshots for UI changes help. Use sample data, never your own calendar, files or network details.

By contributing you agree that your work is released under the [MIT License](LICENSE).
