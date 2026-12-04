# Security policy

TabletDeck runs on your own network and controls your computers, so security reports are welcome and taken seriously.

## Reporting a vulnerability

Please report it privately through this repository's **Security** tab → **Report a vulnerability**. Don't open a public issue for it.

Include what you found, how to reproduce it, and which version or commit you tested. I'll reply as soon as I can; this is a one-person project, so allow a few days. Once a fix is out, the report can be made public with credit to you, if you want it.

## What counts

Anything that breaks the promises in [docs/security.md](docs/security.md), for example:

- a device or computer outside the allowed networks getting a response;
- a tablet acting without pairing, or a revoked tablet or agent still working;
- a tablet running a command or action that isn't in the configuration;
- integration secrets or meeting links reaching a tablet;
- an agent accepting a hub certificate other than the one it pinned;
- reaching the admin page from anywhere but the hub machine.

## Known limits

These are documented choices, not vulnerabilities:

- Tablet traffic is plain HTTP on the local network. Anyone who can read your network traffic can read it.
- Anyone who can use a paired tablet can press its buttons.
- `shell` and `script` actions run with your user's rights once you turn them on.

## Supported versions

Only the latest commit on the main branch gets fixes.
