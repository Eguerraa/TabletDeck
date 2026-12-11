package netguard

import (
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestIsPrivate(t *testing.T) {
	for addr, want := range map[string]bool{
		"10.1.2.3":            true,
		"172.16.0.1":          true,
		"172.31.255.255":      true,
		"172.32.0.1":          false,
		"192.168.1.20":        true,
		"192.169.0.1":         false,
		"100.64.0.1":          true, // CGNAT, Tailscale
		"100.127.255.255":     true,
		"100.128.0.1":         false,
		"fd00::1":             true,
		"fc00::1":             true,
		"fe80::1":             true,
		"::ffff:192.168.1.20": true,
		"::ffff:8.8.8.8":      false,
		"8.8.8.8":             false,
		"2001:db8::1":         false,
		"127.0.0.1":           false, // loopback is let in separately
	} {
		if got := IsPrivate(netip.MustParseAddr(addr)); got != want {
			t.Errorf("IsPrivate(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestNewPolicyEntries(t *testing.T) {
	p, err := NewPolicy([]string{" 192.168.1.0/24 ", "10.0.0.7", "192.168.1.99/24", "fd00:1::/64", "fd00:1::5"}, false)
	if err != nil {
		t.Fatal(err)
	}
	// CIDRs are masked and duplicates dropped; a single address is a /32 or /128.
	if got, want := p.String(), "192.168.1.0/24, 10.0.0.7/32, fd00:1::/64, fd00:1::5/128"; got != want {
		t.Errorf("policy %q, want %q", got, want)
	}

	for _, bad := range []string{"192.168.1.0/33", "192.168.1", "lan", "fd00::/129", "10.0.0.0/8/8"} {
		if _, err := NewPolicy([]string{bad}, false); err == nil || !strings.Contains(err.Error(), bad) {
			t.Errorf("%q: error %v, want one naming the entry", bad, err)
		}
	}

	empty, err := NewPolicy(nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if empty.String() != "none (loopback only)" {
		t.Errorf("empty policy: %q", empty.String())
	}
	public, _ := NewPolicy(nil, true)
	if !strings.HasSuffix(public.String(), "+ public addresses") {
		t.Errorf("public policy: %q", public.String())
	}
}

// "auto" adds the private subnets this machine is on, whatever they are here.
func TestAutoIsLocalSubnets(t *testing.T) {
	p, err := NewPolicy([]string{"auto"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, pr := range LocalSubnets() {
		if !IsPrivate(pr.Addr()) {
			t.Errorf("LocalSubnets has public %v", pr)
		}
		if !p.Allows(pr.Addr()) {
			t.Errorf("auto policy refuses this machine's own %v", pr)
		}
	}
}

func TestPolicyAllows(t *testing.T) {
	lan, _ := NewPolicy([]string{"192.168.1.0/24", "fd00:1::/64", "203.0.113.0/24"}, false)
	open, _ := NewPolicy([]string{"192.168.1.0/24", "203.0.113.0/24"}, true)
	for _, c := range []struct {
		p    *Policy
		addr string
		want bool
	}{
		{lan, "192.168.1.20", true},
		{lan, "192.168.2.20", false},
		{lan, "::ffff:192.168.1.20", true}, // IPv4 on a dual-stack socket
		{lan, "fd00:1::20", true},
		{lan, "fd00:2::20", false},
		{lan, "127.0.0.1", true}, // loopback is always let in
		{lan, "::1", true},
		{lan, "::ffff:127.0.0.1", true},
		{lan, "203.0.113.5", false}, // public: listed, but public addresses aren't allowed
		{lan, "8.8.8.8", false},
		{open, "203.0.113.5", true},
		{open, "198.51.100.5", false}, // public addresses allowed, but only the listed ones
		{open, "192.168.1.20", true},
	} {
		if got := c.p.Allows(netip.MustParseAddr(c.addr)); got != c.want {
			t.Errorf("%s allows %s = %v, want %v", c.p, c.addr, got, c.want)
		}
	}

	// A link-local address with a zone matches a prefix without one.
	ll, _ := NewPolicy([]string{"fe80::/64"}, false)
	if !ll.Allows(netip.MustParseAddr("fe80::1%en0")) {
		t.Error("zoned link-local address refused")
	}
}

func TestGuardAllowsAddr(t *testing.T) {
	p, _ := NewPolicy([]string{"192.168.1.0/24", "fe80::/64"}, false)
	g := NewGuard(p)
	for addr, want := range map[string]bool{
		"192.168.1.20:5000":          true,
		"192.168.1.20":               true, // no port
		"192.168.9.20:5000":          false,
		"[fe80::1%en0]:443":          true,
		"[::1]:80":                   true,
		"[::ffff:192.168.1.20]:5000": true,
		"":                           false,
		"garbage":                    false,
		"example.com:80":             false, // never a name
		"192.168.1.20:5000:1":        false,
	} {
		if got := g.AllowsAddr(addr); got != want {
			t.Errorf("AllowsAddr(%q) = %v, want %v", addr, got, want)
		}
	}

	// Swapping the policy takes effect for the next check.
	other, _ := NewPolicy([]string{"192.168.9.0/24"}, false)
	g.Set(other)
	if g.Policy() != other {
		t.Error("Policy() isn't the one just set")
	}
	if g.AllowsAddr("192.168.1.20:5000") || !g.AllowsAddr("192.168.9.20:5000") {
		t.Error("the new policy wasn't used")
	}
}

// fakeConn is a connection from a given address; Close records that it was closed.
type fakeConn struct {
	net.Conn
	from   string
	closed bool
}

func (c *fakeConn) RemoteAddr() net.Addr { return fakeAddr(c.from) }
func (c *fakeConn) Close() error         { c.closed = true; return nil }

type fakeAddr string

func (a fakeAddr) Network() string { return "tcp" }
func (a fakeAddr) String() string  { return string(a) }

type fakeListener struct {
	net.Listener
	conns []*fakeConn
}

func (l *fakeListener) Accept() (net.Conn, error) {
	if len(l.conns) == 0 {
		return nil, net.ErrClosed
	}
	c := l.conns[0]
	l.conns = l.conns[1:]
	return c, nil
}

// The listener closes refused connections itself and hands on only allowed ones.
func TestListenerDropsRefused(t *testing.T) {
	p, _ := NewPolicy([]string{"192.168.1.0/24"}, false)
	bad1 := &fakeConn{from: "8.8.8.8:1000"}
	bad2 := &fakeConn{from: "192.168.2.5:1000"}
	good := &fakeConn{from: "192.168.1.20:1000"}
	l := Listener{Listener: &fakeListener{conns: []*fakeConn{bad1, bad2, good}}, G: NewGuard(p)}
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if c != good {
		t.Fatalf("accepted %v, want %v", c.RemoteAddr(), good.from)
	}
	if !bad1.closed || !bad2.closed || good.closed {
		t.Errorf("closed: %v %v %v, want true true false", bad1.closed, bad2.closed, good.closed)
	}
	if _, err := l.Accept(); err != net.ErrClosed {
		t.Errorf("after the last connection: %v, want the listener's error", err)
	}
	l.G.mu.Lock()
	n := l.G.refused["8.8.8.8"]
	l.G.mu.Unlock()
	if n != 1 {
		t.Errorf("refusals from 8.8.8.8 counted %d, want 1", n)
	}
}

// With a real socket: a connection from loopback goes through.
func TestListenerLetsLoopbackIn(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback:", err)
	}
	defer ln.Close()
	p, _ := NewPolicy(nil, false)
	l := Listener{Listener: ln, G: NewGuard(p)}
	done := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			c.Close()
		}
		done <- err
	}()
	c, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loopback connection wasn't accepted")
	}
}
