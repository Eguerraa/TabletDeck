# Dashboard widgets Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make the tablet's Dashboard (`home` view) an editable cell grid of widgets chosen from a library, saved per tablet on the hub.

**Architecture:** The hub stores one layout per device in `dashboards.json` (new `store.Dashboards`), validates saves against a kind → sizes table, and talks to tablets over the existing WebSocket (`ready` carries the layout; new `dashboardSave`, `dashboardList`, `dashboardCopy`, `varList` requests; new `values` push). The tablet builds `#home` as a CSS grid from the layout and has an edit mode for add, remove, resize, move.

**Tech Stack:** Go (hub), vanilla JS/CSS in `web/surface/` (no libraries, strict CSP).

**Spec:** `docs/superpowers/specs/2026-12-15-dashboard-widgets-design.md`

## Global Constraints

- Grid: 6 columns in landscape, 4 in portrait; a widget wider than the columns spans all of them.
- Row height: three rows fill a landscape screen under the top bar; the board scrolls vertically beyond that.
- At most 40 widgets; ids and option strings at most 200 characters; a layout at most 64 KB.
- Edit-mode controls at least 44×44 px.
- Removed device layouts kept 90 days.
- No external scripts, fonts or images.
- In code the Dashboard is the `home` view and Monitoring is the `dash` view.

## Kinds and sizes (hub and tablet use the same table)

| kind | sizes (first = default) | opts |
|---|---|---|
| clock | 2x1, 3x1, 4x1, 2x2 | — |
| weather | 2x2, 1x1, 2x1 | — |
| next | 2x1, 3x1, 4x1 | — |
| agenda | 2x2, 2x3, 3x2, 4x2 | — |
| music | 2x3, 2x2, 3x2, 4x2 | — |
| machine.panel | 2x2, 2x3, 3x3 | machine |
| machine.cpu, machine.memory, machine.disk, machine.battery, machine.volume | 1x1, 2x1 | machine |
| machine.network, machine.top | 2x1, 2x2, 4x1 | machine |
| value | 1x1, 2x1 | var, title, unit, style (`text`/`number`/`updown`) |
| buttons | 2x1, 1x1, 4x1, 2x2 | buttons (1–4 button ids) |

`machine` is `"selected"` or a machine id. Builder's call recorded here: the five Dashboard kinds are singletons (at most one each), because their renderers drive one set of elements; the Add sheet hides a singleton already on the board, and the hub refuses a second one.

Default layout, in order: clock 2x1, next 2x1, music 2x3, weather 2x2, agenda 2x2.

## Review Focus

1. A layout referencing a machine that was removed or is offline: the card shows the machine name and "Offline", never stale numbers. (Task 3 test step.)
2. A value card whose variable no longer exists: it shows "–", and saving still works. (Task 2 `TestValuesOnlyReferenced` covers the hub; Task 3 browser check covers the card.)
3. A button card whose button was deleted from the deck: the hub drops the id on save; the tablet skips ids it can't find in `config`. (Task 2 `TestValidateLayout`.)
4. Rotating mid-edit: the edit state survives and the board reflows. (Task 4 browser check.)
5. Two tabs of one tablet: saving in one updates the other. (Task 2 `TestSaveFansOut`.)

---

### Task 1: Layout storage

**Files:**
- Create: `internal/store/dashboards.go`
- Test: `internal/store/dashboards_test.go`

**Interfaces:**
- Produces:
  - `type Dashboards struct` with `OpenDashboards(dataDir string) (*Dashboards, error)`
  - `type Layout = json.RawMessage` stored as-is (validation lives in the hub)
  - `func (d *Dashboards) Get(deviceID string) (json.RawMessage, bool)`
  - `func (d *Dashboards) Set(deviceID, name string, layout json.RawMessage) error` (clears a removed mark, updates `Changed`)
  - `func (d *Dashboards) MarkRemoved(deviceID string) error`
  - `func (d *Dashboards) List() []DashboardInfo` with `DashboardInfo{ID, Name string; Changed time.Time; Removed bool}`, newest first
  - `func (d *Dashboards) Copy(fromID, toID, toName string) (json.RawMessage, error)`
  - `func (d *Dashboards) Prune(keepRemoved time.Duration) int`

- [ ] **Step 1: Write the failing tests**: `TestDashboardsRoundTrip` (Set, reopen with `OpenDashboards`, Get returns the same bytes), `TestDashboardsRemovedKeptThenPruned` (MarkRemoved then List shows `Removed: true`; set its removal time to 91 days ago, `Prune(90*24*time.Hour)` returns 1 and Get fails), `TestDashboardsCopy` (Copy makes an independent entry under the new id with the new name).
- [ ] **Step 2: Run** `go test ./internal/store/ -run Dashboards` and see them fail to compile.
- [ ] **Step 3: Implement** in `dashboards.go`: a mutex, a map `id → {Name, Changed, RemovedAt time.Time, Layout json.RawMessage}`, saved to `dashboards.json` with the same temp file + Sync + rename as `store.save`, mode 0600.
- [ ] **Step 4: Run** the tests; expect PASS.
- [ ] **Step 5: Commit** "Store: per-tablet Dashboard layouts".

### Task 2: Hub messages, validation and values

**Files:**
- Create: `internal/hub/dashboard.go`, `internal/hub/dashboard_test.go`
- Modify: `internal/protocol/protocol.go` (types), `internal/hub/hub.go` (field `Dashboards *store.Dashboards`, opened in `New`, pruned at start; `vars.New` callback also calls `h.pushValues()`), `internal/hub/surfaces.go` (`ready` data, request cases, register device id on surface), `internal/hub/admin.go` (device removal → `MarkRemoved`), surface auth expiry path → `MarkRemoved`.

**Interfaces:**
- Consumes: Task 1.
- Produces:
  - protocol: `TypeDashboardSave = "dashboardSave"`, `TypeDashboardList = "dashboardList"`, `TypeDashboardCopy = "dashboardCopy"`, `TypeVarList = "varList"`, `TypeValues = "values"`, `TypeDashboard = "dashboard"` (hub → tablet, a layout saved by another tab).
  - `ready` data gains `"dashboard": <layout or null>` and `"otherDashboards": bool`.
  - `func validateLayout(raw json.RawMessage, buttonExists func(string) bool) (json.RawMessage, error)` — the kinds table above; drops unknown button ids; refuses unknown kinds, sizes, a second singleton, >40 widgets, >64 KB, strings >200 chars, unknown opt keys.
  - `func layoutVars(raw json.RawMessage) []string` — the `var` of every value widget.
  - `func (h *Hub) pushValues()` — for each surface, sends `values` `{name: value}` for its layout's variables, only when they changed since the last push to that surface.

- [ ] **Step 1: Write the failing tests**: `TestValidateLayout` (table: default layout OK; unknown kind, `5x5`, two clocks, 41 widgets, a 201-char title, unknown opt key all refused; a deleted button id dropped), `TestValuesOnlyReferenced` (a surface whose layout has `value` for `nas.up` gets `{"nas.up": true}` and not `pc.cpu`; a missing variable is sent as null), `TestSaveFansOut` (two surfaces of one device: a save from one sends `dashboard` to the other and not to a third device's surface), `TestRemovedDeviceLayoutKept` (DELETE device → `List` shows it removed).
- [ ] **Step 2: Run** `go test ./internal/hub/ -run 'Layout|Values|FansOut|DeviceLayout'`; expect FAIL.
- [ ] **Step 3: Implement** `dashboard.go` and the wiring. `varList` replies with `h.Vars.Snapshot()`. `dashboardCopy` uses `Dashboards.Copy` with the surface's device name, then re-validates and replies with the layout. A surface keeps `layoutVars` and `lastValues` under `s.mirrorMu`'s sibling mutex.
- [ ] **Step 4: Run** `go test -race ./internal/...`; expect PASS.
- [ ] **Step 5: Commit** "Hub: Dashboard layouts, validation and values".

### Task 3: The board on the tablet

**Files:**
- Modify: `web/surface/index.html` (`#home` keeps the five cards, each gets `data-kind`), `web/surface/app.js` (new "board" section), `web/surface/style.css` (grid, size classes)

**Interfaces:**
- Consumes: Task 2 messages.
- Produces (inside app.js): `KINDS` (the table above, plus `name`, `category`, `render(card, w)`), `let board = {layout, editing:false}`, `function renderBoard()`, `function defaultLayout()`, `function onValues(map)`.

- [ ] **Step 1: Replace the fixed grid** in style.css (`.home` grid-template-areas, both orientations) with `grid-template-columns: repeat(var(--cols), 1fr); grid-auto-rows: var(--row); grid-auto-flow: row dense`, `--cols` 6 / 4 by orientation media query, and `.w` spans set inline from size (`grid-column: span min(w, var(--cols))`, `grid-row: span h`).
- [ ] **Step 2: Implement `renderBoard()`**: for each widget, reuse its card element (core kinds: the existing elements, moved; detached ones kept in a hidden holder so their render functions still work) or create one with `data-wid`; set size class `s-WxH`; remove cards no longer in the layout. Machine kinds render through the Monitoring `WIDGETS`/`machinePanel` functions for `opts.machine` (`selected` → `selected`); offline or unknown machine shows its name and "Offline". Value: title, value with unit, or a dot (green true/"up", red false/"down", grey otherwise); missing → "–". Buttons: up to four `.btn` built like `renderGrid` (reuse a factored `buildButton(b)` + `bindGestures` + `applyStates` over `.board .btn` too).
- [ ] **Step 3: Wire messages**: `ready` sets `board.layout` (or `defaultLayout()`), `dashboard` replaces it, `values` updates value cards, `stats` re-renders machine cards when the Dashboard is visible.
- [ ] **Step 4: Check in the browser pane** at 1280×800 and 800×1280: default layout matches today's arrangement; a hand-written layout with each kind renders; an offline machine card shows "Offline".
- [ ] **Step 5: Commit** "Tablet: Dashboard drawn from a layout".

### Task 4: Edit mode

**Files:**
- Modify: `web/surface/index.html` (pencil button in the bar, edit strip, sheet container), `web/surface/app.js`, `web/surface/style.css`

**Interfaces:**
- Consumes: Task 3 (`renderBoard`, `KINDS`), Task 2 requests.
- Produces: `startEdit()`, `endEdit(save: boolean)`, `openAddSheet()`, `openOptions(widget, isNew)`, `askCopyOrFresh()`.

- [ ] **Step 1: Enter/leave**: pencil (visible only in the `home` view) or a 600 ms press on empty board space calls `startEdit()` (copies the layout for Cancel). Done → `request('dashboardSave', …)`, then `endEdit`; Cancel or `setView` away → restore the copy.
- [ ] **Step 2: Card controls**: ✕ removes; size chip cycles `KINDS[kind].sizes`; tap on a card with options opens `openOptions`. Live inputs inside cards (music buttons, deck buttons) are inert while editing.
- [ ] **Step 3: Drag**: pointer events with capture; a ghost follows the finger; on move, the dragged widget is moved in the layout before the card whose centre is nearest, and `renderBoard()` runs so others make room.
- [ ] **Step 4: Sheets**: Add (catalog by category, singletons already present hidden, "Copy layout from…", "Reset to default"); options for machine (machines + "Picked in the top bar"), value (`varList` with a filter box, title, unit, style), buttons (config pages → buttons, page-switch buttons left out, max 4).
- [ ] **Step 5: First-run question**: when `ready` has no layout and `otherDashboards` is true, opening the Dashboard shows "Copy a layout from another tablet" (list from `dashboardList`) or "Start fresh"; either choice is saved.
- [ ] **Step 6: Check in the browser pane**: add/remove/resize/move/cancel/done, reload keeps it, rotate while editing, copy-from flow with a second paired device.
- [ ] **Step 7: Commit** "Tablet: edit the Dashboard".

### Task 5: Docs, changelog, review

- [ ] **Step 1**: Add a "Customising the Dashboard" section to the tablet docs (where the views are described) and an Unreleased CHANGELOG entry, through the human-writing skill and scanner.
- [ ] **Step 2**: `gofmt -l .`, `go vet ./...`, `go test -race ./...` clean.
- [ ] **Step 3**: Independent whole-branch review; fix; PR.
