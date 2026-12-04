package integrations

import (
	"bytes"
	"net"
	"sync"
	"testing"
	"time"

	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"
)

// TestMQTT runs against a real in-process broker with a username and password.
func TestMQTT(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	srv := mochi.New(&mochi.Options{InlineClient: true})
	srv.AddHook(new(auth.Hook), &auth.Options{Ledger: &auth.Ledger{
		Auth: auth.AuthRules{{Username: "deck", Password: "pw", Allow: true}},
		ACL:  auth.ACLRules{{Username: "deck", Filters: auth.Filters{"#": auth.ReadWrite}}},
	}})
	if err := srv.AddListener(listeners.NewTCP(listeners.Config{ID: "t", Address: addr})); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })

	var mu sync.Mutex
	var got []string
	srv.Subscribe("lamp/set", 1, func(_ *mochi.Client, _ packets.Subscription, pk packets.Packet) {
		mu.Lock()
		got = append(got, pk.TopicName+" "+string(pk.Payload))
		mu.Unlock()
	})

	m := &mqttInt{}
	h := start(t, m, map[string]any{"broker": addr, "username": "deck", "subscriptions": []map[string]string{
		{"name": "office-temp", "topic": "zigbee2mqtt/office", "field": "temperature"},
		{"name": "office-occupied", "topic": "zigbee2mqtt/office", "field": "state.occupancy"},
		{"name": "door", "topic": "home/door"},
	}}, map[string]string{"password": "pw"})
	h.wait("connected", func(v map[string]any) bool { return v["connected"] == true })

	// Retained messages arrive on subscribe; later ones update the values.
	srv.Publish("zigbee2mqtt/office", []byte(`{"temperature":21.4,"state":{"occupancy":true}}`), false, 0)
	srv.Publish("home/door", []byte("OPEN"), false, 0)
	v := h.wait("values", func(v map[string]any) bool { return v["office-temp"] == 21.4 && v["door"] == true })
	if v["office-occupied"] != true {
		t.Errorf("vars: %v", v)
	}
	srv.Publish("zigbee2mqtt/office", []byte(`not json`), false, 0) // ignored for JSON fields
	srv.Publish("home/door", []byte("closed"), false, 0)
	h.wait("door closed", func(v map[string]any) bool { return v["door"] == false && v["office-temp"] == 21.4 })

	if err := act(t, m, "publish", map[string]any{"topic": "lamp/set", "payload": `{"state":"TOGGLE"}`}); err != nil {
		t.Fatal(err)
	}
	if err := act(t, m, "publish", map[string]any{"topic": "lamp/#"}); err == nil {
		t.Error("wildcards must be refused")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	if len(got) != 1 || !bytes.Equal([]byte(got[0]), []byte(`lamp/set {"state":"TOGGLE"}`)) {
		t.Errorf("published: %v", got)
	}
	mu.Unlock()

	bad := start(t, &mqttInt{}, map[string]any{"broker": addr, "username": "deck"}, map[string]string{"password": "wrong"})
	bad.waitErr("refused the username or password")
}

func TestScalar(t *testing.T) {
	for in, want := range map[string]any{"21.5": 21.5, "ON": true, "offline": false, "hello": "hello"} {
		if got := scalar(in); got != want {
			t.Errorf("scalar(%q) = %v", in, got)
		}
	}
}
