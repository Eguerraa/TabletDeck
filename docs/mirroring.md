# Mirroring and the tablet browser

![The Screen menu](images/screen-menu.jpg)

Mirroring and the external screen work on macOS 14 or later and on Windows 10/11 (a whole screen; see [Installing the agent on Windows](windows.md)). The tablet browser and mirroring one window are macOS only. All of it is experimental. They are off until you turn on **Allow mirroring** under Security in the admin page.

## Mirroring a window or screen

![Picking an app to mirror](images/mirror-apps.jpg)

The **Screen** menu in the tablet's top bar has two entries: **External screen** turns the tablet into a second monitor, and **Mirror apps** lists the computer's windows and displays. With more than one computer connected, the menu starts with a row of their names: tap one to choose where the screen comes from (a Mac or a Windows PC). It's the same choice as the computer picked in the top bar, so changing one changes the other. Pick one and it plays full screen on the tablet, with its sound if you want.

| On the tablet | On the Mac |
|---|---|
| Tap | Click |
| Double tap | Double-click |
| Drag | Scroll |
| Hold, then drag | Drag |
| Two-finger tap | Right-click |
| Keyboard button | Typing |

A mark appears under your finger as soon as you touch: a ring for a tap, and a dot that follows you while you drag (after holding for about a third of a second). The Mac's own pointer follows a moment later, with the video.

The chart button in the toolbar shows the connection details, read from the tablet's own WebRTC statistics: network delay, frames per second, decode time, buffer, picture size, data rate and lost packets. A network delay above about 20 ms points at the Wi-Fi.

A `mirror` button opens an app's largest window directly. Put an `open_url` step in front of it to mirror a page such as YouTube.

The video goes straight from the Mac to the tablet over WebRTC, encrypted, using only local network addresses. The hub only passes the connection details between them. The helper (`bin/tabletdeck-mirror`) uses ScreenCaptureKit and is built by `scripts/autostart.sh install`.

Mirroring needs the Screen & System Audio Recording permission, and clicks and typing need Accessibility. After granting Screen Recording, restart the hub.

Protected video (Netflix, Apple TV+ and similar) shows black.

**Quality** in the toolbar while mirroring switches between *Full* and *Lighter*. Lighter streams 75% of the full size: less to encode, send and decode, so less delay, with slightly softer text. It changes on the fly, so a second monitor keeps its windows, and the tablet remembers the choice for next time.

When the tablet reports lost packets (a busy Wi-Fi), the Mac lowers the bitrate at once and raises it again after a few clean seconds, so a crowded network shows as a softer picture for a moment instead of a growing delay. Pointer moves and scrolling travel on a channel that doesn't wait for lost packets; clicks and typing are always delivered in order.

### Limits

macOS has one pointer and one app in front, so controlling a mirrored window moves the Mac's pointer and brings that window forward. If you are working on the Mac at the same time, use the tablet browser instead.

## Second monitor

![The tablet as a second monitor, with the toolbar and connection details open](images/external-screen.jpg)

**Screen → External screen** adds a display to the Mac with the tablet's resolution. Drag windows onto it as you would with any monitor; arrange it in System Settings → Displays. Taps, drags and typing work as in mirroring. When you stop the stream, the display goes away and macOS moves its windows back.

- The Mac's pointer isn't drawn into the video. The Mac sends its position about 120 times a second (and its shape when it changes) on a separate channel, and the tablet draws it, so moving the mouse shows on the tablet within a few milliseconds instead of waiting for the video. The same applies when you mirror a whole screen.
- With a finger, the tablet works like a mouse: touch to press, move to drag straight away, lift to release. Two fingers scroll, and a two-finger tap is a right-click.
- The display is HiDPI: a 2560 × 1600 tablet becomes a 1280 × 800 point display, so text is the same size as on the tablet's own pages.
- It is streamed at full resolution over Wi-Fi with WebRTC, at up to 60 frames per second. Good for chat, documents, a terminal or a dashboard; video and games will show the delay.
- The virtual display uses a CoreGraphics class that isn't in Apple's public SDK (the same one BetterDisplay and DeskPad use). It works on current macOS, but a future update could break it; the helper then says so instead of failing silently.

## The tablet browser

The tablet browser is a separate Brave, Chrome, Edge or Chromium window with its own profile, kept in the hub's data folder (`tablet-browser`). The hub drives it through the browser's DevTools protocol over a private pipe (not a network port), so taps, scrolling, dragging and typing go to the page directly. You can keep working in another app or on another desktop while the tablet uses it.

Pick **Tablet browser** at the top of the Mirror apps list, or use a `browser` button with an address such as YouTube. Sign in to sites once in that window; the profile keeps the session. The window keeps running between uses; the power button in the tablet toolbar quits it.
