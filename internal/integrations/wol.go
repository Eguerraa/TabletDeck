package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
)

func init() {
	register(Spec{
		Type:        "wol",
		Name:        "Wake-on-LAN",
		Description: "Wakes sleeping computers with a magic packet. Wake-on-LAN must be turned on in the computer's BIOS/network settings, and it only works on the same network.",
		Settings: []Field{
			{Key: "devices", Label: "Computers", Type: "list", Fields: []Field{
				{Key: "name", Label: "Name", Type: "string", Placeholder: "Gaming PC", Required: true},
				{Key: "mac", Label: "MAC address", Type: "string", Placeholder: "AA:BB:CC:DD:EE:FF", Required: true},
				{Key: "broadcast", Label: "Broadcast address (optional)", Type: "string", Placeholder: "192.168.1.255"},
			}},
		},
		Actions: []ActionSpec{{Name: "wake", Label: "Wake a computer", Params: []Field{
			{Key: "device", Label: "Computer", Type: "select", OptionsFrom: "devices.name", Required: true},
		}}},
		New: func() Integration { return &wol{} },
	})
}

type wolDevice struct {
	Name      string `json:"name"`
	MAC       string `json:"mac"`
	Broadcast string `json:"broadcast"`
}

type wol struct {
	mu      sync.Mutex
	devices []wolDevice
}

func (w *wol) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		Devices []wolDevice `json:"devices"`
	}
	if len(env.Settings) > 0 {
		if err := json.Unmarshal(env.Settings, &cfg); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	for _, d := range cfg.Devices {
		if _, err := net.ParseMAC(d.MAC); err != nil {
			env.Logf("computer %q has a bad MAC address %q", d.Name, d.MAC)
		}
	}
	w.mu.Lock()
	w.devices = cfg.Devices
	w.mu.Unlock()
	<-ctx.Done()
	return nil
}

func (w *wol) Act(ctx context.Context, action string, params json.RawMessage) error {
	if action != "wake" {
		return ErrUnknownAction
	}
	var p struct {
		Device string `json:"device"`
	}
	_ = json.Unmarshal(params, &p)
	w.mu.Lock()
	var dev *wolDevice
	for i := range w.devices {
		if strings.EqualFold(w.devices[i].Name, p.Device) {
			dev = &w.devices[i]
		}
	}
	w.mu.Unlock()
	if dev == nil {
		return fmt.Errorf("no computer named %q in the Wake-on-LAN settings", p.Device)
	}
	return SendMagicPacket(dev.MAC, dev.Broadcast)
}

// SendMagicPacket sends 6×0xFF followed by the MAC 16 times, to UDP port 9.
func SendMagicPacket(mac, broadcast string) error {
	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) != 6 {
		return fmt.Errorf("bad MAC address %q", mac)
	}
	pkt := make([]byte, 0, 102)
	for i := 0; i < 6; i++ {
		pkt = append(pkt, 0xff)
	}
	for i := 0; i < 16; i++ {
		pkt = append(pkt, hw...)
	}
	targets := []string{"255.255.255.255"}
	if broadcast != "" {
		if ip := net.ParseIP(broadcast); ip == nil || ip.To4() == nil {
			return fmt.Errorf("bad broadcast address %q", broadcast)
		}
		targets = []string{broadcast}
	}
	var lastErr error
	sent := false
	for _, t := range targets {
		conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.ParseIP(t), Port: 9})
		if err != nil {
			lastErr = err
			continue
		}
		if _, err := conn.Write(pkt); err != nil {
			lastErr = err
		} else {
			sent = true
		}
		conn.Close()
	}
	if !sent {
		return fmt.Errorf("could not send the wake packet: %v", lastErr)
	}
	return nil
}
