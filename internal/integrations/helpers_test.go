package integrations

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestRetryDelays(t *testing.T) {
	every := 15 * time.Minute
	// 10 s, 30 s, 60 s, then doubling until the regular interval takes over.
	for n, want := range []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 0, 0, 0} {
		if got := retryDelay(n, every); got != want {
			t.Errorf("failure %d: %v, want %v", n+1, got, want)
		}
	}
	if got := retryDelay(1000, every); got != 0 {
		t.Errorf("many failures: %v", got)
	}
	if got := retryDelay(0, 5*time.Second); got != 0 {
		t.Errorf("interval shorter than the first retry: %v", got)
	}

	var r retrier
	defer r.stop()
	if r.next(true, every) == nil || r.next(true, every) == nil || r.fails != 2 {
		t.Fatal("failures should schedule retries")
	}
	if r.next(false, every) != nil || r.fails != 0 {
		t.Fatal("a success should reset the retries")
	}
}

// After a failed poll the poller tries again soon, not after the whole interval (#67).
func TestPollerRetriesSoonAfterAnError(t *testing.T) {
	old := retryDelays
	retryDelays = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	defer func() { retryDelays = old }()

	var mu sync.Mutex
	calls := 0
	var lastErr error
	env := &Env{SetVars: func(map[string]any) {}, SetError: func(err error) { mu.Lock(); lastErr = err; mu.Unlock() }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := newPoller()
	done := make(chan struct{})
	go func() {
		_ = p.loop(ctx, env, time.Hour, func(context.Context) (map[string]any, error) {
			mu.Lock()
			defer mu.Unlock()
			calls++
			if calls < 3 {
				return nil, errors.New("network is down")
			}
			return map[string]any{"ok": true}, nil
		})
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		c, e := calls, lastErr
		mu.Unlock()
		if c >= 3 && e == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 2 s: %d polls, error %v", c, e)
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if calls != 3 {
		t.Errorf("polled %d times; after a success it should wait for the interval", calls)
	}
	mu.Unlock()
	cancel()
	<-done
}

// A 4xx answer (bad token, rate limit) isn't retried quickly; other failures are.
func TestRefusedByServer(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&httpError{Code: 401}, true},
		{fmt.Errorf("weather: %w", &httpError{Code: 429}), true},
		{&httpError{Code: 503}, false},
		{errors.New("timed out"), false},
	} {
		if got := refusedByServer(c.err); got != c.want {
			t.Errorf("%v: %v, want %v", c.err, got, c.want)
		}
	}
}
