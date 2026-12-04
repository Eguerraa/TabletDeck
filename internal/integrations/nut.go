package integrations

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// UPS status from a NUT server (Network UPS Tools), over its plain-text protocol:
// https://networkupstools.org/docs/developer-guide.chunked/net-protocol.html
func init() {
	register(Spec{
		Type:        "nut",
		Name:        "UPS (Network UPS Tools)",
		Description: "Battery charge, runtime and whether the power is out, from a NUT server (a NAS, Raspberry Pi or Home Assistant add-on). Add an alert on <id>.on_battery.",
		Settings: []Field{
			{Key: "address", Label: "NUT server", Type: "string", Placeholder: "192.168.1.10:3493", Required: true},
			{Key: "ups", Label: "UPS name", Type: "string", Placeholder: "ups", Help: "As in ups.conf. Leave empty to use the first one."},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "10"},
		},
		Variables: []string{"status", "online", "on_battery", "low_battery", "charge", "runtime_min", "load", "input_voltage", "model"},
		New:       func() Integration { return &nut{p: newPoller()} },
	})
}

type nut struct{ p poller }

func (n *nut) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		Address     string `json:"address"`
		UPS         string `json:"ups"`
		IntervalSec int    `json:"intervalSec"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	addr := strings.TrimSpace(cfg.Address)
	if addr == "" {
		return fail(env, "set the NUT server address")
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, "3493")
	}
	if cfg.IntervalSec < 2 {
		cfg.IntervalSec = 10
	}
	ups := strings.TrimSpace(cfg.UPS)
	return n.p.loop(ctx, env, time.Duration(cfg.IntervalSec)*time.Second, func(ctx context.Context) (map[string]any, error) {
		vars, name, err := nutQuery(ctx, addr, ups)
		if err != nil {
			return nil, err
		}
		ups = name
		return nutVars(vars), nil
	})
}

// nutQuery reads all variables of one UPS (the first one if ups is empty).
func nutQuery(ctx context.Context, addr, ups string) (map[string]string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, "", shortNetErr(err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	r := bufio.NewReader(conn)
	list := func(cmd, end string) ([]string, error) {
		if _, err := fmt.Fprintf(conn, "%s\n", cmd); err != nil {
			return nil, err
		}
		var lines []string
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				return nil, err
			}
			l = strings.TrimRight(l, "\r\n")
			if strings.HasPrefix(l, "ERR ") {
				return nil, nutErr(strings.TrimPrefix(l, "ERR "))
			}
			if l == end {
				return lines, nil
			}
			if !strings.HasPrefix(l, "BEGIN ") {
				lines = append(lines, l)
			}
		}
	}
	if ups == "" {
		lines, err := list("LIST UPS", "END LIST UPS")
		if err != nil {
			return nil, "", err
		}
		for _, l := range lines {
			if f := nutFields(l); len(f) >= 2 && f[0] == "UPS" {
				ups = f[1]
				break
			}
		}
		if ups == "" {
			return nil, "", errors.New("the NUT server has no UPS")
		}
	}
	lines, err := list("LIST VAR "+ups, "END LIST VAR "+ups)
	if err != nil {
		return nil, "", err
	}
	fmt.Fprintf(conn, "LOGOUT\n")
	out := map[string]string{}
	for _, l := range lines {
		if f := nutFields(l); len(f) >= 4 && f[0] == "VAR" {
			out[f[2]] = f[3]
		}
	}
	return out, ups, nil
}

// nutFields splits a protocol line, honouring "quoted values" with \" escapes.
func nutFields(l string) []string {
	var out []string
	var b strings.Builder
	inQ, esc, has := false, false, false
	for _, c := range l {
		switch {
		case esc:
			b.WriteRune(c)
			esc = false
		case c == '\\' && inQ:
			esc = true
		case c == '"':
			inQ = !inQ
			has = true
		case c == ' ' && !inQ:
			if has || b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
				has = false
			}
		default:
			b.WriteRune(c)
		}
	}
	if has || b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

func nutErr(code string) error {
	switch code {
	case "UNKNOWN-UPS":
		return errors.New("the NUT server has no UPS with that name")
	case "ACCESS-DENIED":
		return errors.New("the NUT server refused access (check LISTEN and allowed hosts in upsd.conf)")
	case "DATA-STALE", "DRIVER-NOT-CONNECTED":
		return errors.New("the NUT server has lost contact with the UPS (" + strings.ToLower(code) + ")")
	}
	return errors.New("NUT: " + code)
}

func nutVars(m map[string]string) map[string]any {
	num := func(k string) (float64, bool) {
		f, err := strconv.ParseFloat(m[k], 64)
		return f, err == nil
	}
	status := m["ups.status"]
	flags := map[string]bool{}
	for _, f := range strings.Fields(status) {
		flags[f] = true
	}
	v := map[string]any{
		"status":      status,
		"online":      flags["OL"],
		"on_battery":  flags["OB"],
		"low_battery": flags["LB"],
		"model":       strings.TrimSpace(m["ups.mfr"] + " " + m["ups.model"]),
	}
	if f, ok := num("battery.charge"); ok {
		v["charge"] = f
	}
	if f, ok := num("battery.runtime"); ok {
		v["runtime_min"] = float64(int(f / 60))
	}
	if f, ok := num("ups.load"); ok {
		v["load"] = f
	}
	if f, ok := num("input.voltage"); ok {
		v["input_voltage"] = round1(f)
	}
	return v
}

func (n *nut) Act(context.Context, string, json.RawMessage) error { return ErrUnknownAction }
