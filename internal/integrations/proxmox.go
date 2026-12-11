package integrations

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Proxmox VE through its REST API with an API token:
// https://pve.proxmox.com/wiki/Proxmox_VE_API
func init() {
	register(Spec{
		Type:        "proxmox",
		Name:        "Proxmox VE",
		Description: "Shows node load and whether VMs and containers are running; start, shut down or reboot them. Create an API token in Proxmox (Datacenter → Permissions → API Tokens) with only VM.Audit and VM.PowerMgmt. Proxmox uses a self-signed certificate: paste its fingerprint (shown in the error after the first try, or in Proxmox under the node → System → Certificates).",
		Settings: []Field{
			{Key: "url", Label: "Proxmox address", Type: "string", Placeholder: "https://192.168.1.20:8006", Required: true},
			{Key: "tokenId", Label: "Token ID", Type: "string", Placeholder: "tabletdeck@pve!deck", Required: true},
			{Key: "secret", Label: "Token secret", Type: "secret"},
			{Key: "fingerprint", Label: "Certificate SHA-256 fingerprint", Type: "string", Placeholder: "AB:CD:…", Help: "Leave empty only if Proxmox has a certificate your computer already trusts"},
			{Key: "intervalSec", Label: "Refresh every (seconds)", Type: "number", Placeholder: "15"},
		},
		Actions: []ActionSpec{
			{Name: "start", Label: "Start a VM/container", Params: []Field{{Key: "guest", Label: "Name or ID", Type: "string", Placeholder: "home-assistant or 101", Required: true}}},
			{Name: "shutdown", Label: "Shut down a VM/container", Params: []Field{{Key: "guest", Label: "Name or ID", Type: "string", Required: true}}},
			{Name: "reboot", Label: "Reboot a VM/container", Params: []Field{{Key: "guest", Label: "Name or ID", Type: "string", Required: true}}},
		},
		Variables: []string{"node.<name>.online", "node.<name>.cpu", "node.<name>.mem", "vm.<name>.running", "vm.<name>.status", "vm.<name>.cpu", "running", "total"},
		New:       func() Integration { return &proxmox{} },
	})
}

type pveGuest struct {
	VMID   int     `json:"vmid"`
	Name   string  `json:"name"`
	Node   string  `json:"node"`
	Type   string  `json:"type"` // qemu or lxc
	Status string  `json:"status"`
	CPU    float64 `json:"cpu"`
}

type proxmox struct {
	mu      sync.Mutex
	base    string
	auth    string
	client  *http.Client
	guests  []pveGuest
	refresh chan struct{}
}

// normFingerprint accepts "AB:CD:…", "abcd…" or "sha256:abcd…".
func normFingerprint(s string) string {
	s = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "sha256:")))
	return strings.ReplaceAll(s, ":", "")
}

func pveClient(fingerprint string) *http.Client {
	fp := normFingerprint(fingerprint)
	cfg := &tls.Config{}
	if fp != "" {
		cfg.InsecureSkipVerify = true // replaced by the pin below
		cfg.VerifyPeerCertificate = func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("no certificate")
			}
			sum := sha256.Sum256(raw[0])
			if got := hex.EncodeToString(sum[:]); got != fp {
				return fmt.Errorf("certificate fingerprint %s does not match the pinned one", colonHex(sum[:]))
			}
			return nil
		}
	}
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg}}
}

func colonHex(b []byte) string {
	parts := make([]string, len(b))
	for i, x := range b {
		parts[i] = fmt.Sprintf("%02X", x)
	}
	return strings.Join(parts, ":")
}

// explainTLS turns an "unknown authority" error into one that shows the fingerprint to pin.
func explainTLS(ctx context.Context, base string, err error) error {
	var uerr x509.UnknownAuthorityError
	if !errors.As(err, &uerr) && !strings.Contains(err.Error(), "certificate") {
		return err
	}
	u, perr := url.Parse(base)
	if perr != nil {
		return err
	}
	host := u.Host
	if u.Port() == "" {
		host += ":443"
	}
	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}}
	conn, derr := d.DialContext(ctx, "tcp", host)
	if derr != nil {
		return err
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return err
	}
	sum := sha256.Sum256(certs[0].Raw)
	return fmt.Errorf("Proxmox's certificate isn't trusted. If this is your server, paste this fingerprint in the settings: %s", colonHex(sum[:]))
}

func (p *proxmox) Run(ctx context.Context, env *Env) error {
	var cfg struct {
		URL         string `json:"url"`
		TokenID     string `json:"tokenId"`
		Fingerprint string `json:"fingerprint"`
		IntervalSec int    `json:"intervalSec"`
	}
	_ = json.Unmarshal(env.Settings, &cfg)
	base := strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	if !strings.HasPrefix(base, "https://") {
		err := errors.New("the address must start with https://")
		env.SetError(err)
		return err
	}
	if cfg.TokenID == "" || env.Secrets["secret"] == "" {
		err := errors.New("set the token ID and token secret")
		env.SetError(err)
		return err
	}
	if cfg.IntervalSec < 5 {
		cfg.IntervalSec = 15
	}
	p.mu.Lock()
	p.base = base + "/api2/json"
	p.auth = "PVEAPIToken=" + cfg.TokenID + "=" + env.Secrets["secret"]
	p.client = pveClient(cfg.Fingerprint)
	p.refresh = make(chan struct{}, 1)
	p.mu.Unlock()

	every := time.Duration(cfg.IntervalSec) * time.Second
	t := time.NewTicker(every)
	defer t.Stop()
	var retry retrier
	defer retry.stop()
	for {
		err := p.poll(ctx, env)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			env.SetError(explainTLS(ctx, base, err))
		} else {
			env.SetError(nil)
		}
		again := retry.next(err != nil, every)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-again:
		case <-p.refresh:
		}
	}
}

func (p *proxmox) do(ctx context.Context, method, path string, out any) error {
	p.mu.Lock()
	base, auth, client := p.base, p.auth, p.client
	p.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, method, base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == 401 {
		return errors.New("Proxmox refused the API token")
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("Proxmox: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out == nil {
		return nil
	}
	var wrap struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		return err
	}
	return json.Unmarshal(wrap.Data, out)
}

func (p *proxmox) poll(ctx context.Context, env *Env) error {
	var nodes []struct {
		Node   string  `json:"node"`
		Status string  `json:"status"`
		CPU    float64 `json:"cpu"`
		Mem    float64 `json:"mem"`
		MaxMem float64 `json:"maxmem"`
	}
	if err := p.do(ctx, "GET", "/nodes", &nodes); err != nil {
		return err
	}
	var guests []pveGuest
	if err := p.do(ctx, "GET", "/cluster/resources?type=vm", &guests); err != nil {
		return err
	}
	v := map[string]any{}
	for _, n := range nodes {
		k := "node." + varName(n.Node)
		v[k+".online"] = n.Status == "online"
		v[k+".cpu"] = float64(int(n.CPU*1000+0.5)) / 10
		if n.MaxMem > 0 {
			v[k+".mem"] = float64(int(n.Mem/n.MaxMem*1000+0.5)) / 10
		}
	}
	running := 0
	for _, g := range guests {
		name := g.Name
		if name == "" {
			name = strconv.Itoa(g.VMID)
		}
		k := "vm." + varName(name)
		v[k+".running"] = g.Status == "running"
		v[k+".status"] = g.Status
		v[k+".cpu"] = float64(int(g.CPU*1000+0.5)) / 10
		if g.Status == "running" {
			running++
		}
	}
	v["running"] = float64(running)
	v["total"] = float64(len(guests))
	p.mu.Lock()
	p.guests = guests
	p.mu.Unlock()
	env.SetVars(v)
	return nil
}

func (p *proxmox) Act(ctx context.Context, action string, params json.RawMessage) error {
	switch action {
	case "start", "shutdown", "reboot":
	default:
		return ErrUnknownAction
	}
	var prm struct {
		Guest string `json:"guest"`
	}
	_ = json.Unmarshal(params, &prm)
	want := strings.TrimSpace(prm.Guest)
	p.mu.Lock()
	var g *pveGuest
	for i := range p.guests {
		x := &p.guests[i]
		if strings.EqualFold(x.Name, want) || strconv.Itoa(x.VMID) == want {
			g = x
			break
		}
	}
	p.mu.Unlock()
	if g == nil {
		return fmt.Errorf("no VM or container called %q", want)
	}
	if g.Type != "qemu" && g.Type != "lxc" {
		return fmt.Errorf("%q is not a VM or container", want)
	}
	path := fmt.Sprintf("/nodes/%s/%s/%d/status/%s", url.PathEscape(g.Node), g.Type, g.VMID, action)
	if err := p.do(ctx, "POST", path, nil); err != nil {
		return err
	}
	select {
	case p.refresh <- struct{}{}:
	default:
	}
	return nil
}
