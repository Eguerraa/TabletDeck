package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// wsConn is a small JSON-over-WebSocket client shared by the Home Assistant and OBS
// integrations: one reader goroutine, request/response matching by id, and events.
type wsConn struct {
	c       *websocket.Conn
	mu      sync.Mutex // serialises writes
	pending sync.Map   // id -> chan json.RawMessage
	seq     atomic.Int64
	events  chan json.RawMessage
	done    chan struct{}
	err     error
}

func dialWS(ctx context.Context, url string) (*wsConn, error) {
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(dctx, url, nil)
	if err != nil {
		// "failed to WebSocket dial: failed to send handshake request: Get …: dial tcp …: connect: connection refused"
		// → "can't connect to ws://…: connection refused"
		msg := err.Error()
		if i := strings.LastIndex(msg, ": "); i >= 0 {
			msg = msg[i+2:]
		}
		return nil, fmt.Errorf("can't connect to %s: %s", url, msg)
	}
	c.SetReadLimit(16 << 20) // Home Assistant's get_states can be large
	return &wsConn{c: c, events: make(chan json.RawMessage, 256), done: make(chan struct{})}, nil
}

func (w *wsConn) close() { w.c.CloseNow() }

func (w *wsConn) send(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return w.c.Write(wctx, websocket.MessageText, b)
}

func (w *wsConn) read(ctx context.Context) (json.RawMessage, error) {
	_, b, err := w.c.Read(ctx)
	return b, err
}

// loop reads messages; idOf extracts a response id ("" for events).
func (w *wsConn) loop(ctx context.Context, idOf func(json.RawMessage) string) {
	defer close(w.done)
	for {
		b, err := w.read(ctx)
		if err != nil {
			w.err = err
			return
		}
		if id := idOf(b); id != "" {
			if ch, ok := w.pending.LoadAndDelete(id); ok {
				ch.(chan json.RawMessage) <- b
				continue
			}
		}
		select {
		case w.events <- b:
		default: // drop events if nobody keeps up
		}
	}
}

// request sends msg (which must carry id) and waits for the response with that id.
func (w *wsConn) request(ctx context.Context, id string, msg any) (json.RawMessage, error) {
	ch := make(chan json.RawMessage, 1)
	w.pending.Store(id, ch)
	defer w.pending.Delete(id)
	if err := w.send(ctx, msg); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	select {
	case b := <-ch:
		return b, nil
	case <-w.done:
		return nil, errors.New("connection closed")
	case <-ctx.Done():
		return nil, errors.New("no answer in time")
	}
}

// reconnect runs session until ctx ends, waiting between attempts and logging failures.
func reconnect(ctx context.Context, env *Env, session func(context.Context) error) error {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if time.Since(start) > time.Minute {
			backoff = 2 * time.Second
		}
		env.Logf("disconnected: %v; retrying in %s", err, backoff)
		env.SetError(err)
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return nil
		}
		if backoff < time.Minute {
			backoff *= 2
		}
	}
	return nil
}
