package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dockvault/internal/config"
	"dockvault/internal/db"
	"dockvault/internal/docker"
	"dockvault/internal/engine"
)

func TestMCPServerStatsControlAndPermissions(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DATA_DIR", filepath.Join(root, "data"))
	t.Setenv("TEMP_DIR", filepath.Join(root, "tmp"))
	t.Setenv("SERVER_ID", "mcp-node")

	srcDir := filepath.Join(root, "app_data")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "hello.txt"), []byte("hello dockvault mcp"), 0o644)

	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := database.DB()
	defer sqlDB.Close()

	mgr := engine.NewManager(cfg, database, docker.NewClient(cfg.DockerHost))
	router := NewRouter(mgr)

	doAPI := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var r bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = *bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, &r)
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Setup admin, local storage, and a test project
	setupRec := doAPI("POST", "/api/auth/setup", "", map[string]string{
		"username":  "admin",
		"password":  "Secret123",
		"server_id": "mcp-node",
	})
	if setupRec.Code != 200 {
		t.Fatalf("setup failed: %s", setupRec.Body.String())
	}
	var setupOut struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(setupRec.Body.Bytes(), &setupOut)
	jwtTok := setupOut.Token

	stRec := doAPI("POST", "/api/storages", jwtTok, map[string]any{
		"name":       "local-store",
		"type":       "local",
		"endpoint":   filepath.Join(root, "remote"),
		"base_path":  "/backups",
		"is_default": true,
	})
	if stRec.Code != 200 {
		t.Fatalf("storage create failed: %s", stRec.Body.String())
	}
	var stOut struct {
		ID uint `json:"id"`
	}
	_ = json.Unmarshal(stRec.Body.Bytes(), &stOut)

	projRec := doAPI("POST", "/api/projects", jwtTok, map[string]any{
		"name":               "demo-app",
		"enabled":            true,
		"cron_expr":          "0 3 * * *",
		"storage_id":         stOut.ID,
		"compression":        "zstd",
		"orchestration_mode": "hot",
		"retention_count":    5,
		"units": []map[string]any{
			{"name": "app-files", "unit_type": "host_path", "source_path": srcDir},
		},
	})
	if projRec.Code != 200 {
		t.Fatalf("project create failed: %s", projRec.Body.String())
	}

	// 1. Disabled by default
	disabledRec := doAPI("POST", "/mcp", "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if disabledRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when MCP disabled, got %d", disabledRec.Code)
	}

	// 2. Enable MCP & auto-generate token
	curSettings := mgr.GetSettings()
	curSettings.MCP.Enabled = true
	curSettings.MCP.AllowWrite = true
	upRec := doAPI("PUT", "/api/settings", jwtTok, curSettings)
	if upRec.Code != 200 {
		t.Fatalf("update settings failed: %s", upRec.Body.String())
	}
	revRec := doAPI("GET", "/api/settings/mcp/token", jwtTok, nil)
	if revRec.Code != 200 {
		t.Fatalf("reveal mcp token failed: %s", revRec.Body.String())
	}
	var revOut struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(revRec.Body.Bytes(), &revOut)
	if !strings.HasPrefix(revOut.Token, "dv_mcp_") {
		t.Fatalf("unexpected generated MCP token: %q", revOut.Token)
	}
	mcpTok := revOut.Token

	// Check GetSettings masks token & ExportConfig strips it
	maskedRec := doAPI("GET", "/api/settings", jwtTok, nil)
	if !strings.Contains(maskedRec.Body.String(), secretKeepSentinel) {
		t.Fatalf("expected MCP token masked in settings response")
	}
	expRec := doAPI("GET", "/api/settings/export", jwtTok, nil)
	if strings.Contains(expRec.Body.String(), mcpTok) {
		t.Fatalf("exported config leaked plaintext MCP token")
	}

	// 3. Unauthorized MCP call
	unauthRec := doAPI("POST", "/mcp", "wrong-token", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with bad MCP token, got %d", unauthRec.Code)
	}

	// 4. Initialize, notification, tools/list, resources/read
	initRec := doAPI("POST", "/mcp", mcpTok, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	if initRec.Code != 200 || !strings.Contains(initRec.Body.String(), "dockvault-mcp") {
		t.Fatalf("initialize failed: %d %s", initRec.Code, initRec.Body.String())
	}
	notifRec := doAPI("POST", "/mcp", mcpTok, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if notifRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for notification, got %d", notifRec.Code)
	}

	listRec := doAPI("POST", "/mcp", mcpTok, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	if listRec.Code != 200 || !strings.Contains(listRec.Body.String(), "get_overview_stats") || !strings.Contains(listRec.Body.String(), "trigger_backup") {
		t.Fatalf("tools/list unexpected: %s", listRec.Body.String())
	}

	decodeToolJSON := func(rec *httptest.ResponseRecorder) (map[string]any, bool) {
		var rpc struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil {
			t.Fatalf("unmarshal rpc response: %v body=%s", err, rec.Body.String())
		}
		if len(rpc.Result.Content) == 0 {
			t.Fatalf("empty MCP content: %s", rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(rpc.Result.Content[0].Text), &out); err != nil {
			t.Fatalf("unmarshal tool text json: %v text=%s", err, rpc.Result.Content[0].Text)
		}
		return out, rpc.Result.IsError
	}

	// 5. Trigger backup synchronously via MCP & inspect overview stats
	trigRec := doAPI("POST", "/mcp", mcpTok, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "trigger_backup",
			"arguments": map[string]any{"project_name": "demo-app", "wait_seconds": 15},
		},
	})
	trigOut, isErr := decodeToolJSON(trigRec)
	if trigRec.Code != 200 || isErr || trigOut["completed"] != true {
		t.Fatalf("trigger_backup via MCP failed: %d isErr=%v body=%s", trigRec.Code, isErr, trigRec.Body.String())
	}

	statsRec := doAPI("POST", "/mcp", mcpTok, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params":  map[string]any{"name": "get_overview_stats", "arguments": map[string]any{"days": 7}},
	})
	statsOut, isErr := decodeToolJSON(statsRec)
	summary, _ := statsOut["summary"].(map[string]any)
	if statsRec.Code != 200 || isErr || summary["total_backups"] != float64(1) {
		t.Fatalf("get_overview_stats unexpected: %s", statsRec.Body.String())
	}

	// 6. Toggle project & verify read-only guard when AllowWrite is false
	curSettings = mgr.GetSettings()
	curSettings.MCP.AllowWrite = false
	mgr.SaveSettings(curSettings)

	blockedRec := doAPI("POST", "/mcp", mcpTok, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "toggle_project",
			"arguments": map[string]any{"project_name": "demo-app", "enabled": false},
		},
	})
	_, isErr = decodeToolJSON(blockedRec)
	if blockedRec.Code != 200 || !isErr {
		t.Fatalf("expected MCP write tool blocked in read-only mode, got: %s", blockedRec.Body.String())
	}

	// 7. Legacy SSE transport test via in-memory ResponseWriter + io.Pipe (sandbox-safe, no TCP sockets)
	pr, pw := io.Pipe()
	defer pr.Close()
	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelSSE()
	sseReq := httptest.NewRequest("GET", "/mcp/sse?token="+mcpTok, nil).WithContext(sseCtx)
	sseW := &ssePipeWriter{header: make(http.Header), pw: pw, closeCh: make(chan bool, 1)}
	go func() {
		<-sseCtx.Done()
		select {
		case sseW.closeCh <- true:
		default:
		}
	}()
	go func() {
		router.ServeHTTP(sseW, sseReq)
		_ = pw.Close()
	}()

	br := bufio.NewReader(pr)
	var msgEndpoint string
	for i := 0; i < 5; i++ {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read sse line: %v", err)
		}
		if strings.HasPrefix(line, "data: ") {
			msgEndpoint = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			break
		}
	}
	if !strings.HasPrefix(msgEndpoint, "/mcp/message?sessionId=") {
		t.Fatalf("unexpected SSE endpoint event: %q", msgEndpoint)
	}

	postRec := doAPI("POST", msgEndpoint, "", map[string]any{"jsonrpc": "2.0", "id": 99, "method": "ping"})
	if postRec.Code != http.StatusAccepted {
		t.Fatalf("POST /mcp/message failed: %d %s", postRec.Code, postRec.Body.String())
	}

	var gotSSEMsg string
	for i := 0; i < 6; i++ {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read sse message: %v", err)
		}
		if strings.HasPrefix(line, "data: ") {
			gotSSEMsg = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			break
		}
	}
	if !strings.Contains(gotSSEMsg, `"id":99`) {
		t.Fatalf("expected ping response over SSE, got %q", gotSSEMsg)
	}
}

type ssePipeWriter struct {
	header  http.Header
	pw      *io.PipeWriter
	closeCh chan bool
}

func (w *ssePipeWriter) Header() http.Header         { return w.header }
func (w *ssePipeWriter) WriteHeader(int)             {}
func (w *ssePipeWriter) Write(p []byte) (int, error) { return w.pw.Write(p) }
func (w *ssePipeWriter) Flush()                      {}
func (w *ssePipeWriter) CloseNotify() <-chan bool    { return w.closeCh }
