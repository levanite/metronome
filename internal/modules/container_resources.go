package modules

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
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

// DaemonImage is one image reported by a host's daemon.
type DaemonImage struct {
	ID         string   `json:"id"`
	RepoTags   []string `json:"repoTags"`
	Size       int64    `json:"size,omitempty"`
	Created    int64    `json:"created,omitempty"`
	Containers int64    `json:"containers,omitempty"`
}

// DaemonContainer is one container reported by a host's daemon.
type DaemonContainer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image,omitempty"`
	ImageID string `json:"imageId,omitempty"`
	State   string `json:"state,omitempty"`
	Status  string `json:"status,omitempty"`
	Project string `json:"project,omitempty"`
	Service string `json:"service,omitempty"`
	Created int64  `json:"created,omitempty"`
}

// StackResources is a host's live networks, volumes, images, and containers.
type StackResources struct {
	HostID     string            `json:"hostId"`
	HostName   string            `json:"hostName"`
	Error      string            `json:"error,omitempty"`
	Networks   []DaemonNetwork   `json:"networks"`
	Volumes    []DaemonVolume    `json:"volumes"`
	Images     []DaemonImage     `json:"images"`
	Containers []DaemonContainer `json:"containers"`
}

// StackImagePruneResult is the daemon's response to an image prune.
type StackImagePruneResult struct {
	Deleted        []string `json:"deleted"`
	SpaceReclaimed int64    `json:"spaceReclaimed"`
}

type hostResources struct {
	Networks   []DaemonNetwork
	Volumes    []DaemonVolume
	Images     []DaemonImage
	Containers []DaemonContainer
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

func daemonErrorMessage(data []byte, status string) error {
	var detail struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &detail) == nil && detail.Message != "" {
		return errors.New(detail.Message)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		text = status
	}
	return errors.New(text)
}

func daemonRequestFull(client *http.Client, method, path string, body any) ([]byte, int, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, "http://daemon"+path, reader)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	// A 304 means the requested state already holds (for example starting an
	// already running container), so treat it as success.
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		return data, resp.StatusCode, daemonErrorMessage(data, resp.Status)
	}
	return data, resp.StatusCode, nil
}

func daemonRequest(client *http.Client, method, path string, body any) ([]byte, error) {
	data, _, err := daemonRequestFull(client, method, path, body)
	return data, err
}

func parseDaemonImages(data []byte) ([]DaemonImage, error) {
	var raw []struct {
		ID         string   `json:"Id"`
		RepoTags   []string `json:"RepoTags"`
		Size       int64    `json:"Size"`
		Created    int64    `json:"Created"`
		Containers int64    `json:"Containers"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	images := make([]DaemonImage, 0, len(raw))
	for _, row := range raw {
		id := strings.TrimSpace(row.ID)
		if id == "" {
			continue
		}
		tags := []string{}
		for _, tag := range row.RepoTags {
			tag = strings.TrimSpace(tag)
			if tag != "" && tag != "<none>:<none>" {
				tags = append(tags, tag)
			}
		}
		images = append(images, DaemonImage{
			ID:         id,
			RepoTags:   tags,
			Size:       row.Size,
			Created:    row.Created,
			Containers: row.Containers,
		})
	}
	slices.SortFunc(images, func(a, b DaemonImage) int {
		if c := strings.Compare(imageSortLabel(a), imageSortLabel(b)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return images, nil
}

func imageSortLabel(img DaemonImage) string {
	if len(img.RepoTags) > 0 {
		return img.RepoTags[0]
	}
	return img.ID
}

func composeProjectLabel(labels map[string]string) string {
	for _, key := range []string{"com.docker.compose.project", "io.podman.compose.project", "io.docker.compose.project"} {
		if value := strings.TrimSpace(labels[key]); value != "" {
			return value
		}
	}
	return ""
}

func composeServiceLabel(labels map[string]string) string {
	for _, key := range []string{"com.docker.compose.service", "io.podman.compose.service", "io.docker.compose.service"} {
		if value := strings.TrimSpace(labels[key]); value != "" {
			return value
		}
	}
	return ""
}

func parseDaemonContainers(data []byte) ([]DaemonContainer, error) {
	var raw []struct {
		ID      string            `json:"Id"`
		Names   []string          `json:"Names"`
		Image   string            `json:"Image"`
		ImageID string            `json:"ImageID"`
		State   string            `json:"State"`
		Status  string            `json:"Status"`
		Created int64             `json:"Created"`
		Labels  map[string]string `json:"Labels"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	containers := make([]DaemonContainer, 0, len(raw))
	for _, row := range raw {
		id := strings.TrimSpace(row.ID)
		if id == "" {
			continue
		}
		name := ""
		for _, rawName := range row.Names {
			if trimmed := strings.TrimSpace(strings.TrimPrefix(rawName, "/")); trimmed != "" {
				name = trimmed
				break
			}
		}
		if name == "" {
			name = shortDaemonID(id)
		}
		containers = append(containers, DaemonContainer{
			ID:      id,
			Name:    name,
			Image:   strings.TrimSpace(row.Image),
			ImageID: strings.TrimSpace(row.ImageID),
			State:   strings.ToLower(strings.TrimSpace(row.State)),
			Status:  strings.TrimSpace(row.Status),
			Project: composeProjectLabel(row.Labels),
			Service: composeServiceLabel(row.Labels),
			Created: row.Created,
		})
	}
	slices.SortFunc(containers, func(a, b DaemonContainer) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return containers, nil
}

func readHostResources(target remote.Target, socketPath string, timeout time.Duration) (hostResources, error) {
	out := hostResources{
		Networks:   []DaemonNetwork{},
		Volumes:    []DaemonVolume{},
		Images:     []DaemonImage{},
		Containers: []DaemonContainer{},
	}
	tun, err := remote.ForwardUnix(target, socketPath, timeout)
	if err != nil {
		return out, err
	}
	defer tun.Stop()
	client := daemonHTTP(tun.Path)
	client.Timeout = stackRequestTimeout

	data, err := daemonRequest(client, http.MethodGet, "/networks", nil)
	if err != nil {
		return out, fmt.Errorf("networks: %w", err)
	}
	var rawNetworks []struct {
		ID     string `json:"Id"`
		Name   string `json:"Name"`
		Driver string `json:"Driver"`
		Scope  string `json:"Scope"`
	}
	if err := json.Unmarshal(data, &rawNetworks); err != nil {
		return out, fmt.Errorf("networks: %w", err)
	}
	for _, n := range rawNetworks {
		if strings.TrimSpace(n.Name) == "" {
			continue
		}
		out.Networks = append(out.Networks, DaemonNetwork{ID: n.ID, Name: n.Name, Driver: n.Driver, Scope: n.Scope})
	}

	data, err = daemonRequest(client, http.MethodGet, "/volumes", nil)
	if err != nil {
		return out, fmt.Errorf("volumes: %w", err)
	}
	var rawVolumes struct {
		Volumes []struct {
			Name       string `json:"Name"`
			Driver     string `json:"Driver"`
			Mountpoint string `json:"Mountpoint"`
		} `json:"Volumes"`
	}
	if err := json.Unmarshal(data, &rawVolumes); err != nil {
		return out, fmt.Errorf("volumes: %w", err)
	}
	for _, v := range rawVolumes.Volumes {
		if strings.TrimSpace(v.Name) == "" {
			continue
		}
		out.Volumes = append(out.Volumes, DaemonVolume{Name: v.Name, Driver: v.Driver, Mountpoint: v.Mountpoint})
	}

	data, err = daemonRequest(client, http.MethodGet, "/images/json?all=1", nil)
	if err != nil {
		return out, fmt.Errorf("images: %w", err)
	}
	images, err := parseDaemonImages(data)
	if err != nil {
		return out, fmt.Errorf("images: %w", err)
	}
	out.Images = images

	data, err = daemonRequest(client, http.MethodGet, "/containers/json?all=1", nil)
	if err != nil {
		return out, fmt.Errorf("containers: %w", err)
	}
	containers, err := parseDaemonContainers(data)
	if err != nil {
		return out, fmt.Errorf("containers: %w", err)
	}
	out.Containers = containers
	return out, nil
}

func daemonImagePath(ref string) string {
	parts := strings.Split(ref, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func normalizeImageRef(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", apperr.New(400, "image is required")
	}
	if len(ref) > 512 {
		return "", apperr.New(400, "image reference is too long")
	}
	for _, r := range ref {
		if r <= 0x20 || r >= 0x7f || r == '?' || r == '#' || r == '\\' {
			return "", apperr.New(400, "invalid image reference")
		}
	}
	return ref, nil
}

// splitImageRef separates a repository reference from its tag or digest for
// the daemon pull endpoint.
func splitImageRef(ref string) (fromImage, tag string) {
	ref = strings.TrimSpace(ref)
	if at := strings.LastIndex(ref, "@"); at > 0 && at < len(ref)-1 {
		return ref[:at], ref[at+1:]
	}
	slash := strings.LastIndex(ref, "/")
	colon := strings.LastIndex(ref, ":")
	if colon > slash {
		return ref[:colon], ref[colon+1:]
	}
	return ref, ""
}

func imageExists(client *http.Client, ref string) (bool, error) {
	_, status, err := daemonRequestFull(client, http.MethodGet, "/images/"+daemonImagePath(ref)+"/json", nil)
	if err == nil {
		return true, nil
	}
	if status == http.StatusNotFound {
		return false, nil
	}
	return false, err
}

type imagePullEvent struct {
	Status         string `json:"status"`
	ID             string `json:"id"`
	ProgressDetail struct {
		Current int64 `json:"current"`
		Total   int64 `json:"total"`
	} `json:"progressDetail"`
	Error       string `json:"error"`
	ErrorDetail *struct {
		Message string `json:"message"`
	} `json:"errorDetail"`
}

type pullProgress struct {
	layers map[string][2]int64
	status string
	id     string
}

func newPullProgress() *pullProgress {
	return &pullProgress{layers: map[string][2]int64{}}
}

func (p *pullProgress) update(ev imagePullEvent) {
	if ev.ID != "" && ev.ProgressDetail.Total > 0 {
		p.layers[ev.ID] = [2]int64{ev.ProgressDetail.Current, ev.ProgressDetail.Total}
	}
	if ev.Status != "" {
		p.status = ev.Status
		p.id = ev.ID
	}
}

func (p *pullProgress) summary() string {
	if p.status == "" {
		return ""
	}
	label := p.status
	if p.id != "" {
		label += " " + shortDaemonID(p.id)
	}
	var current, total int64
	for _, layer := range p.layers {
		current += layer[0]
		total += layer[1]
	}
	if total > 0 {
		if current > total {
			current = total
		}
		label += fmt.Sprintf(" %s / %s", formatDaemonBytes(current), formatDaemonBytes(total))
	}
	return label
}

func formatDaemonBytes(n int64) string {
	if n <= 0 {
		return "0 B"
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	value := float64(n)
	i := 0
	for value >= 1024 && i < len(units)-1 {
		value /= 1024
		i++
	}
	if i == 0 || value >= 10 {
		return fmt.Sprintf("%.0f %s", value, units[i])
	}
	return fmt.Sprintf("%.1f %s", value, units[i])
}

func shortDaemonID(id string) string {
	id = strings.TrimPrefix(strings.TrimSpace(id), "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

type reportThrottle struct {
	last     time.Time
	lastMsg  string
	interval time.Duration
}

func (r *reportThrottle) emit(msg string, fn func(string)) {
	if msg == "" || msg == r.lastMsg {
		return
	}
	if !r.last.IsZero() && time.Since(r.last) < r.interval {
		return
	}
	r.last = time.Now()
	r.lastMsg = msg
	fn(msg)
}

func pullImageStream(client *http.Client, ref string, onEvent func(imagePullEvent)) error {
	fromImage, tag := splitImageRef(ref)
	q := url.Values{}
	q.Set("fromImage", fromImage)
	if tag != "" {
		q.Set("tag", tag)
	}
	req, err := http.NewRequest(http.MethodPost, "http://daemon/images/create?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return daemonErrorMessage(data, resp.Status)
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var ev imagePullEvent
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if ev.ErrorDetail != nil && ev.ErrorDetail.Message != "" {
			return errors.New(ev.ErrorDetail.Message)
		}
		if ev.Error != "" {
			return errors.New(ev.Error)
		}
		if onEvent != nil && (ev.Status != "" || ev.ID != "") {
			onEvent(ev)
		}
	}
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

// withDaemonClient runs fn against a forwarded host daemon socket. A zero
// timeout disables the per-request limit, which streaming image pulls need.
func withDaemonClient(ctx *Context, hostID string, timeout time.Duration, fn func(store.Host, *http.Client) error) error {
	host, target, socketPath, err := daemonForHost(ctx, hostID)
	if err != nil {
		return err
	}
	tun, err := remote.ForwardUnix(target, socketPath, daemonTimeout)
	if err != nil {
		return apperr.New(400, "%v", err)
	}
	defer tun.Stop()
	client := daemonHTTP(tun.Path)
	client.Timeout = timeout
	return fn(host, client)
}

// withDaemonSocket runs fn against a forwarded host daemon socket.
func withDaemonSocket(ctx *Context, hostID string, fn func(*http.Client) error) error {
	return withDaemonClient(ctx, hostID, daemonTimeout, func(_ store.Host, client *http.Client) error {
		return fn(client)
	})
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

// DeleteStackImage removes one image by reference or id.
func DeleteStackImage(ctx *Context, hostID, ref string) error {
	ref, err := normalizeImageRef(ref)
	if err != nil {
		return err
	}
	return withDaemonSocket(ctx, hostID, func(client *http.Client) error {
		if _, err := daemonRequest(client, http.MethodDelete, "/images/"+daemonImagePath(ref), nil); err != nil {
			return apperr.New(400, "%v", err)
		}
		return nil
	})
}

// PruneStackImages removes every image not used by a container on one host.
func PruneStackImages(ctx *Context, hostID string) (StackImagePruneResult, error) {
	result := StackImagePruneResult{Deleted: []string{}}
	err := withDaemonSocket(ctx, hostID, func(client *http.Client) error {
		filters, err := json.Marshal(map[string]map[string]bool{"dangling": {"false": true}})
		if err != nil {
			return err
		}
		data, err := daemonRequest(client, http.MethodPost, "/images/prune?filters="+url.QueryEscape(string(filters)), nil)
		if err != nil {
			return apperr.New(400, "%v", err)
		}
		var raw struct {
			ImagesDeleted []struct {
				Deleted  string `json:"Deleted"`
				Untagged string `json:"Untagged"`
			} `json:"ImagesDeleted"`
			SpaceReclaimed int64 `json:"SpaceReclaimed"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return apperr.New(400, "prune response: %v", err)
		}
		result.SpaceReclaimed = raw.SpaceReclaimed
		for _, item := range raw.ImagesDeleted {
			label := strings.TrimSpace(item.Untagged)
			if label == "" {
				label = strings.TrimSpace(item.Deleted)
			}
			if label != "" {
				result.Deleted = append(result.Deleted, label)
			}
		}
		return nil
	})
	return result, err
}

// PullStackImage pulls an image onto one host, reporting streamed progress.
func PullStackImage(ctx *Context, hostID, ref string) error {
	ref, err := normalizeImageRef(ref)
	if err != nil {
		return err
	}
	return withDaemonClient(ctx, hostID, 0, func(host store.Host, client *http.Client) error {
		ctx.report(fmt.Sprintf("Pulling %s on %s", ref, host.Name), 0, 0)
		progress := newPullProgress()
		throttle := reportThrottle{interval: 300 * time.Millisecond}
		err := pullImageStream(client, ref, func(ev imagePullEvent) {
			progress.update(ev)
			if summary := progress.summary(); summary != "" {
				msg := fmt.Sprintf("Pulling %s on %s: %s", ref, host.Name, summary)
				throttle.emit(msg, func(message string) { ctx.report(message, 0, 0) })
			}
		})
		if err != nil {
			return apperr.New(400, "pull %s: %v", ref, err)
		}
		ctx.report(fmt.Sprintf("Pulled %s on %s", ref, host.Name), 0, 0)
		return nil
	})
}

func containerComposeProject(client *http.Client, id string) (string, bool, error) {
	data, status, err := daemonRequestFull(client, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil)
	if err != nil {
		if status == http.StatusNotFound {
			return "", false, nil
		}
		return "", false, err
	}
	var info struct {
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
		Labels map[string]string `json:"Labels"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return "", true, err
	}
	project := composeProjectLabel(info.Config.Labels)
	if project == "" {
		project = composeProjectLabel(info.Labels)
	}
	if project != "" {
		return project, true, nil
	}
	// Some engine versions expose labels only in the list shape. Check it before
	// allowing deletion so a Compose container is never removed here.
	listData, err := daemonRequest(client, http.MethodGet, "/containers/json?all=1", nil)
	if err != nil {
		return "", true, err
	}
	containers, err := parseDaemonContainers(listData)
	if err != nil {
		return "", true, err
	}
	for _, c := range containers {
		if c.ID == id || (len(id) >= 12 && strings.HasPrefix(c.ID, id)) || c.Name == id || c.Name == strings.TrimPrefix(id, "/") {
			return c.Project, true, nil
		}
	}
	return "", true, nil
}

// cleanContainerID trims and validates a container id or name taken from a
// request before it is placed in a daemon URL path.
func cleanContainerID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", apperr.New(400, "container id is required")
	}
	if len(id) > 256 || strings.ContainsAny(id, " \t\r\n?#\\") {
		return "", apperr.New(400, "invalid container id")
	}
	return id, nil
}

const (
	defaultContainerLogTail = 200
	maxContainerLogTail     = 2000
	maxContainerLogBytes    = 512 << 10
	maxDockerLogFrame       = 16 << 20
)

func normalizeContainerLogTail(tail int) int {
	if tail <= 0 {
		return defaultContainerLogTail
	}
	if tail > maxContainerLogTail {
		return maxContainerLogTail
	}
	return tail
}

func containerLogQuery(tail int, follow bool) string {
	q := url.Values{}
	q.Set("stdout", "1")
	q.Set("stderr", "1")
	q.Set("timestamps", "1")
	q.Set("tail", strconv.Itoa(tail))
	if follow {
		q.Set("follow", "1")
	}
	return q.Encode()
}

// StackContainerLogs returns the tail of one container's combined stdout and
// stderr from a host's daemon.
func StackContainerLogs(ctx *Context, hostID, id string, tail int) (string, error) {
	id, err := cleanContainerID(id)
	if err != nil {
		return "", err
	}
	tail = normalizeContainerLogTail(tail)
	var logs string
	err = withDaemonSocket(ctx, hostID, func(client *http.Client) error {
		data, err := daemonRequest(client, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs?"+containerLogQuery(tail, false), nil)
		if err != nil {
			return apperr.New(400, "%v", err)
		}
		logs = decodeContainerLogs(data)
		return nil
	})
	if err != nil {
		return "", err
	}
	return logs, nil
}

// StackContainerLogStream follows one container's log stream, calling ready
// once the daemon connection is open and emit for each decoded chunk until
// clientCtx is canceled or the daemon closes the stream.
func StackContainerLogStream(clientCtx context.Context, ctx *Context, hostID, id string, tail int, ready func(), emit func(string) error) error {
	id, err := cleanContainerID(id)
	if err != nil {
		return err
	}
	tail = normalizeContainerLogTail(tail)
	_, target, socketPath, err := daemonForHost(ctx, hostID)
	if err != nil {
		return err
	}
	tun, err := remote.ForwardUnix(target, socketPath, daemonTimeout)
	if err != nil {
		return apperr.New(400, "%v", err)
	}
	defer tun.Stop()
	client := daemonHTTP(tun.Path)
	client.Timeout = 0 // stream until the client cancels or the daemon closes it
	req, err := http.NewRequestWithContext(clientCtx, http.MethodGet, "http://daemon/containers/"+url.PathEscape(id)+"/logs?"+containerLogQuery(tail, true), nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		if clientCtx.Err() != nil {
			return clientCtx.Err()
		}
		return apperr.New(400, "%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return apperr.New(400, "%v", daemonErrorMessage(data, resp.Status))
	}
	if ready != nil {
		ready()
	}
	decoder := dockerLogDecoder{}
	buf := make([]byte, 32<<10)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if err := decoder.push(buf[:n], emit); err != nil {
				return err
			}
		}
		if readErr != nil {
			if clientCtx.Err() != nil {
				return clientCtx.Err()
			}
			if errors.Is(readErr, io.EOF) {
				return decoder.flush(emit)
			}
			return apperr.New(400, "%v", readErr)
		}
	}
}

// decodeContainerLogs turns a daemon logs response into text.
func decodeContainerLogs(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	var b strings.Builder
	decoder := dockerLogDecoder{}
	emit := func(text string) error {
		b.WriteString(text)
		return nil
	}
	_ = decoder.push(data, emit)
	_ = decoder.flush(emit)
	return clampContainerLogs(b.String())
}

// dockerLogDecoder decodes Docker's multiplexed stream incrementally. Non-TTY
// streams use 8-byte headers before each chunk; raw output (TTY containers or
// some engines) is detected from the first bytes and passed through as-is.
type dockerLogDecoder struct {
	mode int // 0 undecided, 1 framed, 2 raw
	buf  []byte
}

func (d *dockerLogDecoder) push(data []byte, emit func(string) error) error {
	if len(data) == 0 {
		return nil
	}
	d.buf = append(d.buf, data...)
	for {
		switch d.mode {
		case 0:
			if d.buf[0] > 2 {
				d.mode = 2
				continue
			}
			if len(d.buf) < 4 {
				return nil
			}
			if d.buf[1] != 0 || d.buf[2] != 0 || d.buf[3] != 0 {
				d.mode = 2
				continue
			}
			if len(d.buf) < 8 {
				return nil
			}
			d.mode = 1
		case 2:
			chunk := string(d.buf)
			d.buf = d.buf[:0]
			return emit(chunk)
		case 1:
			if len(d.buf) < 8 {
				return nil
			}
			if d.buf[0] > 2 || d.buf[1] != 0 || d.buf[2] != 0 || d.buf[3] != 0 {
				d.mode = 2
				continue
			}
			size := int(binary.BigEndian.Uint32(d.buf[4:8]))
			if size > maxDockerLogFrame {
				d.mode = 2
				continue
			}
			if len(d.buf) < 8+size {
				return nil
			}
			chunk := string(d.buf[8 : 8+size])
			d.buf = d.buf[8+size:]
			if err := emit(chunk); err != nil {
				return err
			}
			if len(d.buf) == 0 {
				return nil
			}
		}
	}
}

func (d *dockerLogDecoder) flush(emit func(string) error) error {
	if len(d.buf) == 0 || d.mode == 1 {
		return nil
	}
	chunk := string(d.buf)
	d.buf = nil
	return emit(chunk)
}

func clampContainerLogs(text string) string {
	if len(text) <= maxContainerLogBytes {
		return text
	}
	tail := text[len(text)-maxContainerLogBytes:]
	for len(tail) > 0 && tail[0]&0xC0 == 0x80 {
		tail = tail[1:]
	}
	return "[earlier output truncated]\n" + tail
}

// ApplyStackContainer runs start, stop, restart, or delete on one container.
// Deleting a container that belongs to a Compose project is refused.
func ApplyStackContainer(ctx *Context, hostID, id, action string) error {
	id, err := cleanContainerID(id)
	if err != nil {
		return err
	}
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "start", "stop", "restart", "delete":
	default:
		return apperr.New(400, "invalid container action")
	}
	return withDaemonSocket(ctx, hostID, func(client *http.Client) error {
		escaped := url.PathEscape(id)
		if action == "delete" {
			project, found, err := containerComposeProject(client, id)
			if err != nil {
				return apperr.New(400, "%v", err)
			}
			if !found {
				return apperr.New(404, "container not found")
			}
			if project != "" {
				return apperr.New(409, "container is part of Compose project %q; delete it from its deployment", project)
			}
			if _, err := daemonRequest(client, http.MethodDelete, "/containers/"+escaped, nil); err != nil {
				return apperr.New(400, "%v", err)
			}
			return nil
		}
		if _, err := daemonRequest(client, http.MethodPost, "/containers/"+escaped+"/"+action, nil); err != nil {
			return apperr.New(400, "%v", err)
		}
		return nil
	})
}
