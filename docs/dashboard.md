# Dashboard

The Dashboard is the first tab in the tablet's top bar. It is meant to sit on the desk and be read at a glance.

![Dashboard](images/dashboard-landscape.jpg)

## What's on it

- **Clock and day bar.** The bar runs from midnight to midnight. It shows daylight (from the weather integration), your meetings as coloured blocks, and a dot for now.
- **Up next.** The next meeting with a countdown ring. Under an hour away, the ring is 60 minutes round and the label counts minutes; further away, it's 12 hours round and the label shows hours and minutes (3:42). During a meeting it shows the time left in it. If the event has a Teams, Zoom, Google Meet, Webex, Whereby or Chime link, **Join meeting** opens it on the computer.
- **Agenda.** Today's and tomorrow's events on a timeline, with a line for the current time. Only the last two events that are over stay on screen (older ones are counted as "N earlier"), so the rest of the day fits below the line. Scroll the card to see more.
- **Unread.** Under the day bar, the apps that have something unread (Outlook, Mail, Teams, Slack, Messages, WhatsApp, Telegram, Discord, Signal), each with its count. The count is the one on the app's Dock icon, read through Accessibility on the computer; nothing goes to the internet. Tap an app to open it on the computer. The row is hidden when there's nothing unread. macOS only for now.
- **Weather.** Current conditions, high and low, and the next eight hours with rain chance.
- **Music.** What's playing, with cover art, progress, previous / play-pause / next, and a volume row (mute, down, up). Drag or tap the progress bar to jump in the track (on a Mac: Spotify, Music, or a browser tab with JavaScript from Apple Events allowed; on Windows: players that allow it). The volume is the computer's system output volume, so it works for any player.

The background is black with a slow-moving glow behind the content. Its colours come from the cover art or video frame that's playing, or from the weather and the time of day when nothing is. When the song changes, the title fades to the new one and the old cover stays, dimmed, until the new cover arrives and fades in over it; the colours change once, along with it. For a YouTube video the colours come from the video's current frame: they change when a new video starts, then follow the picture once a minute while it plays, so a long video with changing scenes shifts colour without the page pulsing on every frame.

The screensaver stays off while the Dashboard is showing. To make it the view a tablet opens with, choose it under General → Layout in the admin page.

## Changing what's on it

Each tablet has its own Dashboard layout, saved on the hub. To change it, open the Dashboard and tap the pencil in the top bar, or press and hold an empty part of the screen.

While editing:

- **✕** removes a card.
- The size chip in a card's corner (2 × 1, 2 × 2…) switches between the sizes that card comes in.
- Drag a card to move it. The others move out of the way.
- Tap a card to change its settings, for cards that have any.
- **+ Add** opens the list of cards you can add.
- **Done** saves. **Cancel**, or switching to another view, puts back the layout you had.

The screen is a grid of 6 columns in landscape and 4 in portrait, with three rows filling a landscape screen. A layout with more rows than that scrolls. The same layout is used in both orientations: cards move to fit the columns when you turn the tablet.

Cards you can add:

- The Dashboard's own cards: clock, next meeting, agenda, weather and music. Each can be on the Dashboard once.
- A machine's CPU, memory, disk, network, battery, audio or top processes, or an overview with all of them. Pick a machine, or "the machine picked in the top bar" so the card follows the machine you choose there.
- A single value: one variable, such as a check's `up`, a Proxmox VM's state or a machine's CPU. Give it a title and a unit, and show it as text, a number, or a green or red dot for up and down. The list of variables is the same one the admin page shows.
- One to four buttons from the deck. They work as on the deck, with hold, double tap and confirm. Buttons that switch the deck's page aren't offered.

**Copy layout from…** (under + Add) copies another tablet's layout to this one. The first time a tablet with no layout of its own opens the Dashboard, and other tablets have one, it asks whether to copy one of them or start with the default. That covers pairing a tablet again: a removed tablet's layout stays on the hub for 90 days, listed as unpaired. **Reset to default** goes back to the five standard cards.

## Calendar

Events come from two places and are merged (an event in both shows once):

- **The Mac's Calendar app.** Every account added there (iCloud, Google, Exchange, CalDAV) is included. The first time, macOS asks whether `tabletdeck` may use your calendars. When the hub runs on a Mac, it reads that Mac's calendars. When it runs on Windows or Linux, it reads them from the first Mac connected as an agent; to choose a different Mac, use **Dashboard calendar from** under General in the admin page.
- **The "Next meeting" integration.** Paste up to three ICS links (Outlook, Google and iCloud all offer one). Useful when the hub isn't on the Mac that has your calendar.

Meeting links stay on the hub. The tablet only learns that an event has a link; pressing Join asks the hub to open it.

## Music

The music comes from the computer picked in the tablet's top bar.

On a Mac, the card shows the first of these that is playing:

- **Spotify** or **Music** (the apps).
- A **browser tab** with YouTube, YouTube Music, Spotify Web, SoundCloud or Bandcamp, in Brave, Chrome, Edge, Arc, Vivaldi or Safari.

macOS asks once whether `tabletdeck` may control each app (Automation).

For browser tabs, the title shows straight away. For play state, progress, and buttons that act on the tab itself, turn on **View → Developer → Allow JavaScript from Apple Events** in that browser (in Safari, enable the Develop menu first). Without it, the buttons press the system media keys.

With JavaScript allowed, a YouTube video shows its current frame instead of a thumbnail, refreshed every few seconds while the Dashboard is open. The frame is captured in the browser on the computer and goes only to the hub and the tablet.

On Windows, the card shows what Windows' own media controls show (the box that appears with the volume keys): Spotify, a browser tab with YouTube or any other site, Media Player, and most music apps. There is nothing to allow. The cover comes from the player through Windows, with no internet request. Jumping in the track works only where the player lets Windows do it; otherwise the tablet shows a message saying so.

The Music app's cover is read from the app itself on the computer, shrunk to a small JPEG and sent to the tablet, with no internet request. Streamed tracks that aren't in your library don't share their cover with other apps; for those the hub looks the track up on Apple's public iTunes Search (free, no account; it sends only the artist and title) and uses the result only when both match. A few very new tracks aren't in that search yet and show the placeholder. Other cover art is fetched by the hub from the music services' image servers (Spotify, YouTube, SoundCloud, Bandcamp) and passed to the tablet as an image, so the tablet makes no internet requests. Those image requests are the only internet traffic the Dashboard causes, apart from the weather.

## Weather

Add the **Weather** integration in the admin page and enter a city. It uses [Open-Meteo](https://open-meteo.com), which is free and needs no account; only the location is sent.
