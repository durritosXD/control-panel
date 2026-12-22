package docker

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Container represents a summary row from the Docker Engine API.
type Container struct {
	ID      string   `json:"id"`
	ShortID string   `json:"short_id"`
	Name    string   `json:"name"`
	Image   string   `json:"image"`
	State   string   `json:"state"`  // running, exited, created, paused, restarting
	Status  string   `json:"status"` // e.g. "Up 4 days (healthy)"
	Ports   []string `json:"ports"`
	Project string   `json:"project"`
	Created int64    `json:"created"`
}

// Client is a lightweight Docker Engine API client supporting unix:// and tcp:// hosts.
type Client struct {
	httpClient *http.Client
	streamHTTP *http.Client
	baseURL    string
}

// NewClient creates a Docker Engine client from DOCKER_HOST (unix:///var/run/docker.sock or tcp://host:2375).
func NewClient(dockerHost string) (*Client, error) {
	u, err := url.Parse(dockerHost)
	if err != nil {
		return nil, fmt.Errorf("parse DOCKER_HOST: %w", err)
	}

	var transport *http.Transport
	var baseURL string

	switch u.Scheme {
	case "unix":
		sockPath := u.Path
		if sockPath == "" {
			sockPath = "/var/run/docker.sock"
		}
		transport = &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sockPath)
			},
		}
		baseURL = "http://docker"
	case "tcp", "http", "https":
		scheme := "http"
		if u.Scheme == "https" {
			scheme = "https"
		}
		transport = &http.Transport{
			DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		}
		baseURL = fmt.Sprintf("%s://%s", scheme, u.Host)
	default:
		return nil, fmt.Errorf("unsupported DOCKER_HOST scheme: %q", u.Scheme)
	}

	return &Client{
		httpClient: &http.Client{Transport: transport, Timeout: 15 * time.Second},
		streamHTTP: &http.Client{Transport: transport},
		baseURL:    baseURL,
	}, nil
}

// Ping checks whether the Docker daemon is reachable.
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/_ping", nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("docker ping returned HTTP %d", resp.StatusCode)
	}
	return nil
}

type apiContainer struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Created int64             `json:"Created"`
	Labels  map[string]string `json:"Labels"`
	Ports   []struct {
		IP          string `json:"IP"`
		PrivatePort int    `json:"PrivatePort"`
		PublicPort  int    `json:"PublicPort"`
		Type        string `json:"Type"`
	} `json:"Ports"`
}

// ListContainers returns all containers (running and stopped).
func (c *Client) ListContainers(ctx context.Context) ([]Container, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/containers/json?all=1", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("docker list HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var raw []apiContainer
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}

	out := make([]Container, 0, len(raw))
	for _, rc := range raw {
		name := rc.ID
		if len(rc.Names) > 0 {
			name = strings.TrimPrefix(rc.Names[0], "/")
		}
		shortID := rc.ID
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}
		portSet := make([]string, 0, len(rc.Ports))
		seen := make(map[string]bool)
		for _, p := range rc.Ports {
			var label string
			if p.PublicPort > 0 {
				ip := p.IP
				if ip == "" || ip == "0.0.0.0" {
					label = fmt.Sprintf("%d->%d/%s", p.PublicPort, p.PrivatePort, p.Type)
				} else {
					label = fmt.Sprintf("%s:%d->%d/%s", ip, p.PublicPort, p.PrivatePort, p.Type)
				}
			} else {
				label = fmt.Sprintf("%d/%s", p.PrivatePort, p.Type)
			}
			if !seen[label] {
				seen[label] = true
				portSet = append(portSet, label)
			}
		}
		sort.Strings(portSet)
		out = append(out, Container{
			ID:      rc.ID,
			ShortID: shortID,
			Name:    name,
			Image:   rc.Image,
			State:   strings.ToLower(rc.State),
			Status:  rc.Status,
			Ports:   portSet,
			Project: rc.Labels["com.docker.compose.project"],
			Created: rc.Created,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].State != out[j].State {
			if out[i].State == "running" {
				return true
			}
			if out[j].State == "running" {
				return false
			}
		}
		return out[i].Name < out[j].Name
	})

	return out, nil
}

// ContainerAction runs start, stop, or restart on a container ID/name.
func (c *Client) ContainerAction(ctx context.Context, id, action string) error {
	if !isValidID(id) {
		return errors.New("invalid container identifier")
	}
	var endpoint string
	switch action {
	case "start":
		endpoint = fmt.Sprintf("/containers/%s/start", url.PathEscape(id))
	case "stop":
		endpoint = fmt.Sprintf("/containers/%s/stop?t=10", url.PathEscape(id))
	case "restart":
		endpoint = fmt.Sprintf("/containers/%s/restart?t=10", url.PathEscape(id))
	default:
		return fmt.Errorf("unsupported action: %q", action)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Docker returns 204 (ok) or 304 (already started/stopped).
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified || resp.StatusCode == http.StatusOK {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return fmt.Errorf("docker %s HTTP %d: %s", action, resp.StatusCode, strings.TrimSpace(string(body)))
}

// StreamLogs streams container stdout/stderr lines until ctx is cancelled or EOF.
// It handles both TTY (raw) and non-TTY (8-byte multiplexed header) Docker streams.
func (c *Client) StreamLogs(ctx context.Context, id string, tail int, emit func(line string) error) error {
	if !isValidID(id) {
		return errors.New("invalid container identifier")
	}
	if tail <= 0 || tail > 2000 {
		tail = 200
	}

	isTTY, err := c.isTTY(ctx, id)
	if err != nil {
		return err
	}

	logURL := fmt.Sprintf("%s/containers/%s/logs?stdout=1&stderr=1&follow=1&timestamps=1&tail=%d",
		c.baseURL, url.PathEscape(id), tail)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, logURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.streamHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("docker logs HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	if isTTY {
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			if err := emit(scanner.Text()); err != nil {
				return err
			}
		}
		return scanner.Err()
	}

	// Demultiplex Docker 8-byte frame headers: [streamType, 0, 0, 0, uint32 big-endian size].
	header := make([]byte, 8)
	for {
		if _, err := io.ReadFull(resp.Body, header); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		frameSize := binary.BigEndian.Uint32(header[4:8])
		if frameSize == 0 {
			continue
		}
		if frameSize > 4*1024*1024 {
			return fmt.Errorf("unexpected docker log frame size: %d", frameSize)
		}
		payload := make([]byte, frameSize)
		if _, err := io.ReadFull(resp.Body, payload); err != nil {
			return err
		}
		for _, line := range strings.Split(strings.TrimRight(string(payload), "\r\n"), "\n") {
			if err := emit(strings.TrimRight(line, "\r")); err != nil {
				return err
			}
		}
	}
}

func (c *Client) isTTY(ctx context.Context, id string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("%s/containers/%s/json", c.baseURL, url.PathEscape(id)), nil)
	if err != nil {
		return false, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("docker inspect HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Config struct {
			Tty bool `json:"Tty"`
		} `json:"Config"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return false, err
	}
	return payload.Config.Tty, nil
}

func isValidID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.'
		if !ok {
			return false
		}
	}
	return true
}
