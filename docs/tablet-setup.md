# Setting up the tablet

Any tablet or phone with a current browser can be a TabletDeck screen. These notes are for an Android tablet that stays on the desk or on a wall, which is what TabletDeck was built on.

## Choosing a browser

**Fully Kiosk Browser** (free version is enough) suits a tablet that does nothing else:

1. Install it from the Play Store.
2. Pair once (see [Getting started](getting-started.md)), then set the hub address as the Start URL, for example `http://192.168.1.20:4787`. The tablet keeps its pairing token, so the address doesn't need it.
3. In its settings, turn on Keep Screen On and Fullscreen Mode (hides the status and navigation bars). The exact menu names change between versions; the settings search finds them.
4. Optional: lock the screen orientation to landscape, and turn on Start on Boot so it comes back after a restart.

**Chrome** works too: open the hub address, then ⋮ → Add to Dashboard. The icon opens TabletDeck full screen without the address bar.

## Keeping it on

- Use TabletDeck's own wall-panel mode (admin page → General) for a large clock or a black screen after a few minutes without a touch. The first tap wakes it without pressing anything. The Dashboard keeps the screen as is, so it doesn't need a screensaver.
- Turn on Android's "Stay awake while charging" in Developer options if your browser has no keep-screen-on setting.
- Lower the screen brightness at night from the tablet's quick settings, or with an automation app.

## Battery

A tablet that is always plugged in ages its battery faster. If the tablet supports it, turn on the battery protection option (on Samsung tablets it is called "Protect battery"). Otherwise a smart plug that charges it for a few hours a day helps.

## Network

- Give the tablet a fixed IP address in your router, or at least keep the Mac's address fixed, so the start page keeps working.
- Keep the tablet on the same network as the hub. If it has to be on another VLAN, add that subnet to `extraNetworks` (see [Security](security.md)).
- Turn off "Private DNS" or ad-blocking VPN apps on the tablet if they interfere with local addresses.

## Mounting

Landscape at about eye level next to the monitor works best for the Dashboard and Split views. In portrait, Home switches to a stacked layout. A magnetic wall mount with an angled USB-C cable keeps the cable out of sight.

## Choosing what it opens with

In the admin page, General → Layout picks the view each tablet starts in: Dashboard, Split, Monitoring or Deck. A tablet follows that setting when it changes; switching views on the tablet itself lasts until the next change in the admin page.
