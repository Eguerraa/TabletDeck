package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"tabletdeck/internal/protocol"
)

// Docker talks to the local Docker Engine API over its Unix socket only; nothing is exposed
// on the network. https://docs.docker.com/reference/api/engine/
type Docker struct {
	socket string // overridable in tests
}

func (d *Docker) socketPath() string {
	if d.socket != "" {
		return d.socket
	}
	if h := os.Getenv("DOCKER_HOST"); strings.HasPrefix(h, "unix://") {
		return strings.TrimPrefix(h, "unix://")
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{"/var/run/docker.sock", filepath.Join(home, ".docker", "run", "docker.sock"), filepath.Join(home, ".colima", "default", "docker.sock")} {
		if fi, err := os.Stat(p); err == nil && fi.Mode()&os.ModeSocket != 0 {
			return p
		}
	}
	return ""
}

func (d *Docker) client() (*http.Client, error) {
	if runtime.GOOS == "windows" {
		return nil, errors.New("Docker on Windows is not supported yet")
	}
	sock := d.socketPath()
	if sock == "" {
		return nil, errors.New("Docker is not running on this machine")
	}
	return &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, "unix", sock)
		},
	}}, nil
}

// List returns all containers; nil (no error) when Docker isn't running.
func (d *Docker) List(ctx context.Context) ([]protocol.Container, error) {
	c, err := d.client()
	if err != nil {
		return nil, nil
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://docker/containers/json?all=1", nil)
	resp, err := c.Do(req)
	if err != nil {
		return nil, nil // daemon stopped: same as "no Docker"
	}
	defer resp.Body.Close()
	var raw []struct {
		Names  []string `json:"Names"`
		Image  string   `json:"Image"`
		State  string   `json:"State"`
		Status string   `json:"Status"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&raw); err != nil {
		return nil, err
	}
	out := make([]protocol.Container, 0, len(raw))
	for _, r := range raw {
		name := ""
		if len(r.Names) > 0 {
			name = strings.TrimPrefix(r.Names[0], "/")
		}
		out = append(out, protocol.Container{Name: name, Image: r.Image, State: r.State, Status: r.Status})
	}
	return out, nil
}

var containerNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// Act starts, stops or restarts one container by name.
func (d *Docker) Act(ctx context.Context, verb, container string) error {
	switch verb {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unknown Docker action %q (start, stop or restart)", verb)
	}
	if !containerNameRe.MatchString(container) {
		return fmt.Errorf("bad container name %q", container)
	}
	c, err := d.client()
	if err != nil {
		return err
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://docker/containers/"+url.PathEscape(container)+"/"+verb, nil)
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("Docker: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 204, 304: // done, or already in that state
		return nil
	case 404:
		return fmt.Errorf("no container named %q", container)
	}
	var e struct {
		Message string `json:"message"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&e)
	return fmt.Errorf("Docker: %s (HTTP %d)", e.Message, resp.StatusCode)
}
