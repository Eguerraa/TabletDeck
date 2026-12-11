# Writing an integration

This guide is for Go developers who want to add a built-in integration to TabletDeck. An integration runs inside the hub. It reads something on the local network, publishes the values as variables that buttons can show, and offers actions that buttons can run.

Everything lives in `internal/integrations`. One integration is one Go file plus a test. Nothing else in the codebase needs to change: the admin page builds its forms from the definition you register.

Good small files to read before you start:

| File | Shows |
|---|---|
| `wol.go` | An action-only integration with a list setting and a `select` parameter |
| `checks.go` | A polling loop with its own ticker and a "check now" action |
| `timer.go` | State kept on the hub, several actions, an injectable clock for tests |
| `dnsblock.go` | Two types sharing one implementation, the `poller` helper, `jsonAPI`, secrets and certificate pinning |
| `phase3_test.go` | The test harness and `httptest` fakes |

## How an integration is registered

Each file registers its definition from `init()`:

```go
func init() {
	register(Spec{Type: "wol", Name: "Wake-on-LAN", /* … */ New: func() Integration { return &wol{} }})
}
```

`register` stores the `Spec` in a package-level catalog keyed by `Type`. The admin API returns `Catalog()`, sorted by `Name`, at `GET /admin/api/integrations/catalog`, and the admin page uses it for three things:

- the list of types under Integrations → Add;
- the settings form of each configured instance;
- the action and parameter pickers in the button editor.

When a user adds an integration, the admin page gives the instance an id equal to the type (`wol`, then `wol2`, and so on). The user can change it. Ids may contain letters, digits, `-` and `_`, but no dots, and `local` is reserved. The id is the prefix of every variable the instance publishes.

## The definition

```go
type Spec struct {
	Type        string             // stable key stored in hub.json; never rename it
	Name        string             // shown in the admin page
	Description string             // shown under the name; say what it does and what the user must set up
	Internet    bool               // true if it talks to anything outside the LAN
	Settings    []Field            // the settings form
	Actions     []ActionSpec       // what buttons can call
	Variables   []string           // documentation only: names without the "<id>." prefix
	New         func() Integration // returns a fresh, unstarted instance
	Check       func(json.RawMessage) error // optional: refuses bad settings when the admin page saves
}
```

`Check` is for problems the form can't catch on its own, such as two list items that would publish the same variables. Its error is shown in the admin page and the config isn't saved. A `hub.json` edited by hand skips it, so `Run` should still cope with such settings.

`Type` ends up in users' config files, so treat it like an API name. `New` is called every time the hub starts or restarts the instance. Return a new value each time and don't share state between instances.

Write `Description` for the person filling in the form. Say where to find the address, token or password, which permissions the token needs, and which version of the other product is required. Existing descriptions are good models.

### Fields

`Field` describes one setting or one action parameter:

| Member | Meaning |
|---|---|
| `Key` | JSON key in the settings or params object |
| `Label` | Form label |
| `Type` | One of `string`, `number`, `bool`, `secret`, `select`, `list` |
| `Placeholder` | Example value shown in an empty input. Use generic values such as `192.168.1.10`. |
| `Help` | One line of help under the input |
| `Options` | Choices for a `select`, as `[]Opt{{Value: "on", Label: "On"}}` |
| `Fields` | For a `list`: the fields of each item |
| `Required` | Marks the field as required in the form. The hub does not enforce it, so check the value in `Run` or `Act` too. |
| `OptionsFrom` | For a `select` action parameter: fill the choices from a list setting, written `"<list key>.<item field>"`, for example `"devices.name"` |

How each type behaves:

- `string`, `number` and `bool` are stored in the instance's `settings` object in `hub.json`. Numbers arrive as JSON numbers.
- `secret` is never stored in `hub.json` and is not part of `env.Settings`. The admin page shows a write-only password box, and the value arrives in `env.Secrets[Key]`. See [Secrets](#secrets).
- `list` holds an array of objects. Each item is drawn with `Fields`, and the user can add and remove items. Decode it into a slice of structs.
- `select` draws a drop-down from `Options`, or, for an action parameter, from `OptionsFrom`.

### Actions

```go
type ActionSpec struct {
	Name   string  // passed to Act
	Label  string  // shown in the button editor
	Params []Field // optional parameters
}
```

The button editor lists the actions of the chosen instance and draws an input for each parameter. A `select` parameter gets a drop-down. All other parameter types get a plain text input, so parameter values are usually strings even when the field type is `number`. If a `select` parameter is not `Required`, the drop-down has an "All" entry that sends an empty string.

Actions without parameters also appear as test buttons on the instance's card in the admin page. They run the real action after a second click.

## The Integration interface

```go
type Integration interface {
	Run(ctx context.Context, env *Env) error
	Act(ctx context.Context, action string, params json.RawMessage) error
}
```

`Env` is what the hub passes to `Run`:

| Member | Use |
|---|---|
| `ID` | The instance id, such as `checks` or `nas2` |
| `Settings` | The raw settings JSON. Decode it with the `settings(env, &cfg)` helper. |
| `Secrets` | A copy of this instance's secrets, by field key |
| `SetVars(map[string]any)` | Publishes variables. Each call replaces all of this instance's variables. |
| `Logf(format, args...)` | Writes to the hub log with the instance id in front |
| `RunAction(ctx, machine, protocol.Action)` | Runs a regular button action (such as `open_url`) on a machine: `"local"` or an agent name |
| `SetError(error)` | Shows a problem on the instance's card in the admin page. `nil` clears it. |

### Lifecycle

The `Manager` in `integrations.go` keeps the running set in line with the config:

1. When an enabled instance appears in the config, the manager calls `spec.New()` and starts `Run` in a new goroutine with a fresh context.
2. When the instance's type, settings or secrets change, the manager cancels the context, removes all of its variables, and starts a new instance from `New()`. You never have to reload settings yourself.
3. When the instance is removed or turned off, the manager cancels the context and removes its variables.

Rules for `Run`:

- Block until `ctx` is done, then return `nil`. Errors returned after the context ends are ignored.
- If the settings are unusable, return an error. The manager shows it in the admin page. `fail(env, "set the address")` does both steps in one call.
- For problems that may go away (a device is offline, a password is wrong), call `env.SetError(err)` and keep running. Call `env.SetError(nil)` once things work again.
- An action-only integration can return early, but `wol.go` stores its settings and then waits on `<-ctx.Done()`, which keeps the code simple.
- A panic in `Run` is recovered and logged, but the instance then stays stopped until its config changes. Don't rely on it.
- Close what you open. Use `defer` for connections and log out of sessions when the context ends (`dnsblock.go` logs out of Pi-hole because it allows only a few sessions).

### Polling

Most integrations read a device on a timer. The `poller` helper in `helpers.go` does this:

```go
p := newPoller()                                  // in New()
return p.loop(ctx, env, 30*time.Second, fetch)    // at the end of Run
```

`loop` calls `fetch` right away, then on every tick and whenever something calls `p.Kick()`. After each call it publishes the returned map (if it is not nil) and passes the returned error to `env.SetError`, so a successful fetch clears an old error. After a kick it waits 300 ms first, so the device has time to apply a change before it is read back. Call `Kick()` at the end of an action that changes state.

`fetch` may return values and an error together, for example when one device of several does not answer. If it returns `nil` values with an error, the variables from the last good fetch stay in place.

Let the user set the interval with an `intervalSec` number field, and use a default of 15 or 30 seconds when the value is missing or below 5.

### Concurrency

`Act` runs on a different goroutine from `Run`, and several actions can run at once. Guard every field that both sides touch with a mutex, as `wol.go` and `dnsblock.go` do. An action can also arrive before `Run` has finished setting up. In that case return a clear error such as `errors.New("not connected yet")`.

The manager gives each `Act` call a 30-second timeout through `ctx`. Pass that context to every network call.

Run the tests with `-race` before you open a pull request.

## Publishing variables

Every value you pass to `env.SetVars` becomes a variable named `<id>.<key>`. If the instance id is `nas` and you publish `{"up": true, "disk.free": 120.0}`, buttons can use `{nas.up}` and `{nas.disk.free}`.

Naming rules:

- Use lowercase keys. Separate levels with dots, words with `_`: `vm.<name>.running`, `remaining_sec`.
- When a key comes from a name the user typed, pass it through `varName()` first. It turns `"My NAS"` into `"my-nas"`.
- List the keys in `Spec.Variables` without the id prefix, with placeholders for user-chosen parts: `"<name>.up"`.
- Keep keys stable between releases. Users write them into labels and alerts.

Value types:

- Use `string`, `bool` or `float64`. Convert counts to `float64` as the existing integrations do, so state rules and tests always compare the same type.
- Other numbers (`int`, `int64`…) are converted to `float64`. Maps, slices and structs are stored as their JSON text, which labels can show but rules can't compare usefully, so publish one variable per value instead.
- A key you leave out shows as `–` in button labels. Publish an empty string or `false` when a blank or "off" reads better.

`SetVars` replaces the whole set each time, so always pass every variable, not only the ones that changed. The store sends updates to tablets only when something actually changed, so publishing the same map every few seconds costs nothing.

## Actions run from buttons

A button that calls an integration has an action like this in `hub.json` (the admin page writes it for the user):

```json
{"type": "integration", "integration": "nas", "name": "refresh", "params": {"device": "Office PC"}}
```

The hub looks up the running instance by `integration` and calls `Act(ctx, name, params)`. In `Act`:

- Switch on `action` and return `ErrUnknownAction` for names you don't know.
- Read parameters with `params(raw)`. It returns a `map[string]string`, trims spaces, and converts JSON numbers and booleans to strings, so it works with values typed in the admin page and with hand-written JSON.
- Validate every parameter and return an error that tells the user what to fix, for example `"minutes must be between 1 and 1440"`.
- For a parameter that names one item from a list setting, `named(items, name, nameOf)` finds it case-insensitively and treats an empty name as "all items".
- Call `Kick()` on your poller after a change, so the buttons show the new state quickly.

The error you return goes back to whoever ran the action. Keep it short and specific.

## Secrets

Mark every credential and private link as `Type: "secret"`. The hub then handles them like this:

- Values are stored in `secrets.json` in the hub's data folder, with file mode `0600`, apart from `hub.json`. Users can share or commit `hub.json` without leaking them.
- The admin page can set or clear a secret but never read it back. It only learns which keys are set.
- Tablets never receive secrets. They get variables to display and button ids to press.
- Changing a secret restarts the instance, so `Run` always sees current values.
- Secrets of a removed instance are deleted.

In your code:

- Read secrets only from `env.Secrets`, once, in `Run`.
- Never publish a secret, or anything derived from it, as a variable.
- Never write a secret to the log or into an error message. Error bodies from the other service can echo credentials, so trim or rephrase them (`jsonAPI` cuts bodies to 200 characters; that is not a filter).
- If the other product supports a limited token or app password, ask for that in the description instead of an admin password.

## Network and safety rules

These are the project's ground rules from `CONTRIBUTING.md`, applied to integrations. A pull request that breaks one will not be merged.

**Local network only.** An integration talks to devices and services on the user's network. No relays, no tunnels, no opened router ports.

**No paid services and no required cloud account.** An integration must work with something the user can run at home without paying or signing up.

**Optional internet access is labelled.** If an integration contacts anything outside the LAN, set `Internet: true`. The admin page then shows "This integration contacts the internet" on its card. Also say in the description what is sent, as the weather integration does ("only the location is sent"), and mark it in `docs/integrations.md`. Such an integration does nothing until the user adds it.

**Destructive actions ask first.** Shutting down a VM, rebooting a machine or deleting anything needs a confirmation:

- Tell users in the description to turn on "Confirm" for the button. A button with `confirm: true` needs a second tap on the tablet.
- Give a destructive action a required parameter where it makes sense, as `proxmox.go` does with the guest name, so it can't be run against the wrong target by accident.
- Prefer a clean shutdown over a forced stop when the API offers both.

**Pin self-signed certificates; don't turn verification off.** Many home servers use HTTPS with a self-signed certificate. Never set `InsecureSkipVerify` on a client that sends credentials. Instead:

1. Add a `fingerprint` string setting ("Certificate SHA-256 fingerprint").
2. Build the client with `pveClient(cfg.Fingerprint)`. With an empty fingerprint it uses the system's trusted roots. With a fingerprint it checks the SHA-256 of the server's leaf certificate against it. `normFingerprint` accepts `AB:CD:…`, plain hex or `sha256:…`.
3. Optionally, wrap the first connection error with `explainTLS` so the user sees the fingerprint to paste. Its message currently names Proxmox, so you may need a variant with neutral wording.

The one exception today is `checks.go`, which accepts any certificate because it only tests reachability and sends no credentials.

**Safe defaults.** Anything that runs commands or changes state on a machine stays off until the owner turns it on.

**Generic examples.** Placeholders and tests use addresses like `192.168.1.10` or `example.com`, never real hosts, names or accounts.

## Testing

Tests must not use the network or real services. Fake the other side with `httptest.NewServer` and run the integration against it. `phase3_test.go` has a small harness you can use from any test in the package:

- `start(t, impl, settings, secrets)` runs `impl.Run` with a fake `Env` and records what it publishes, its last error and any `RunAction` calls. The run is cancelled when the test ends.
- `h.wait(what, cond)` polls the published variables for up to 4 seconds until `cond` returns true, and fails the test otherwise.
- `h.waitErr(substring)` waits for an error containing the text.
- `act(t, impl, action, params)` calls `Act` with a 5-second timeout.

For integrations with their own timing, make the clock injectable (as `timer.go` does with its `now` field) and call the step function directly instead of waiting.

A good test covers:

- values parsed from a realistic answer of the other service (copy the shape from its documentation; replace any real data);
- each action, checking what reached the fake server;
- authentication: the right header or login, and the error shown when the secret is wrong;
- an unknown action returning `ErrUnknownAction`.

Run:

```bash
go vet ./...
go test -race ./internal/integrations
```

## A complete example

This integration reads a JSON page from a device, for example a sensor at `http://192.168.1.50/status.json`, and publishes the values the user picks by path. It has an optional bearer token, supports a pinned certificate for HTTPS, and offers a "Read now" action. It uses only helpers that already exist in the package.

`internal/integrations/jsonvalue.go`:

```go
package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Reads one JSON document from a device on the network and publishes chosen values.
func init() {
	register(Spec{
		Type:        "jsonvalue",
		Name:        "HTTP JSON value",
		Description: "Reads a JSON page from a device on your network and publishes the values you pick, for example the temperature from a sensor's status page.",
		Settings: []Field{
			{Key: "url", Label: "Address of the JSON page", Type: "string", Placeholder: "http://192.168.1.50/status.json", Required: true},
			{Key: "token", Label: "Bearer token (optional)", Type: "secret"},
			{Key: "fingerprint", Label: "Certificate SHA-256 fingerprint (https only)", Type: "string", Placeholder: "AB:CD:…", Help: "Only for https with a self-signed certificate."},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "30"},
			{Key: "values", Label: "Values", Type: "list", Fields: []Field{
				{Key: "name", Label: "Name", Type: "string", Placeholder: "temperature", Required: true, Help: "Used in variable names: <id>.<name>"},
				{Key: "path", Label: "Path in the JSON", Type: "string", Placeholder: "sensors.0.temp", Required: true},
			}},
		},
		Actions:   []ActionSpec{{Name: "refresh", Label: "Read now"}},
		Variables: []string{"ok", "<name>"},
		New:       func() Integration { return &jsonValue{p: newPoller()} },
	})
}

type jsonValueItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type jsonValue struct {
	p poller
	// Set in Run and used only by fetch, which runs on the Run goroutine.
	api    *jsonAPI
	values []jsonValueItem
}

func (j *jsonValue) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		URL         string          `json:"url"`
		Fingerprint string          `json:"fingerprint"`
		IntervalSec int             `json:"intervalSec"`
		Values      []jsonValueItem `json:"values"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	if cfg.URL == "" {
		return fail(env, "set the address")
	}
	if cfg.IntervalSec < 5 {
		cfg.IntervalSec = 30
	}
	var auth func(*http.Request)
	if token := env.Secrets["token"]; token != "" {
		auth = func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	}
	client := pveClient(cfg.Fingerprint) // pins the certificate when a fingerprint is set
	client.Timeout = 10 * time.Second
	j.api = newJSONAPI(addrURL(cfg.URL, 0), client, auth)
	j.values = cfg.Values
	return j.p.loop(ctx, env, time.Duration(cfg.IntervalSec)*time.Second, j.fetch)
}

func (j *jsonValue) fetch(ctx context.Context) (map[string]any, error) {
	var doc any
	if err := j.api.do(ctx, "GET", "", nil, &doc); err != nil {
		return map[string]any{"ok": false}, err
	}
	out := map[string]any{"ok": true}
	var missing []string
	for _, it := range j.values {
		n := varName(it.Name)
		if n == "" || n == "ok" {
			continue
		}
		v, found := lookupPath(doc, it.Path)
		if !found {
			missing = append(missing, it.Path)
			continue
		}
		out[n] = v
	}
	if len(missing) > 0 {
		return out, fmt.Errorf("not found in the answer: %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// lookupPath follows "a.b.0.c" through decoded JSON and returns a string, bool or number.
func lookupPath(doc any, path string) (any, bool) {
	cur := doc
	for _, part := range strings.Split(path, ".") {
		switch x := cur.(type) {
		case map[string]any:
			v, ok := x[part]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			cur = x[i]
		default:
			return nil, false
		}
	}
	switch cur.(type) {
	case string, bool, float64:
		return cur, true
	}
	return nil, false
}

func (j *jsonValue) Act(_ context.Context, action string, _ json.RawMessage) error {
	if action != "refresh" {
		return ErrUnknownAction
	}
	j.p.Kick()
	return nil
}
```

Points worth noticing:

- `api` and `values` need no mutex: `Run` sets them before the loop starts, and only `fetch` reads them, on the same goroutine. `Act` touches only the poller, which is safe to use from any goroutine.
- When the request fails, `fetch` publishes only `ok = false`. Because `SetVars` replaces the whole set, the old readings disappear instead of showing stale numbers. Return `nil, err` instead if you prefer to keep the last values.
- A missing path still publishes the other values and reports the problem in the admin page.
- `lookupPath` returns only strings, booleans and numbers, so nothing unsafe reaches the variable store.

With the instance id `sensor` and a value named `temperature`, a button label could read `{sensor.temperature} °C`, and an alert could watch `sensor.ok == false`.

`internal/integrations/jsonvalue_test.go`:

```go
package integrations

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestJSONValue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"sensors":[{"temp":21.5}],"door":"closed"}`))
	}))
	defer srv.Close()

	j := &jsonValue{p: newPoller()}
	h := start(t, j, map[string]any{
		"url": srv.URL,
		"values": []map[string]any{
			{"name": "Temperature", "path": "sensors.0.temp"},
			{"name": "door", "path": "door"},
		},
	}, map[string]string{"token": "test-token"})
	v := h.wait("values", func(v map[string]any) bool { return v["temperature"] == 21.5 })
	if v["door"] != "closed" || v["ok"] != true {
		t.Errorf("vars: %v", v)
	}
	if err := act(t, j, "refresh", nil); err != nil {
		t.Fatal(err)
	}
	if err := act(t, j, "explode", nil); err != ErrUnknownAction {
		t.Errorf("unknown action: %v", err)
	}

	// Without the token the server answers 401, and the error reaches the admin page.
	bad := start(t, &jsonValue{p: newPoller()}, map[string]any{"url": srv.URL}, nil)
	bad.waitErr("HTTP 401")
}
```

## Pull request checklist

- [ ] One new file in `internal/integrations` with its `register` call in `init()`, plus a test file.
- [ ] `Type` is lowercase, unique and final. `Name` and `Description` are plain and tell the user what to set up.
- [ ] Every setting has a label, and a placeholder or help text where the format isn't obvious. Placeholders use generic values.
- [ ] Passwords, tokens and private links are `secret` fields. They are read from `env.Secrets` only, and never logged, published or put in error messages.
- [ ] `Run` blocks until `ctx` ends, returns `nil` then, and closes connections and sessions.
- [ ] Configuration problems use `fail(...)` or a returned error; temporary problems use `env.SetError` and clear it when they go away.
- [ ] The polling interval has a sensible default and a lower limit.
- [ ] Shared state between `Run` and `Act` is guarded, and `Act` handles being called before setup finishes.
- [ ] Variables are `string`, `bool` or `float64`, named `<id>.<name>` in lowercase, with user-chosen parts passed through `varName`, and listed in `Spec.Variables`.
- [ ] `Act` validates parameters, returns `ErrUnknownAction` for unknown names, and calls `Kick()` after a change.
- [ ] It talks only to the local network, or sets `Internet: true` and says in the description what leaves the network.
- [ ] It needs no paid service and no cloud account.
- [ ] Destructive actions take a required parameter, and the description tells users to turn on Confirm for the button.
- [ ] HTTPS with self-signed certificates uses a pinned fingerprint, not `InsecureSkipVerify`.
- [ ] Tests use `httptest` (or another local fake), cover values, actions and a wrong secret, and pass with `go test -race`.
- [ ] `go vet ./...` and `gofmt` are clean.
- [ ] A row for the integration is added to the table in `docs/integrations.md`.
- [ ] Test data, screenshots and examples contain no real addresses, names or accounts.
