# Dashboard widgets: an editable layout and a widget library

## Why

The tablet's Dashboard view has five cards in a fixed layout: clock, weather, next meeting,
agenda and now playing. Someone who doesn't want the weather can't remove it, can't make the
music card bigger, and can't put anything else there. The owner wants to change all of it on the
tablet itself, by touch: add, remove, resize and move cards, choosing from a library that goes
beyond today's five.

## Goals

- An edit mode on the tablet's Dashboard: remove a card, add one from a library, change its
  size, drag it to a new place, then save or cancel.
- A widget library:
  - **Today's cards:** clock (with the day bar and unread counts), weather, next meeting,
    agenda, now playing.
  - **Machine cards:** any of the Monitoring view's cards (CPU, memory, disk, network, battery,
    audio, top processes, the compact all-in-one panel) for a chosen machine, or for "the machine
    picked in the top bar".
  - **Value cards:** one hub variable (an integration value, an up/down check, a machine stat)
    with a title, optional unit and a display style: text, number, or an up/down dot.
  - **Buttons:** one to four deck buttons, chosen from the deck's pages. Pressing one works
    exactly as on the deck.
- Each tablet has its own layout, saved on the hub, so it survives token changes, the iPhone
  Home Screen app (whose storage is separate from Safari's), and clearing the browser.
  Re-pairing creates a new device record: see "Re-pairing" below.
- One layout per tablet that reflows between landscape and portrait.

## Non-goals

- The Monitoring, Deck and Split views stay as they are.
- No new data sources: widgets show what the hub already has (events, weather, music, stats,
  variables, buttons).
- No charts of variable history, no alert list widget, no third-party widgets. The design should
  let new kinds be added later by writing one renderer and one catalog entry.
- No editing of layouts from the admin page in this version.

## Anti-goals

- A layout that looks broken after rotating, or leaves gaps and overlaps.
- Editing that needs precision a finger doesn't have.
- Slowing down the Dashboard's polling, or sending a tablet values its layout doesn't show.
- Any external script, font or image (the page runs under a strict CSP).

## Approaches

1. **Cell grid with size presets (picked).** A CSS grid with 6 columns in landscape and 4 in
   portrait. Each widget kind lists the sizes it looks right at (for example 2×1, 2×2, 4×2).
   In edit mode a size chip cycles them, drag reorders, the grid packs itself with
   `grid-auto-flow: dense`. One saved order and size list works in both orientations, with
   widths clamped to the column count.
2. **Free placement with resize handles.** Any size and position. Fiddly on touch, has gaps and
   overlaps to manage, and needs a layout per orientation. Rejected.
3. **Edit in the admin page, tablet only displays.** Not what was asked for: editing should
   happen on the tablet. Rejected.

## Design

### Layout model

A layout is an ordered list:

```json
{"version": 1, "widgets": [
  {"id": "w1", "kind": "clock", "size": "2x1"},
  {"id": "w2", "kind": "music", "size": "2x2"},
  {"id": "w3", "kind": "machine.cpu", "size": "2x1", "opts": {"machine": "selected"}},
  {"id": "w4", "kind": "value", "size": "1x1", "opts": {"var": "nas.up", "title": "NAS", "style": "updown"}},
  {"id": "w5", "kind": "buttons", "size": "2x1", "opts": {"buttons": ["b12", "b13"]}}
]}
```

- `size` is `<columns>x<rows>`, and must be one of the sizes the kind allows.
- Order is the reading order. The grid places widgets in that order and fills holes with later
  small widgets (dense packing).
- Rows have a fixed height, chosen so three rows fill a landscape screen under the top bar. In
  portrait, or with more widgets than fit, the Dashboard scrolls vertically.
- A widget wider than the current column count spans all columns.
- The default layout, used until a tablet saves its own, keeps today's arrangement and fills the
  screen (builder's call, approved with the doc): clock 2×1 and next meeting 2×1 on top,
  weather 2×2 and agenda 2×2 below them, music 2×3 down the right side.

### Widget catalog (tablet side)

The catalog is a JS table keyed by kind. Each entry has: name, category (Dashboard, Machine,
Value, Buttons), allowed sizes, default size, an options form (or none), and a render function
that fills the card from the data it already gets. Today's render functions (renderWeather,
renderAgenda, the Monitoring WIDGETS map and so on) are refactored to draw into a given card
element instead of a fixed id, so one kind can appear more than once. A card adapts to its size
through a size class (`s-2x1` etc.), not separate renderers.

### Edit mode

- Enter it with a pencil button in the top bar (shown only in the Dashboard view) or a long
  press (600 ms) on an empty spot of the Dashboard.
- While editing, cards shake slightly and show ✕ (remove) and a size chip (cycles the allowed
  sizes). Tapping a configurable card opens its options sheet. Dragging a card moves it, using
  pointer events (HTML drag and drop doesn't work with touch). Other cards make room live.
- A top strip shows **+ Add**, **Cancel** and **Done**. Add opens a sheet listing the catalog
  by category. Choosing a kind with options opens its options sheet first; the new card goes at
  the end.
- Options sheets:
  - Machine cards: a machine list (online and offline machines, plus "Picked in the top bar").
  - Value cards: a searchable list of variable names with their current values, a title field
    (defaults to the variable name), a unit field and the style.
  - Buttons: the deck's pages and their buttons; pick up to four. Buttons whose action switches
    the deck page are left out of the picker (builder's call).
- Done saves to the hub; Cancel restores the layout from before editing. Leaving the Dashboard
  view while editing counts as Cancel. A "Reset to default" action sits in the Add sheet.
- Every control in edit mode is at least 44×44 px.

### Hub side

- **Storage.** New file `dashboards.json` in the data folder, a map from device id to layout,
  written like the store's other files (temp file, sync, rename). Each entry also keeps the
  tablet's name and when the layout last changed. When a device is removed its entry is marked
  removed and deleted 90 days later (see "Re-pairing and copying layouts").
- **Validation** on save: at most 40 widgets, known kinds and allowed sizes only (the hub keeps
  the kind → sizes table), ids and option strings at most 200 characters, button ids must exist
  (unknown ones are dropped, not refused, so a deleted button doesn't block saving), and a
  layout of at most 64 KB.
- **Messages** (tablet ↔ hub, over the existing WebSocket):
  - `ready` gains the device's layout (`null` means use the default).
  - `dashboardSave` (tablet → hub): the layout; the reply is the validated layout or an error.
  - `varList` (tablet → hub): reply is the variable names and current values, for the value
    card's picker. Same data the admin variable picker shows.
  - `values` (hub → tablet): the current values of the variables this tablet's saved layout
    uses, sent when the tablet connects, when it saves a layout, and when any of those values
    change (hooked to the variable store's existing change notification, which already
    debounces at 150 ms). Only the variables referenced by that tablet's layout are sent.
- Machine cards use the `stats` broadcast every tablet already gets. Button cards use the
  `config` and `states` messages and the deck's own press handler, so tap, hold, double tap,
  confirm and the "open on" screen target behave exactly as on the deck (builder's call).
- **Several open tabs of one device** (builder's call): after a save, the hub sends the new
  layout (and the new `values` set) to that device's other open connections. The last save
  wins; there is no conflict check. The five Dashboard cards use
  the existing `home` poll, which keeps running only while the Dashboard view is open.

### Re-pairing and copying layouts

Pairing always creates a new device record, and a tablet idle for 30 days is unpaired, so a
re-paired tablet starts with no layout of its own. Decided with the owner:

- The first time a tablet with no saved layout opens the Dashboard, and the hub has other saved
  layouts, it asks: **Copy a layout from another tablet** (a list of the saved layouts, by
  tablet name and when it was last changed, including tablets that were unpaired) or **Start
  fresh** (the default layout). The choice is saved, so it's asked once.
- When there are no other saved layouts, it starts from the default without asking.
- The Add sheet also has "Copy layout from…", so a layout can be copied later too, for example
  to set up a second tablet.
- A removed device's layout is kept for 90 days, labelled with the tablet's name, then deleted
  (builder's call on the period). Copying makes an independent copy.
- Messages: `ready` also says whether other saved layouts exist; `dashboardList` (tablet →
  hub) returns `{id, name, changed, removed}` for each saved layout; `dashboardCopy` (tablet →
  hub, with an id) saves a copy as this tablet's layout and replies with it.

### Security

Any paired tablet can already press any button and read every machine's stats. Variable values
are not secrets (secrets live in secrets.json and never become variables), so letting a paired
tablet list variables adds no new exposure. The hub still sends only the variables a tablet's
layout references, except in the `varList` reply that the tablet asks for in edit mode.

## Testing

- Hub: storage round trip, validation (unknown kind, wrong size, oversize, unknown button
  dropped), a removed device's layout kept and later pruned, list and copy, `values` contains only referenced variables and is sent on
  change.
- Tablet: checked in the browser pane at a landscape and a portrait tablet size: default layout
  matches today's, add/remove/resize/move/cancel/done, rotation reflow, layout survives a reload, the
  copy-or-fresh question on a new tablet.

## Left to the builder

- Exact row height, gaps and the edit-mode visuals, within the existing Dashboard style.
- The allowed sizes for each kind.
- How the drag picks its drop spot (nearest card centre is fine).
