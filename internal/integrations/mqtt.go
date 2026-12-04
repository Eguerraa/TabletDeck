package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

func init() {
	register(Spec{
		Type:        "mqtt",
		Name:        "MQTT",
		Description: "Reads values from MQTT topics (Zigbee2MQTT, Tasmota, ESPHome, Frigate…) and publishes messages from buttons. Each subscription becomes a variable; give a JSON field to pick one value out of a JSON message.",
		Settings: []Field{
			{Key: "broker", Label: "Broker", Type: "string", Placeholder: "tcp://192.168.1.10:1883", Required: true, Help: "tcp://host:1883, or ssl://host:8883 for TLS"},
			{Key: "username", Label: "Username", Type: "string"},
			{Key: "password", Label: "Password", Type: "secret"},
			{Key: "subscriptions", Label: "Values to read", Type: "list", Fields: []Field{
				{Key: "name", Label: "Name", Type: "string", Placeholder: "office-temp", Required: true},
				{Key: "topic", Label: "Topic", Type: "string", Placeholder: "zigbee2mqtt/office_sensor", Required: true},
				{Key: "field", Label: "JSON field (optional)", Type: "string", Placeholder: "temperature or state.on"},
			}},
		},
		Actions: []ActionSpec{
			{Name: "publish", Label: "Publish a message", Params: []Field{
				{Key: "topic", Label: "Topic", Type: "string", Placeholder: "zigbee2mqtt/desk_lamp/set", Required: true},
				{Key: "payload", Label: "Message", Type: "string", Placeholder: `{"state":"TOGGLE"}`},
				{Key: "retain", Label: "Retain", Type: "select", Options: []Opt{{"false", "No"}, {"true", "Yes"}}},
			}},
		},
		Variables: []string{"connected", "<name>"},
		New:       func() Integration { return &mqttInt{} },
	})
}

type mqttSub struct {
	Name  string `json:"name"`
	Topic string `json:"topic"`
	Field string `json:"field"`
}

type mqttInt struct {
	mu     sync.Mutex
	client mqtt.Client
	vals   map[string]any
	env    *Env
}

func (m *mqttInt) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		Broker        string    `json:"broker"`
		Username      string    `json:"username"`
		Subscriptions []mqttSub `json:"subscriptions"`
	}
	if err := settings(env, &cfg); err != nil {
		return fail(env, "%v", err)
	}
	broker := strings.TrimSpace(cfg.Broker)
	if broker == "" {
		return fail(env, "set the broker address")
	}
	if !strings.Contains(broker, "://") {
		broker = "tcp://" + broker
	}
	if !strings.Contains(strings.SplitN(broker, "://", 2)[1], ":") {
		if strings.HasPrefix(broker, "ssl://") || strings.HasPrefix(broker, "tls://") {
			broker += ":8883"
		} else {
			broker += ":1883"
		}
	}
	m.mu.Lock()
	m.env, m.vals = env, map[string]any{"connected": false}
	m.mu.Unlock()

	subs := map[string][]mqttSub{} // topic -> subscriptions
	for _, s := range cfg.Subscriptions {
		if varName(s.Name) != "" && strings.TrimSpace(s.Topic) != "" {
			t := strings.TrimSpace(s.Topic)
			subs[t] = append(subs[t], s)
		}
	}
	opts := mqtt.NewClientOptions().
		AddBroker(broker).
		SetClientID(fmt.Sprintf("tabletdeck-%s-%d", env.ID, time.Now().UnixNano()%100000)).
		SetUsername(cfg.Username).
		SetPassword(env.Secrets["password"]).
		SetAutoReconnect(true). // after the first connect; the first one is retried below
		SetMaxReconnectInterval(time.Minute).
		SetConnectTimeout(8 * time.Second).
		SetKeepAlive(30 * time.Second).
		SetCleanSession(true)
	opts.SetOnConnectHandler(func(c mqtt.Client) {
		env.SetError(nil)
		m.set("connected", true)
		for topic, list := range subs {
			list := list
			c.Subscribe(topic, 0, func(_ mqtt.Client, msg mqtt.Message) {
				for _, s := range list {
					if v, ok := mqttValue(msg.Payload(), s.Field); ok {
						m.set(varName(s.Name), v)
					}
				}
			})
		}
	})
	opts.SetConnectionLostHandler(func(_ mqtt.Client, err error) {
		m.set("connected", false)
		env.SetError(fmt.Errorf("connection lost: %v", err))
	})
	c := mqtt.NewClient(opts)
	m.mu.Lock()
	m.client = c
	m.mu.Unlock()
	// Connect, reporting each failure (a wrong password shows up right away), with backoff.
	for wait := 2 * time.Second; ; wait = min(wait*2, time.Minute) {
		tok := c.Connect()
		select {
		case <-tok.Done():
		case <-ctx.Done():
			return nil
		}
		if err := tok.Error(); err == nil {
			break
		} else {
			env.SetError(mqttErr(err))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
	<-ctx.Done()
	c.Disconnect(250)
	return nil
}

func mqttErr(err error) error {
	s := err.Error()
	if strings.Contains(s, "not Authorized") || strings.Contains(s, "bad user name or password") {
		return errors.New("the broker refused the username or password")
	}
	return shortNetErr(err)
}

func (m *mqttInt) set(k string, v any) {
	m.mu.Lock()
	m.vals[k] = v
	cp := make(map[string]any, len(m.vals))
	for a, b := range m.vals {
		cp[a] = b
	}
	env := m.env
	m.mu.Unlock()
	env.SetVars(cp)
}

// mqttValue turns a payload into a variable: numbers and booleans become typed values;
// field picks a value out of a JSON object ("state.on").
func mqttValue(payload []byte, field string) (any, bool) {
	field = strings.TrimSpace(field)
	if field == "" {
		return scalar(strings.TrimSpace(string(payload))), true
	}
	var cur any
	if err := json.Unmarshal(payload, &cur); err != nil {
		return nil, false
	}
	for _, part := range strings.Split(field, ".") {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = obj[part]; !ok {
			return nil, false
		}
	}
	switch x := cur.(type) {
	case string:
		return scalar(x), true
	case float64, bool:
		return x, true
	case nil:
		return "", true
	default:
		b, _ := json.Marshal(x)
		return string(b), true
	}
}

// scalar reads "21.5" as a number and "true"/"ON"/"online" style words as booleans.
func scalar(s string) any {
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	switch strings.ToLower(s) {
	case "true", "on", "online", "open":
		return true
	case "false", "off", "offline", "closed":
		return false
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func (m *mqttInt) Act(_ context.Context, action string, raw json.RawMessage) error {
	if action != "publish" {
		return ErrUnknownAction
	}
	p := params(raw)
	topic := p["topic"]
	if topic == "" || strings.ContainsAny(topic, "+#") {
		return errors.New("give a topic to publish to (no + or # wildcards)")
	}
	m.mu.Lock()
	c := m.client
	m.mu.Unlock()
	if c == nil || !c.IsConnected() {
		return errors.New("not connected to the broker")
	}
	tok := c.Publish(topic, 0, p["retain"] == "true", p["payload"])
	if !tok.WaitTimeout(5 * time.Second) {
		return errors.New("the broker didn't accept the message in time")
	}
	return tok.Error()
}
