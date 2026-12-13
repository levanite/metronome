package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"metronome/internal/apperr"
	"metronome/internal/remote"
	"metronome/internal/store"
)

// DaemonNetwork is one network reported by a host's Docker/Podman daemon.
type DaemonNetwork struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Driver string `json:"driver,omitempty"`
	Scope  string `json:"scope,omitempty"`
}

// DaemonVolume is one volume reported by a host's daemon.
type DaemonVolume struct {
	Name       string `json:"name"`
	Driver     string `json:"driver,omitempty"`
	Mountpoint string `json:"mountpoint,omitempty"`
}

// StackResources is a host's live networks and volumes.
type StackResources struct {
	HostID   string          `json:"hostId"`
	HostName string          `json:"hostName"`
	Error    string          `json:"error,omitempty"`
	Networks []DaemonNetwork `json:"networks"`
	Volumes  []DaemonVolume  `json:"volumes"`
}

const daemonTimeout = 20 * time.Second

// daemonHTTP returns a client that speaks the Docker Engine API over a
// forwarded Unix socket. The socket belongs to the target host's daemon.
func daemonHTTP(socketPath string) *http.Client {
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dialer := net.Dialer{}
			return dialer.DialContext(ctx, "unix", socketPath)
		},
	}
	return &http.Client{Transport: transport, Timeout: daemonTimeout}
}

func daemonRequest(client *http.Client, method, path string, body any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, "http://daemon"+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		var detail struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &detail) == nil && detail.Message != "" {
			return nil, errors.New(detail.Message)
		}
		text := strings.TrimSpace(string(data))
		if text == "" {
			text = resp.Status
		}
		return nil, errors.New(text)
	}
	return data, nil
}

func readHostResources(target remote.Target, socketPath string, timeout time.Duration) ([]DaemonNetwork, []DaemonVolume, error) {
	tun, err := remote.ForwardUnix(target, socketPath, timeout)
	if err != nil {
		return nil, nil, err
	}
	defer tun.Stop()
	client := daemonHTTP(tun.Path)
	client.Timeout = stackRequestTimeout

	var rawNetworks []struct {
		ID     string `json:"Id"`
		Name   string `json:"Name"`
		Driver string `json:"Driver"`
		Scope  string `json:"Scope"`
	}
	data, err := daemonRequest(client, http.MethodGet, "/networks", nil)
	if err != nil {
		return nil, nil, fmt.Errorf("networks: %w", err)
	}
	if err := json.Unmarshal(data, &rawNetworks); err != nil {
		return nil, nil, fmt.Errorf("networks: %w", err)
	}
	networks := make([]DaemonNetwork, 0, len(rawNetworks))
	for _, n := range rawNetworks {
		if strings.TrimSpace(n.Name) == "" {
			continue
		}
		networks = append(networks, DaemonNetwork{ID: n.ID, Name: n.Name, Driver: n.Driver, Scope: n.Scope})
	}

	var rawVolumes struct {
		Volumes []struct {
			Name       string `json:"Name"`
			Driver     string `json:"Driver"`
			Mountpoint string `json:"Mountpoint"`
		} `json:"Volumes"`
	}
	data, err = daemonRequest(client, http.MethodGet, "/volumes", nil)
	if err != nil {
		return networks, nil, fmt.Errorf("volumes: %w", err)
	}
	if err := json.Unmarshal(data, &rawVolumes); err != nil {
		return networks, nil, fmt.Errorf("volumes: %w", err)
	}
	volumes := make([]DaemonVolume, 0, len(rawVolumes.Volumes))
	for _, v := range rawVolumes.Volumes {
		if strings.TrimSpace(v.Name) == "" {
			continue
		}
		volumes = append(volumes, DaemonVolume{Name: v.Name, Driver: v.Driver, Mountpoint: v.Mountpoint})
	}
	return networks, volumes, nil
}

// daemonForHost resolves the SSH target and preferred daemon socket for a host.
func daemonForHost(ctx *Context, hostID string) (store.Host, remote.Target, string, error) {
	host, ok := ctx.Store.GetHost(hostID)
	if !ok {
		return store.Host{}, remote.Target{}, "", apperr.New(404, "host not found")
	}
	target, err := sshTarget(host, ctx.Store, ctx.Vault)
	if err != nil {
		return host, target, "", apperr.New(400, "%v", err)
	}
	sock, err := stackHostSocket(host, target)
	if err != nil {
		return host, target, "", apperr.New(400, "%v", err)
	}
	return host, target, sock.Path, nil
}

// withDaemonSocket runs fn against a forwarded host daemon socket.
func withDaemonSocket(ctx *Context, hostID string, fn func(*http.Client) error) error {
	_, target, socketPath, err := daemonForHost(ctx, hostID)
	if err != nil {
		return err
	}
	tun, err := remote.ForwardUnix(target, socketPath, daemonTimeout)
	if err != nil {
		return apperr.New(400, "%v", err)
	}
	defer tun.Stop()
	return fn(daemonHTTP(tun.Path))
}

// CreateStackNetwork creates a network on one host.
func CreateStackNetwork(ctx *Context, hostID, name, driver string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return apperr.New(400, "network name is required")
	}
	return withDaemonSocket(ctx, hostID, func(client *http.Client) error {
		body := map[string]any{"Name": name, "CheckDuplicate": true}
		if driver = strings.TrimSpace(driver); driver != "" {
			body["Driver"] = driver
		}
		if _, err := daemonRequest(client, http.MethodPost, "/networks/create", body); err != nil {
			return apperr.New(400, "%v", err)
		}
		return nil
	})
}

// DeleteStackNetwork removes a network by id or name.
func DeleteStackNetwork(ctx *Context, hostID, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return apperr.New(400, "network id is required")
	}
	return withDaemonSocket(ctx, hostID, func(client *http.Client) error {
		if _, err := daemonRequest(client, http.MethodDelete, "/networks/"+url.PathEscape(id), nil); err != nil {
			return apperr.New(400, "%v", err)
		}
		return nil
	})
}

// CreateStackVolume creates a volume on one host.
func CreateStackVolume(ctx *Context, hostID, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return apperr.New(400, "volume name is required")
	}
	return withDaemonSocket(ctx, hostID, func(client *http.Client) error {
		if _, err := daemonRequest(client, http.MethodPost, "/volumes/create", map[string]any{"Name": name}); err != nil {
			return apperr.New(400, "%v", err)
		}
		return nil
	})
}

// DeleteStackVolume removes a volume by name. The daemon refuses when it is in
// use, which is reported to the user.
func DeleteStackVolume(ctx *Context, hostID, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return apperr.New(400, "volume name is required")
	}
	return withDaemonSocket(ctx, hostID, func(client *http.Client) error {
		if _, err := daemonRequest(client, http.MethodDelete, "/volumes/"+url.PathEscape(name), nil); err != nil {
			return apperr.New(400, "%v", err)
		}
		return nil
	})
}
