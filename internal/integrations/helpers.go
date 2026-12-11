package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// poller calls a fetch function now, on a timer and whenever kicked (after an action),
// and publishes the result.
type poller struct {
	kick chan struct{}
}

func newPoller() poller { return poller{kick: make(chan struct{}, 1)} }

// Kick asks for a refresh soon. Safe to call before the loop starts.
func (p *poller) Kick() {
	if p.kick == nil {
		return
	}
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

// retryDelays are the waits after the first, second and third failed poll in a row; later ones
// double the last. A hub that starts before the network is up gets its data within seconds
// instead of after a whole interval (#67). A var so tests can shorten it.
var retryDelays = []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second}

// retrier schedules quick retries after failures, never later than the regular interval.
type retrier struct {
	fails int
	t     *time.Timer
}

// next returns a channel that fires when it's time to retry, or nil (never fires) after a
// success or when the regular interval comes first anyway.
func (r *retrier) next(failed bool, every time.Duration) <-chan time.Time {
	r.stop()
	if !failed {
		r.fails = 0
		return nil
	}
	d := retryDelay(r.fails, every)
	r.fails++
	if d == 0 {
		return nil
	}
	r.t = time.NewTimer(d)
	return r.t.C
}

// refusedByServer reports a 4xx answer (a wrong token, a rate limit): asking again in a few
// seconds won't help and may make a rate limit worse, so it waits for the regular interval.
func refusedByServer(err error) bool {
	c := statusCode(err)
	return c >= 400 && c < 500
}

// retryDelay is the wait after the n+1th failure in a row, or 0 when the regular interval
// comes first anyway.
func retryDelay(n int, every time.Duration) time.Duration {
	var d time.Duration
	if n < len(retryDelays) {
		d = retryDelays[n]
	} else {
		d = retryDelays[len(retryDelays)-1]
		for i := len(retryDelays); i <= n && d < every; i++ {
			d *= 2
		}
	}
	if d >= every {
		return 0
	}
	return d
}

func (r *retrier) stop() {
	if r.t != nil {
		r.t.Stop()
		r.t = nil
	}
}

func (p *poller) loop(ctx context.Context, env *Env, every time.Duration, fetch func(context.Context) (map[string]any, error)) error {
	t := time.NewTicker(every)
	defer t.Stop()
	var retry retrier
	defer retry.stop()
	for {
		v, err := fetch(ctx)
		if ctx.Err() != nil {
			return nil
		}
		// A fetch may return values and an error together (e.g. one device of several is down).
		if v != nil {
			env.SetVars(v)
		}
		env.SetError(err)
		again := retry.next(err != nil && !refusedByServer(err), every)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-again:
		case <-p.kick:
			// Let the device apply the change before reading it back.
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
}

// httpError is a non-2xx answer.
type httpError struct {
	Code int
	Body string
}

func (e *httpError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("HTTP %d: %s", e.Code, e.Body)
	}
	return fmt.Sprintf("HTTP %d", e.Code)
}

func statusCode(err error) int {
	var he *httpError
	if errors.As(err, &he) {
		return he.Code
	}
	return 0
}

// jsonAPI is a small JSON-over-HTTP client.
type jsonAPI struct {
	base   string
	client *http.Client
	auth   func(*http.Request) // adds credentials; may be nil
}

func newJSONAPI(base string, client *http.Client, auth func(*http.Request)) *jsonAPI {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &jsonAPI{base: strings.TrimRight(strings.TrimSpace(base), "/"), client: client, auth: auth}
}

// do sends body (if not nil) as JSON and decodes the answer into out (if not nil).
func (a *jsonAPI) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "TabletDeck")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.auth != nil {
		a.auth(req)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return shortNetErr(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 200 {
			msg = msg[:200] + "…"
		}
		return &httpError{Code: resp.StatusCode, Body: msg}
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("unexpected answer: %w", err)
	}
	return nil
}

// shortNetErr trims Go's long "Get \"http://…\": dial tcp …" errors.
// refused reports a refused connection. Windows words it differently from macOS and Linux
// ("No connection could be made because the target machine actively refused it").
func refused(err error) bool {
	s := err.Error()
	return strings.Contains(s, "connection refused") || strings.Contains(s, "actively refused")
}

func shortNetErr(err error) error {
	s := err.Error()
	switch {
	case refused(err):
		return errors.New("connection refused (is it running, and is the address right?)")
	case strings.Contains(s, "no such host"):
		return errors.New("unknown host name")
	case strings.Contains(s, "Client.Timeout") || strings.Contains(s, "i/o timeout") || strings.Contains(s, "deadline exceeded"):
		return errors.New("timed out")
	case strings.Contains(s, "no route to host") || strings.Contains(s, "host is down") ||
		strings.Contains(s, "unreachable host") || strings.Contains(s, "unreachable network"): // Windows wording
		return errors.New("no route to host")
	}
	return err
}

// addrURL turns "192.168.1.5" or "192.168.1.5:9123" into "http://192.168.1.5:9123".
func addrURL(addr string, defPort int) string {
	addr = strings.TrimRight(strings.TrimSpace(addr), "/")
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		return addr
	}
	if defPort > 0 && !strings.Contains(addr, ":") {
		addr += ":" + strconv.Itoa(defPort)
	}
	return "http://" + addr
}

// round1 keeps one decimal.
func round1(f float64) float64 {
	if f < 0 {
		return -float64(int(-f*10+0.5)) / 10
	}
	return float64(int(f*10+0.5)) / 10
}

// clampInt limits v to [lo, hi].
func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// relative parses "50" (absolute) or "+10" / "-10" (relative to cur).
func relative(s string, cur int) (int, error) {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%"))
	n, err := strconv.Atoi(strings.TrimPrefix(s, "+"))
	if err != nil {
		return 0, fmt.Errorf("%q is not a number (use 50, +10 or -10)", s)
	}
	if strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-") {
		return cur + n, nil
	}
	return n, nil
}

// settings decodes env.Settings into v.
func settings(env *Env, v any) error {
	if len(env.Settings) == 0 {
		return nil
	}
	if err := json.Unmarshal(env.Settings, v); err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	return nil
}

// fail reports a configuration problem and stops the integration.
func fail(env *Env, msg string, args ...any) error {
	err := fmt.Errorf(msg, args...)
	env.SetError(err)
	return err
}

// params decodes action parameters (strings, as the admin app stores them).
func params(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	for k, v := range m {
		switch x := v.(type) {
		case string:
			out[k] = strings.TrimSpace(x)
		case float64:
			out[k] = strconv.FormatFloat(x, 'f', -1, 64)
		case bool:
			out[k] = strconv.FormatBool(x)
		}
	}
	return out
}

// named finds an item by name (case-insensitive); empty name means "all".
func named[T any](items []T, name string, nameOf func(T) string) ([]T, error) {
	if name == "" {
		if len(items) == 0 {
			return nil, errors.New("nothing configured")
		}
		return items, nil
	}
	for _, it := range items {
		if strings.EqualFold(nameOf(it), name) || varName(nameOf(it)) == varName(name) {
			return []T{it}, nil
		}
	}
	return nil, fmt.Errorf("no %q configured", name)
}

// mmss formats seconds as "mm:ss" (or "h:mm:ss").
func mmss(sec int) string {
	if sec < 0 {
		sec = 0
	}
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	}
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}
