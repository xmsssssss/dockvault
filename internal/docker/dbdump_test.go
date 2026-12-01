package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestResolveDBSpecFromInspect(t *testing.T) {
	t.Run("postgres empty user picks POSTGRES_USER and POSTGRES_PASSWORD", func(t *testing.T) {
		spec, _, probe := resolveDBSpecFromInspect(
			DBSpec{Type: "db_postgres", Container: "postgres"},
			map[string]string{"POSTGRES_USER": "newapi", "POSTGRES_PASSWORD": "secret"},
			nil,
		)
		if probe != "" {
			t.Fatalf("unexpected probe: %s", probe)
		}
		if spec.User != "newapi" || spec.Password != "secret" {
			t.Fatalf("got user=%q pass=%q", spec.User, spec.Password)
		}
	})

	t.Run("postgres UI default triggers probe when POSTGRES_USER differs", func(t *testing.T) {
		_, _, probe := resolveDBSpecFromInspect(
			DBSpec{Type: "db_postgres", Container: "postgres", User: "postgres"},
			map[string]string{"POSTGRES_USER": "root", "POSTGRES_PASSWORD": "pw"},
			nil,
		)
		if probe != "postgres_env_user" {
			t.Fatalf("expected postgres_env_user probe, got %q", probe)
		}
	})

	t.Run("mysql fills root password from MARIADB_ROOT_PASSWORD", func(t *testing.T) {
		spec, _, probe := resolveDBSpecFromInspect(
			DBSpec{Type: "db_mysql", Container: "db", User: "root"},
			map[string]string{"MARIADB_ROOT_PASSWORD": "mdb"},
			nil,
		)
		if probe != "" || spec.User != "root" || spec.Password != "mdb" {
			t.Fatalf("unexpected result: %+v probe=%q", spec, probe)
		}
	})

	t.Run("mysql empty user prefers app user when random root password set", func(t *testing.T) {
		spec, _, _ := resolveDBSpecFromInspect(
			DBSpec{Type: "db_mysql", Container: "db"},
			map[string]string{
				"MYSQL_RANDOM_ROOT_PASSWORD": "1",
				"MYSQL_USER":                 "app",
				"MYSQL_PASSWORD":             "apppw",
			},
			nil,
		)
		if spec.User != "app" || spec.Password != "apppw" {
			t.Fatalf("unexpected result: %+v", spec)
		}
	})

	t.Run("redis extracts requirepass from cmd", func(t *testing.T) {
		spec, _, _ := resolveDBSpecFromInspect(
			DBSpec{Type: "db_redis", Container: "redis", User: "root"},
			map[string]string{},
			[]string{"redis-server", "--requirepass", "rpass"},
		)
		if spec.Password != "rpass" {
			t.Fatalf("expected rpass, got %q", spec.Password)
		}
	})

	t.Run("mongo clears bogus default root when no auth env exists", func(t *testing.T) {
		spec, _, _ := resolveDBSpecFromInspect(
			DBSpec{Type: "db_mongo", Container: "mongo", User: "root"},
			map[string]string{},
			nil,
		)
		if spec.User != "" {
			t.Fatalf("expected empty user, got %q", spec.User)
		}
	})
}

func TestResolveDBSpecPostgresLiveProbe(t *testing.T) {
	var ins ContainerInspect
	ins.ID = "pg1"
	ins.Name = "/postgres"
	ins.Config.Env = []string{"POSTGRES_USER=root", "POSTGRES_PASSWORD=topsecret", "POSTGRES_DB=new-api"}
	insBytes, _ := json.Marshal(ins)

	client := &Client{
		host: "http://docker",
		dialer: func(ctx context.Context) (net.Conn, error) {
			cConn, sConn := net.Pipe()
			go func() {
				defer sConn.Close()
				_, _ = http.ReadRequest(bufio.NewReader(sConn))
				_, _ = io.WriteString(sConn, "HTTP/1.1 200 OK\r\nContent-Type: application/vnd.docker.raw-stream\r\n\r\n")
			}()
			return cConn, nil
		},
		httpClient: &http.Client{
			Transport: mockRoundTripper(func(r *http.Request) (*http.Response, error) {
				resp := func(code int, body string) *http.Response {
					return &http.Response{
						StatusCode: code,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     http.Header{"Content-Type": []string{"application/json"}},
					}
				}
				switch {
				case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/containers/postgres/json"):
					return resp(200, string(insBytes)), nil
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/exec"):
					return resp(201, `{"Id":"exec1"}`), nil
				case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/exec/exec1/start"):
					return &http.Response{
						StatusCode: 200,
						Body:       io.NopCloser(strings.NewReader("")),
						Header:     http.Header{"Content-Type": []string{"application/vnd.docker.raw-stream"}},
					}, nil
				case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/exec/exec1/json"):
					// Simulate role "postgres" failing with exit code 2
					return resp(200, `{"ExitCode":2}`), nil
				default:
					return resp(404, `{"message":"not found"}`), nil
				}
			}),
		},
	}

	resolved, note := client.ResolveDBSpec(context.Background(), DBSpec{
		Type:      "db_postgres",
		Container: "postgres",
		User:      "postgres",
	})
	if resolved.User != "root" || resolved.Password != "topsecret" {
		t.Fatalf("expected root/topsecret, got %+v", resolved)
	}
	if !strings.Contains(note, "POSTGRES_USER=root") {
		t.Fatalf("expected explanatory note, got %q", note)
	}

	// Remote Host set -> never inspect container env
	remote, rnote := client.ResolveDBSpec(context.Background(), DBSpec{
		Type:      "db_postgres",
		Container: "postgres",
		Host:      "10.0.0.5",
		User:      "postgres",
	})
	if remote.User != "postgres" || remote.Password != "" || rnote != "" {
		t.Fatalf("remote spec should remain untouched: %+v note=%q", remote, rnote)
	}
}
