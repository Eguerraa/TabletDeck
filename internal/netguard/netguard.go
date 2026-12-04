// Package netguard decides which source addresses may connect, and drops the rest right
// after accept, before TLS or HTTP parsing.
package netguard

import (
	"fmt"
	"log"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
)

var privateRanges = mustPrefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7", "fe80::/10")

func mustPrefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// IsPrivate reports whether an address is in a private, CGNAT (Tailscale) or link-local range.
func IsPrivate(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range privateRanges {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Policy is the set of networks allowed to connect.
type Policy struct {
	prefixes    []netip.Prefix
	allowPublic bool
}

// NewPolicy builds a policy from entries: "auto" (the private subnets this machine is on
// right now), CIDRs, or single addresses.
func NewPolicy(entries []string, allowPublic bool) (*Policy, error) {
	p := &Policy{allowPublic: allowPublic}
	seen := map[netip.Prefix]bool{}
	add := func(pr netip.Prefix) {
		pr = pr.Masked()
		if !seen[pr] {
			seen[pr] = true
			p.prefixes = append(p.prefixes, pr)
		}
	}
	for _, e := range entries {
		e = strings.TrimSpace(e)
		switch {
		case e == "auto":
			for _, pr := range LocalSubnets() {
				add(pr)
			}
		case strings.Contains(e, "/"):
			pr, err := netip.ParsePrefix(e)
			if err != nil {
				return nil, fmt.Errorf("bad network %q", e)
			}
			add(pr)
		default:
			a, err := netip.ParseAddr(e)
			if err != nil {
				return nil, fmt.Errorf("bad network %q", e)
			}
			add(netip.PrefixFrom(a, a.BitLen()))
		}
	}
	return p, nil
}

// LocalSubnets lists the private subnets of this machine's network interfaces.
func LocalSubnets() []netip.Prefix {
	var out []netip.Prefix
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			addr, ok := netip.AddrFromSlice(ipn.IP)
			if !ok || !IsPrivate(addr) {
				continue
			}
			ones, _ := ipn.Mask.Size()
			out = append(out, netip.PrefixFrom(addr.Unmap(), ones))
		}
	}
	return out
}

// LANAddresses returns this machine's private IPv4 addresses, LAN first, Tailscale last.
func LANAddresses() []string {
	var lan, ts []string
	for _, p := range LocalSubnets() {
		a := p.Addr()
		if !a.Is4() {
			continue
		}
		if netip.MustParsePrefix("100.64.0.0/10").Contains(a) {
			ts = append(ts, a.String())
		} else {
			lan = append(lan, a.String())
		}
	}
	return append(lan, ts...)
}

// Allows reports whether a source address may connect.
func (p *Policy) Allows(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if a.IsLoopback() {
		return true
	}
	if !p.allowPublic && !IsPrivate(a) {
		return false
	}
	for _, pr := range p.prefixes {
		if pr.Contains(a) {
			return true
		}
	}
	return false
}

func (p *Policy) String() string {
	parts := make([]string, len(p.prefixes))
	for i, pr := range p.prefixes {
		parts[i] = pr.String()
	}
	s := strings.Join(parts, ", ")
	if s == "" {
		s = "none (loopback only)"
	}
	if p.allowPublic {
		s += " + public addresses"
	}
	return s
}

// Guard holds the current policy; it can be swapped when the config changes.
type Guard struct {
	cur     atomic.Pointer[Policy]
	mu      sync.Mutex
	refused map[string]int
}

func NewGuard(p *Policy) *Guard {
	g := &Guard{refused: map[string]int{}}
	g.cur.Store(p)
	return g
}

func (g *Guard) Set(p *Policy)   { g.cur.Store(p) }
func (g *Guard) Policy() *Policy { return g.cur.Load() }

func (g *Guard) AllowsAddr(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return g.cur.Load().Allows(a)
}

func (g *Guard) noteRefused(ip string) {
	g.mu.Lock()
	g.refused[ip]++
	n := g.refused[ip]
	g.mu.Unlock()
	if n == 1 || n%50 == 0 {
		log.Printf("refused connection from %s (not in allowed networks, %d total)", ip, n)
	}
}

// Listener wraps a net.Listener and closes connections from disallowed addresses at once.
type Listener struct {
	net.Listener
	G *Guard
}

func (l Listener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.G.AllowsAddr(c.RemoteAddr().String()) {
			return c, nil
		}
		host, _, _ := net.SplitHostPort(c.RemoteAddr().String())
		l.G.noteRefused(host)
		_ = c.Close()
	}
}
