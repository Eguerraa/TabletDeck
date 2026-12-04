package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"
)

// A focus timer that runs on the hub: Pomodoro cycles or a plain countdown.
func init() {
	register(Spec{
		Type:        "timer",
		Name:        "Focus timer (Pomodoro)",
		Description: "A countdown on the hub. Pomodoro cycles work and break sessions; Start runs a plain timer. Show {<id>.remaining} on a button, and add an alert on <id>.done to get a notification when time is up.",
		Settings: []Field{
			{Key: "workMin", Label: "Work session (minutes)", Type: "number", Placeholder: "25"},
			{Key: "breakMin", Label: "Short break (minutes)", Type: "number", Placeholder: "5"},
			{Key: "longBreakMin", Label: "Long break (minutes)", Type: "number", Placeholder: "15"},
			{Key: "rounds", Label: "Work sessions before a long break", Type: "number", Placeholder: "4"},
			{Key: "autoContinue", Label: "Start the next session automatically", Type: "bool"},
		},
		Actions: []ActionSpec{
			{Name: "pomodoro", Label: "Start / pause Pomodoro"},
			{Name: "start", Label: "Start a timer", Params: []Field{
				{Key: "minutes", Label: "Minutes", Type: "number", Placeholder: "10", Required: true},
				{Key: "label", Label: "Label", Type: "string", Placeholder: "Tea"},
			}},
			{Name: "pause", Label: "Pause / resume"},
			{Name: "skip", Label: "Skip to the next session"},
			{Name: "stop", Label: "Stop and reset"},
		},
		Variables: []string{"running", "paused", "phase", "label", "remaining", "remaining_sec", "progress", "round", "done", "completed"},
		New:       func() Integration { return &timer{} },
	})
}

type timerCfg struct {
	WorkMin      float64 `json:"workMin"`
	BreakMin     float64 `json:"breakMin"`
	LongBreakMin float64 `json:"longBreakMin"`
	Rounds       int     `json:"rounds"`
	AutoContinue bool    `json:"autoContinue"`
}

type timer struct {
	mu        sync.Mutex
	cfg       timerCfg
	env       *Env
	now       func() time.Time
	phase     string // "", work, break, long break, timer
	label     string
	total     time.Duration
	left      time.Duration // remaining when paused
	end       time.Time     // when running
	running   bool
	round     int // work sessions finished in this cycle
	completed int // work sessions finished today
	day       int
	doneUntil time.Time
	wake      chan struct{}
}

func (t *timer) Run(ctx context.Context, env *Env) error {
	var c timerCfg
	if err := settings(env, &c); err != nil {
		return fail(env, "%v", err)
	}
	if c.WorkMin <= 0 {
		c.WorkMin = 25
	}
	if c.BreakMin <= 0 {
		c.BreakMin = 5
	}
	if c.LongBreakMin <= 0 {
		c.LongBreakMin = 15
	}
	if c.Rounds <= 0 {
		c.Rounds = 4
	}
	t.mu.Lock()
	t.cfg, t.env, t.wake = c, env, make(chan struct{}, 1)
	if t.now == nil {
		t.now = time.Now
	}
	t.mu.Unlock()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		t.step()
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		case <-t.wake:
		}
	}
}

func (t *timer) mins(m float64) time.Duration { return time.Duration(m * float64(time.Minute)) }

// step advances the state and publishes variables.
func (t *timer) step() {
	t.mu.Lock()
	now := t.now()
	if d := now.YearDay(); d != t.day {
		t.day, t.completed = d, 0
	}
	if t.running && !now.Before(t.end) {
		t.finishLocked(now)
	}
	left := t.left
	if t.running {
		left = t.end.Sub(now)
	}
	sec := int((left + time.Second - 1) / time.Second)
	progress := 0.0
	if t.total > 0 {
		progress = round1(100 * (1 - float64(left)/float64(t.total)))
	}
	v := map[string]any{
		"running":       t.running,
		"paused":        !t.running && t.phase != "",
		"phase":         t.phase,
		"label":         t.label,
		"remaining":     "",
		"remaining_sec": float64(sec),
		"progress":      progress,
		"round":         float64(t.round),
		"done":          now.Before(t.doneUntil),
		"completed":     float64(t.completed),
	}
	if t.phase != "" {
		v["remaining"] = mmss(sec)
	}
	env := t.env
	t.mu.Unlock()
	if env != nil {
		env.SetVars(v)
	}
}

func (t *timer) finishLocked(now time.Time) {
	t.doneUntil = now.Add(time.Minute)
	switch t.phase {
	case "work":
		t.round++
		t.completed++
		if t.round >= t.cfg.Rounds {
			t.round = 0
			t.setLocked("long break", "Long break", t.mins(t.cfg.LongBreakMin), now)
		} else {
			t.setLocked("break", "Break", t.mins(t.cfg.BreakMin), now)
		}
		t.running = t.cfg.AutoContinue
	case "break", "long break":
		t.setLocked("work", "Focus", t.mins(t.cfg.WorkMin), now)
		t.running = t.cfg.AutoContinue
	default:
		t.phase, t.label, t.total, t.left, t.running = "", "", 0, 0, false
	}
}

func (t *timer) setLocked(phase, label string, d time.Duration, now time.Time) {
	t.phase, t.label, t.total, t.left = phase, label, d, d
	t.end = now.Add(d)
}

func (t *timer) Act(_ context.Context, action string, raw json.RawMessage) error {
	t.mu.Lock()
	now := t.now()
	switch action {
	case "pomodoro":
		switch {
		case t.phase == "" || t.phase == "timer":
			t.round = 0
			t.setLocked("work", "Focus", t.mins(t.cfg.WorkMin), now)
			t.running = true
		default:
			t.toggleLocked(now)
		}
	case "start":
		p := params(raw)
		m, err := strconv.ParseFloat(p["minutes"], 64)
		if err != nil || m <= 0 || m > 24*60 {
			t.mu.Unlock()
			return fmt.Errorf("minutes must be between 1 and 1440")
		}
		label := p["label"]
		if label == "" {
			label = "Timer"
		}
		t.setLocked("timer", label, t.mins(m), now)
		t.running = true
	case "pause":
		if t.phase != "" {
			t.toggleLocked(now)
		}
	case "skip":
		if t.phase != "" {
			// Skipping is explicit, so the next session starts right away.
			t.finishLocked(now)
			t.doneUntil = time.Time{}
			t.running = t.phase != ""
		}
	case "stop":
		t.phase, t.label, t.total, t.left, t.running, t.round = "", "", 0, 0, false, 0
		t.doneUntil = time.Time{}
	default:
		t.mu.Unlock()
		return ErrUnknownAction
	}
	wake := t.wake
	t.mu.Unlock()
	if wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	return nil
}

func (t *timer) toggleLocked(now time.Time) {
	if t.running {
		t.left = t.end.Sub(now)
		t.running = false
	} else {
		t.end = now.Add(t.left)
		t.running = true
	}
}
