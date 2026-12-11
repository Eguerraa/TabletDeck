// Command tabletdeck runs the hub, an agent, or helper commands.
//
//	tabletdeck hub   [--config hub.json] [--data DIR]   hub + this machine's agent
//	tabletdeck agent [--data DIR]                          standalone agent
//	tabletdeck agent enroll --hub HOST:PORT --code CODE --fingerprint sha256:... [--name NAME]
//	tabletdeck pair  [--config hub.json]                print a pairing QR code and PIN
//	tabletdeck version
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"tabletdeck/internal/agent"
	"tabletdeck/internal/config"
	"tabletdeck/internal/hub"
	"tabletdeck/internal/netguard"
	"tabletdeck/internal/store"
)

var version = "dev"

func main() {
	log.SetFlags(log.Ltime)
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "hub":
		runHub(os.Args[2:])
	case "agent":
		if len(os.Args) > 2 && os.Args[2] == "enroll" {
			runEnroll(os.Args[3:])
		} else {
			runAgent(os.Args[2:])
		}
	case "pair":
		runPair(os.Args[2:])
	case "admin":
		runAdmin(os.Args[2:])
	case "version":
		fmt.Println("tabletdeck", version)
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  tabletdeck hub   [--config hub.json] [--data DIR] [--log FILE]
  tabletdeck agent [--data DIR] [--log FILE]
  tabletdeck agent enroll --hub HOST:PORT --code CODE --fingerprint sha256:... [--name NAME] [--data DIR]
  tabletdeck pair  [--config hub.json] [--data DIR]
  tabletdeck admin [--data DIR] [--open]                   print (or open) the admin page's link
  tabletdeck version`)
	os.Exit(2)
}

func defaultDataDir() string {
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "tabletdeck")
	}
	return ".tabletdeck"
}

// logTo sends the log to a file, for runs with no terminal (the Windows sign-in task). The file
// starts over once it passes 10 MB.
func logTo(path string) {
	if path == "" {
		return
	}
	if fi, err := os.Stat(path); err == nil && fi.Size() > 10<<20 {
		_ = os.Rename(path, path+".old")
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		log.Fatalf("log file: %v", err)
	}
	log.SetOutput(f)
}

func signalContext() context.Context {
	ctx, _ := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	return ctx
}

func runHub(args []string) {
	fs := flag.NewFlagSet("hub", flag.ExitOnError)
	cfgPath := fs.String("config", "hub.json", "hub config file")
	dataDir := fs.String("data", defaultDataDir(), "folder for state, certificate and icon cache")
	logFile := fs.String("log", "", "write the log to this file instead of the terminal")
	fs.Parse(args)
	logTo(*logFile)

	cfg, err := config.WatchHub(*cfgPath, func(err error) { log.Print(err) })
	if err != nil {
		log.Fatal(err)
	}
	nets, _ := cfg.Get().Networks()
	policy, err := netguard.NewPolicy(nets, cfg.Get().AllowPublic)
	if err != nil {
		log.Fatal(err)
	}
	st, err := store.Open(*dataDir)
	if err != nil {
		log.Fatal(err)
	}
	cert, fp, err := store.HubCert(*dataDir)
	if err != nil {
		log.Fatal(err)
	}
	adminToken, err := store.AdminToken(*dataDir)
	if err != nil {
		log.Fatal(err)
	}
	h := hub.New(cfg, st, netguard.NewGuard(policy), *dataDir, fp)
	h.AdminToken = adminToken
	ctx := signalContext()
	h.Run(ctx)

	c := cfg.Get()
	log.Printf("TabletDeck hub %s; data in %s", version, *dataDir)
	log.Printf("allowed networks: %s", policy)
	log.Printf("admin page (this machine only): open it from the TabletDeck app, or run: tabletdeck admin")
	for _, a := range netguard.LANAddresses() {
		log.Printf("tablet UI: http://%s:%d   agents: %s:%d", a, c.Port, a, c.AgentPort)
	}
	log.Printf("hub certificate: %s", fp)
	// Tell the desktop admin app where to find us.
	info, _ := json.Marshal(map[string]any{"adminUrl": fmt.Sprintf("http://127.0.0.1:%d/admin/", c.Port), "adminToken": adminToken, "port": c.Port, "pid": os.Getpid()})
	_ = os.WriteFile(filepath.Join(*dataDir, "hub-info.json"), info, 0o600)
	if err := h.Serve(ctx, cert); err != nil {
		log.Fatal(err)
	}
}

func runAgent(args []string) {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	dataDir := fs.String("data", defaultDataDir(), "agent data folder (agent.json)")
	logFile := fs.String("log", "", "write the log to this file instead of the terminal")
	fs.Parse(args)
	logTo(*logFile)
	if err := agent.RunRemote(signalContext(), *dataDir); err != nil {
		// Removed by the hub, or not enrolled (agent.json missing; this is the only file error
		// that reaches here): restarting won't help, so exit cleanly and let launchd leave it
		// stopped (its KeepAlive restarts only after a failure).
		if errors.Is(err, agent.ErrRevoked) || errors.Is(err, os.ErrNotExist) {
			log.Print(err)
			return
		}
		log.Fatal(err)
	}
}

func runEnroll(args []string) {
	fs := flag.NewFlagSet("enroll", flag.ExitOnError)
	hubAddr := fs.String("hub", "", "hub address, HOST:AGENTPORT")
	code := fs.String("code", "", "one-time enrollment code from the admin page")
	fp := fs.String("fingerprint", "", "hub certificate fingerprint from the admin page")
	name := fs.String("name", "", "name for this machine (default: computer name)")
	dataDir := fs.String("data", defaultDataDir(), "agent data folder")
	fs.Parse(args)
	if *hubAddr == "" || *code == "" || *fp == "" {
		log.Fatal("--hub, --code and --fingerprint are required (copy the command from the admin page)")
	}
	if err := agent.Enroll(*dataDir, *hubAddr, *code, *fp, *name); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Enrolled. Start the agent with: tabletdeck agent")
}

// runPair asks the running hub (on this machine) for a pairing offer and prints it.
func runPair(args []string) {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	cfgPath := fs.String("config", "hub.json", "hub config file (for the port)")
	dataDir := fs.String("data", defaultDataDir(), "the hub's data folder (for the admin token)")
	fs.Parse(args)
	c, err := config.LoadHub(*cfgPath)
	if err != nil {
		log.Fatal(err)
	}
	info := readHubInfo(*dataDir)
	req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/admin/api/pair", c.Port), bytes.NewReader([]byte("{}")))
	req.Header.Set("X-TabletDeck", "1")
	req.Header.Set("X-TabletDeck-Admin", info.AdminToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		log.Fatalf("is the hub running? %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var offer struct {
		URL, PIN, ManualURL string
		Expires             time.Time
	}
	if resp.StatusCode != 200 || json.Unmarshal(b, &offer) != nil {
		log.Fatalf("hub said: %s", b)
	}
	q, _ := qrcode.New(offer.URL, qrcode.Low)
	fmt.Println(q.ToSmallString(false))
	fmt.Printf("Scan with the tablet's camera, or open %s and enter PIN %s\n", offer.ManualURL, offer.PIN)
	fmt.Printf("Valid until %s, one device.\n", offer.Expires.Local().Format("15:04"))
}

type hubInfo struct {
	AdminURL   string `json:"adminUrl"`
	AdminToken string `json:"adminToken"`
}

// readHubInfo reads what the running hub wrote about itself (hub-info.json in its data folder).
func readHubInfo(dataDir string) hubInfo {
	var info hubInfo
	b, err := os.ReadFile(filepath.Join(dataDir, "hub-info.json"))
	if err != nil || json.Unmarshal(b, &info) != nil || info.AdminURL == "" {
		log.Fatalf("no running hub found in %s (start it with: tabletdeck hub)", dataDir)
	}
	return info
}

// runAdmin prints the admin page's link, with this computer's admin token, and opens it with --open.
func runAdmin(args []string) {
	fs := flag.NewFlagSet("admin", flag.ExitOnError)
	dataDir := fs.String("data", defaultDataDir(), "the hub's data folder")
	open := fs.Bool("open", false, "open the link in the default browser")
	fs.Parse(args)
	info := readHubInfo(*dataDir)
	link := info.AdminURL
	if info.AdminToken != "" {
		link += "?t=" + info.AdminToken
	}
	fmt.Println(link)
	if *open {
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.Command("open", link)
		case "windows":
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", link)
		default:
			cmd = exec.Command("xdg-open", link)
		}
		if err := cmd.Start(); err != nil {
			log.Fatal(err)
		}
	}
}
