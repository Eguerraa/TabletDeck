# Integrations and alerts

Integrations connect the hub to other things on your network. Add them in the admin page under Integrations. Each one publishes live values that buttons can show (`{ha.light.kitchen}`) and test in state rules, and many add actions for buttons.

Passwords, tokens and private links are kept in `secrets.json` (readable only by your user) in the hub's data folder, not in `hub.json`. They are never sent to a tablet; the admin page only shows which ones are set.

## Available integrations

| Integration | What it does |
|---|---|
| Up/down checks | Checks websites (HTTP/HTTPS) and devices (TCP port) on a timer. `<name>.error` says why one is down. |
| Wake-on-LAN | Wakes sleeping computers on the same network. |
| Home Assistant | Entity states as values; toggle, turn on/off or call any service. Through Home Assistant you also reach Hue, Sonos, Chromecast and the rest. |
| MQTT | Reads topics (Zigbee2MQTT, Tasmota, ESPHome, Frigate) and publishes messages from buttons. |
| OBS Studio | Scenes, streaming, recording, mutes, virtual camera, replay buffer. |
| Proxmox VE | Node load and VM/container state; start, shut down or reboot. |
| Pi-hole (v6+) | Today's queries and blocks; pause blocking for a few minutes. |
| AdGuard Home | The same for AdGuard Home. |
| UPS (Network UPS Tools) | Battery charge, runtime and whether the power is out. |
| Uptime Kuma | Monitor states from a status page. |
| Next meeting | Current and next meeting from up to three ICS links, with Join. Also feeds the [Dashboard](dashboard.md). |
| Weather (Open-Meteo) | Current weather and the hourly forecast. Free, no account; only the location is sent. |
| World clocks | The time in other places, for labels like `{clocks.tokyo.time}`. |
| Focus timer | A Pomodoro or plain countdown on the hub. |
| Elgato Key Light | On/off, brightness and colour temperature. |
| WLED | On/off, brightness and presets. |
| Jellyfin | What's playing, and control of that session. |
| VLC | Control through VLC's web interface. |
| mpv | Control through mpv's IPC socket. |
| GitHub Actions | The latest workflow run of each repository. |
| GitLab CI | The latest pipeline of each project. |

Each integration's form in the admin page explains where to find the address, token or password it needs.

Services that use HTTPS with a self-signed certificate (Proxmox, Pi-hole, AdGuard Home) take the certificate's SHA-256 fingerprint, so the hub can check it instead of turning verification off.

**Docker.** Containers on each machine show up as values (`local.docker.<name>.running`) without any setup. Starting, stopping and restarting them from buttons needs "Allow Docker buttons" in Security.

## Alerts

Under Alerts in the admin page, write rules with the same values buttons use, for example:

- `local.cpu > 90` for 5 minutes
- `checks.nas.up == false`
- `ups.on_battery == true`

Each rule has a cooldown, so a service that keeps going up and down doesn't flood you. An alert can go to:

- a banner on the tablets;
- [ntfy](https://ntfy.sh) for a push notification on your phone (ntfy.sh is on the internet; you can also run your own server);
- a webhook (Discord, Slack, Teams workflows, or generic JSON).

Webhook addresses and ntfy topics and tokens are stored in `secrets.json` too.

## Wall-panel mode

Under General you can turn on a screensaver: a large clock or a black screen after a few minutes without a touch. The first tap only wakes the tablet; it doesn't press anything underneath. The screensaver stays off while the Dashboard is showing.
