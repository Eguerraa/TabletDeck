package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func init() {
	register(Spec{
		Type:        "clocks",
		Name:        "World clocks",
		Description: "The time in other places, for buttons like {<id>.london.time}. Uses time-zone names such as Europe/London, America/New_York or Asia/Tokyo. Use <name>.hour in a condition to colour a tile outside working hours.",
		Settings: []Field{
			{Key: "clocks", Label: "Clocks", Type: "list", Fields: []Field{
				{Key: "name", Label: "Name", Type: "string", Placeholder: "London", Required: true},
				{Key: "timezone", Label: "Time zone", Type: "string", Placeholder: "Europe/London", Required: true},
			}},
			{Key: "twelveHour", Label: "12-hour clock (3:05 PM)", Type: "bool"},
		},
		Variables: []string{"<name>.time", "<name>.day", "<name>.date", "<name>.hour", "<name>.offset"},
		New:       func() Integration { return &clocks{} },
	})
}

type clockCfg struct {
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
}

type clocks struct {
	now func() time.Time
}

type clock struct {
	key string
	loc *time.Location
}

func (c *clocks) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		Clocks     []clockCfg `json:"clocks"`
		TwelveHour bool       `json:"twelveHour"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	if c.now == nil {
		c.now = time.Now
	}
	var list []clock
	var bad []string
	for _, cc := range cfg.Clocks {
		k := varName(cc.Name)
		loc, err := time.LoadLocation(strings.TrimSpace(cc.Timezone))
		if k == "" || err != nil || strings.TrimSpace(cc.Timezone) == "" {
			bad = append(bad, fmt.Sprintf("%q", cc.Timezone))
			continue
		}
		list = append(list, clock{k, loc})
	}
	if len(bad) > 0 {
		env.SetError(fmt.Errorf("unknown time zone %s (use names like Europe/London)", strings.Join(bad, ", ")))
	} else {
		env.SetError(nil)
	}
	layout := "15:04"
	if cfg.TwelveHour {
		layout = "3:04 PM"
	}
	for {
		env.SetVars(clockVars(list, c.now(), layout))
		// Wake just after the next minute starts.
		now := c.now()
		wait := now.Truncate(time.Minute).Add(time.Minute + 200*time.Millisecond).Sub(now)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

func clockVars(list []clock, now time.Time, layout string) map[string]any {
	v := map[string]any{}
	_, localOff := now.Zone()
	for _, c := range list {
		t := now.In(c.loc)
		_, off := t.Zone()
		diff := float64(off-localOff) / 3600
		offset := "same time"
		if diff != 0 {
			offset = strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%+.1f", diff), "0"), ".") + "h"
		}
		v[c.key+".time"] = t.Format(layout)
		v[c.key+".day"] = t.Format("Mon")
		v[c.key+".date"] = t.Format("Jan 2")
		v[c.key+".hour"] = float64(t.Hour())
		v[c.key+".offset"] = offset
	}
	return v
}

func (c *clocks) Act(context.Context, string, json.RawMessage) error { return ErrUnknownAction }
