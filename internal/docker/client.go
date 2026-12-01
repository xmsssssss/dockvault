package docker

import (
	"bufio"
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
	"strings"
	"time"
)

const apiVersion = "v1.43"

// Client talks to the Docker Engine API over Unix socket or TCP.
type Client struct {
	host       string
	httpClient *http.Client
	dialer     func(ctx context.Context) (net.Conn, error)
}

// NewClient creates a Docker Engine client for the given DOCKER_HOST (unix:// or tcp://).
func NewClient(dockerHost string) *Client {
	host := strings.TrimSpace(dockerHost)
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}

	var dialer func(ctx context.Context) (net.Conn, error)
	baseURL := "http://docker"

	switch {
	case strings.HasPrefix(host, "unix://"):
		sockPath := strings.TrimPrefix(host, "unix://")
		dialer = func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", sockPath)
		}
	case strings.HasPrefix(host, "tcp://"), strings.HasPrefix(host, "http://"):
		addr := strings.TrimPrefix(strings.TrimPrefix(host, "tcp://"), "http://")
		baseURL = "http://" + strings.TrimRight(addr, "/")
		dialer = func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
		}
	default:
		// Windows npipe or unsupported scheme falls back gracefully during Ping.
		dialer = func(ctx context.Context) (net.Conn, error) {
			return nil, fmt.Errorf("docker socket scheme not available on this host: %s", host)
		}
	}

	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer(ctx)
		},
	}

	return &Client{
		host: baseURL,
		httpClient: &http.Client{
			Transport: tr,
			Timeout:   60 * time.Second,
		},
		dialer: dialer,
	}
}

func (c *Client) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.host+"/"+apiVersion+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("docker API %s %s (%d): %s", method, path, resp.StatusCode, strings.TrimSpace(string(errBytes)))
	}
	return resp, nil
}

// Ping verifies connectivity to the Docker daemon.
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.host+"/_ping", nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("docker ping returned status %d", resp.StatusCode)
	}
	return nil
}

// ContainerSummary mirrors Docker's /containers/json entry.
type ContainerSummary struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Labels  map[string]string `json:"Labels"`
	Created int64             `json:"Created"`
	Mounts  []MountPoint      `json:"Mounts"`
}

// MountPoint describes a container volume or bind mount.
type MountPoint struct {
	Type        string `json:"Type"` // volume | bind | tmpfs
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	Mode        string `json:"Mode"`
	RW          bool   `json:"RW"`
}

// ContainerInspect holds key fields from /containers/{id}/json.
type ContainerInspect struct {
	ID      string `json:"Id"`
	Name    string `json:"Name"`
	Created string `json:"Created"`
	State   struct {
		Status  string `json:"Status"`
		Running bool   `json:"Running"`
		Paused  bool   `json:"Paused"`
	} `json:"State"`
	Config struct {
		Image        string              `json:"Image"`
		Env          []string            `json:"Env"`
		Cmd          []string            `json:"Cmd"`
		Labels       map[string]string   `json:"Labels"`
		ExposedPorts map[string]struct{} `json:"ExposedPorts"`
	} `json:"Config"`
	HostConfig struct {
		PortBindings  map[string][]PortBinding `json:"PortBindings"`
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Networks map[string]struct{} `json:"Networks"`
	} `json:"NetworkSettings"`
	Mounts []MountPoint `json:"Mounts"`
}

// PortBinding describes a host-to-container port mapping.
type PortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

// VolumeSummary describes a Docker named volume.
type VolumeSummary struct {
	Name       string            `json:"Name"`
	Driver     string            `json:"Driver"`
	Mountpoint string            `json:"Mountpoint"`
	Labels     map[string]string `json:"Labels"`
}

func (c *Client) ListContainers(ctx context.Context, all bool) ([]ContainerSummary, error) {
	q := "0"
	if all {
		q = "1"
	}
	resp, err := c.request(ctx, http.MethodGet, "/containers/json?all="+q, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var list []ContainerSummary
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}
	return list, nil
}

func (c *Client) InspectContainer(ctx context.Context, idOrName string) (*ContainerInspect, error) {
	resp, err := c.request(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out ContainerInspect
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListVolumes(ctx context.Context) ([]VolumeSummary, error) {
	resp, err := c.request(ctx, http.MethodGet, "/volumes", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Volumes []VolumeSummary `json:"Volumes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Volumes, nil
}

func (c *Client) StartContainer(ctx context.Context, idOrName string) error {
	resp, err := c.request(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/start", nil)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

func (c *Client) StopContainer(ctx context.Context, idOrName string, timeoutSec int) error {
	if timeoutSec <= 0 {
		timeoutSec = 20
	}
	resp, err := c.request(ctx, http.MethodPost, fmt.Sprintf("/containers/%s/stop?t=%d", url.PathEscape(idOrName), timeoutSec), nil)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

func (c *Client) PauseContainer(ctx context.Context, idOrName string) error {
	resp, err := c.request(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/pause", nil)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

func (c *Client) UnpauseContainer(ctx context.Context, idOrName string) error {
	resp, err := c.request(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/unpause", nil)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

// ExecStream runs a command inside a container, optionally streaming stdin and writing stdout to stdoutWriter.
func (c *Client) ExecStream(ctx context.Context, container string, cmd []string, env []string, stdin io.Reader, stdoutWriter io.Writer) (string, error) {
	resp, err := c.request(ctx, http.MethodPost, "/containers/"+url.PathEscape(container)+"/exec", map[string]any{
		"AttachStdin":  stdin != nil,
		"AttachStdout": true,
		"AttachStderr": true,
		"Tty":          false,
		"Env":          env,
		"Cmd":          cmd,
	})
	if err != nil {
		return "", err
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		_ = resp.Body.Close()
		return "", err
	}
	_ = resp.Body.Close()

	conn, err := c.dialer(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()

	bodyBytes, _ := json.Marshal(map[string]any{
		"Detach": false,
		"Tty":    false,
	})
	reqStr := fmt.Sprintf(
		"POST /%s/exec/%s/start HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: %d\r\n\r\n%s",
		apiVersion, created.ID, len(bodyBytes), string(bodyBytes),
	)
	if _, err := io.WriteString(conn, reqStr); err != nil {
		return "", err
	}

	br := bufio.NewReader(conn)
	httpResp, err := http.ReadResponse(br, nil)
	if err != nil {
		return "", fmt.Errorf("docker exec hijack response: %w", err)
	}
	if httpResp.StatusCode >= 400 {
		return "", fmt.Errorf("docker exec start failed (%d)", httpResp.StatusCode)
	}

	// Stream stdin concurrently if provided.
	if stdin != nil {
		go func() {
			_, _ = io.Copy(conn, stdin)
			if cw, ok := conn.(interface{ CloseWrite() error }); ok {
				_ = cw.CloseWrite()
			}
		}()
	}

	var stderrBuf bytes.Buffer
	if stdoutWriter == nil {
		stdoutWriter = io.Discard
	}
	if err := DemuxDockerStream(br, stdoutWriter, &stderrBuf); err != nil {
		return stderrBuf.String(), err
	}

	// Inspect exec exit code
	inspectResp, err := c.request(ctx, http.MethodGet, "/exec/"+created.ID+"/json", nil)
	if err != nil {
		return stderrBuf.String(), err
	}
	defer inspectResp.Body.Close()
	var execState struct {
		ExitCode int `json:"ExitCode"`
	}
	if err := json.NewDecoder(inspectResp.Body).Decode(&execState); err == nil && execState.ExitCode != 0 {
		return stderrBuf.String(), fmt.Errorf("exec exited with code %d: %s", execState.ExitCode, strings.TrimSpace(stderrBuf.String()))
	}
	return stderrBuf.String(), nil
}

// DemuxDockerStream parses Docker's 8-byte multiplexed stream header framing into stdout and stderr.
func DemuxDockerStream(r io.Reader, stdout, stderr io.Writer) error {
	var header [8]byte
	for {
		_, err := io.ReadFull(r, header[:])
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		streamType := header[0]
		size := binary.BigEndian.Uint32(header[4:8])
		if size == 0 {
			continue
		}
		var dst io.Writer
		switch streamType {
		case 1:
			dst = stdout
		case 2:
			dst = stderr
		default:
			dst = io.Discard
		}
		if _, err := io.CopyN(dst, r, int64(size)); err != nil {
			return err
		}
	}
}

// PullImageIfMissing pulls a small helper image if it is not yet present locally.
func (c *Client) PullImageIfMissing(ctx context.Context, image string) error {
	resp, err := c.request(ctx, http.MethodGet, "/images/"+url.PathEscape(image)+"/json", nil)
	if err == nil {
		_ = resp.Body.Close()
		return nil
	}
	pullResp, err := c.request(ctx, http.MethodPost, "/images/create?fromImage="+url.QueryEscape(image), nil)
	if err != nil {
		return err
	}
	defer pullResp.Body.Close()
	_, _ = io.Copy(io.Discard, pullResp.Body)
	return nil
}

// RunHelperContainer creates and runs a transient container with the specified bind mounts and script.
func (c *Client) RunHelperContainer(ctx context.Context, image string, binds []string, cmd []string) (string, error) {
	if image == "" {
		image = "alpine:3.20"
	}
	if err := c.PullImageIfMissing(ctx, image); err != nil {
		return "", fmt.Errorf("pull helper image %s: %w", image, err)
	}

	resp, err := c.request(ctx, http.MethodPost, "/containers/create", map[string]any{
		"Image": image,
		"Cmd":   cmd,
		"HostConfig": map[string]any{
			"Binds":      binds,
			"AutoRemove": false,
		},
	})
	if err != nil {
		return "", err
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		_ = resp.Body.Close()
		return "", err
	}
	_ = resp.Body.Close()

	defer func() {
		rmCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if rmResp, err := c.request(rmCtx, http.MethodDelete, "/containers/"+created.ID+"?force=true", nil); err == nil {
			_ = rmResp.Body.Close()
		}
	}()

	if err := c.StartContainer(ctx, created.ID); err != nil {
		return "", err
	}

	waitResp, err := c.request(ctx, http.MethodPost, "/containers/"+created.ID+"/wait", nil)
	if err != nil {
		return "", err
	}
	var waitOut struct {
		StatusCode int `json:"StatusCode"`
		Error      *struct {
			Message string `json:"Message"`
		} `json:"Error"`
	}
	_ = json.NewDecoder(waitResp.Body).Decode(&waitOut)
	_ = waitResp.Body.Close()

	var logsOut bytes.Buffer
	if logResp, err := c.request(ctx, http.MethodGet, "/containers/"+created.ID+"/logs?stdout=1&stderr=1", nil); err == nil {
		_ = DemuxDockerStream(logResp.Body, &logsOut, &logsOut)
		_ = logResp.Body.Close()
	}

	if waitOut.Error != nil && waitOut.Error.Message != "" {
		return logsOut.String(), errors.New(waitOut.Error.Message)
	}
	if waitOut.StatusCode != 0 {
		return logsOut.String(), fmt.Errorf("helper container exited with code %d: %s", waitOut.StatusCode, strings.TrimSpace(logsOut.String()))
	}
	return logsOut.String(), nil
}
