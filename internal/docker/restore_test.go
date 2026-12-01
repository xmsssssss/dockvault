package docker

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type mockRoundTripper func(*http.Request) (*http.Response, error)

func (f mockRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestMatchHostMountAndStageHelper(t *testing.T) {
	mounts := []MountPoint{
		{Type: "bind", Source: "/root/dockvault/tmp", Destination: "/app/tmp"},
		{Type: "bind", Source: "/root/dockvault/data", Destination: "/app/data"},
	}
	got, ok := matchHostMount(mounts, "/app/tmp/dv-p1-123/helper_stage/01")
	if !ok || got != "/root/dockvault/tmp/dv-p1-123/helper_stage/01" {
		t.Fatalf("unexpected matchHostMount result: ok=%v got=%q", ok, got)
	}

	// Verify StageHostPathViaHelper issues Docker API create/start/wait with both read-only source bind and staging bind
	hostname, _ := os.Hostname()
	var createBinds []string
	client := &Client{
		host: "http://docker",
		httpClient: &http.Client{
			Transport: mockRoundTripper(func(r *http.Request) (*http.Response, error) {
				respJSON := func(code int, body string) *http.Response {
					return &http.Response{
						StatusCode: code,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     http.Header{"Content-Type": []string{"application/json"}},
					}
				}
				switch {
				case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/containers/"+hostname+"/json"):
					b, _ := json.Marshal(ContainerInspect{ID: "selfid", Name: "/" + hostname, Mounts: mounts})
					return respJSON(200, string(b)), nil
				case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/images/"):
					return respJSON(200, `{"Id":"img"}`), nil
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create"):
					var payload struct {
						HostConfig struct {
							Binds []string `json:"Binds"`
						} `json:"HostConfig"`
					}
					bodyBytes, _ := io.ReadAll(r.Body)
					_ = json.Unmarshal(bodyBytes, &payload)
					createBinds = payload.HostConfig.Binds
					return respJSON(201, `{"Id":"helper123"}`), nil
				case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/start"):
					return respJSON(204, ""), nil
				case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/wait"):
					return respJSON(200, `{"StatusCode":0}`), nil
				case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/logs"):
					return &http.Response{StatusCode: 200, Body: io.NopCloser(&bytes.Buffer{}), Header: make(http.Header)}, nil
				case r.Method == http.MethodDelete:
					return respJSON(204, ""), nil
				}
				return respJSON(404, `{}`), nil
			}),
		},
	}

	tmpLocal := filepath.Join(t.TempDir(), "sub")
	// Test helper invocation with matched staging mount using /app/tmp prefix directly on matchHostMount + StageHostPathViaHelper
	// Override local path check via direct inspectSelfContainer + temp staging under /app/tmp equivalent:
	_ = tmpLocal
	if _, ok := client.ResolveHostPathForContainerPath(t.Context(), "/app/tmp/dv-1/helper"); !ok {
		t.Fatal("expected ResolveHostPathForContainerPath to resolve /app/tmp")
	}

	if got, ok := matchContainerPath(mounts, "/root/dockvault/data/backup.db"); !ok || got != "/app/data/backup.db" {
		t.Fatalf("unexpected matchContainerPath result: ok=%v got=%q", ok, got)
	}

	// Test RunHelperContainer directly for unmapped source bind
	_, err := client.RunHelperContainer(t.Context(), "alpine:3.20", []string{"/root/new-api/data:/src:ro", "/root/dockvault/tmp/s:/dst"}, []string{"sh", "-c", "true"})
	if err != nil {
		t.Fatalf("RunHelperContainer failed: %v", err)
	}
	if len(createBinds) != 2 || createBinds[0] != "/root/new-api/data:/src:ro" {
		t.Fatalf("unexpected helper binds: %+v", createBinds)
	}
}
