package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"dockvault/internal/config"
	"dockvault/internal/db"
	"dockvault/internal/docker"
	"dockvault/internal/engine"
)

func TestAPIAuthStorageProjectDashboardFlow(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DATA_DIR", filepath.Join(root, "data"))
	t.Setenv("TEMP_DIR", filepath.Join(root, "tmp"))
	t.Setenv("SERVER_ID", "test-node")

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

	doReq := func(method, path, token string, body any) *httptest.ResponseRecorder {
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

	// 1. Uninitialized status
	stRec := doReq("GET", "/api/auth/status", "", nil)
	if stRec.Code != http.StatusOK {
		t.Fatalf("status expected 200, got %d", stRec.Code)
	}

	// 2. Setup initial admin
	setupRec := doReq("POST", "/api/auth/setup", "", map[string]string{
		"username":  "admin",
		"password":  "Secret123",
		"server_id": "test-node",
	})
	if setupRec.Code != http.StatusOK {
		t.Fatalf("setup expected 200, got %d: %s", setupRec.Code, setupRec.Body.String())
	}
	var setupOut struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(setupRec.Body.Bytes(), &setupOut)
	if setupOut.Token == "" {
		t.Fatal("expected JWT token from setup")
	}

	// 3. Unauthorized dashboard check
	unauthRec := doReq("GET", "/api/dashboard/overview", "", nil)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", unauthRec.Code)
	}

	// 4. Create local storage target
	storRec := doReq("POST", "/api/storages", setupOut.Token, map[string]any{
		"name":       "local-test",
		"type":       "local",
		"endpoint":   filepath.Join(root, "remote"),
		"base_path":  "/backups",
		"is_default": true,
	})
	if storRec.Code != http.StatusOK {
		t.Fatalf("create storage failed: %d %s", storRec.Code, storRec.Body.String())
	}
	var storOut struct {
		ID uint `json:"id"`
	}
	_ = json.Unmarshal(storRec.Body.Bytes(), &storOut)

	// 5. Create project with retention=10
	projRec := doReq("POST", "/api/projects", setupOut.Token, map[string]any{
		"name":               "demo-stack",
		"enabled":            true,
		"cron_expr":          "0 3 * * *",
		"storage_id":         storOut.ID,
		"compression":        "zstd",
		"orchestration_mode": "hot",
		"retention_count":    10,
		"units": []map[string]any{
			{"name": "app_cfg", "unit_type": "host_path", "source_path": root},
		},
	})
	if projRec.Code != http.StatusOK {
		t.Fatalf("create project failed: %d %s", projRec.Code, projRec.Body.String())
	}

	// 6. Dashboard overview returns project_stats
	dashRec := doReq("GET", "/api/dashboard/overview", setupOut.Token, nil)
	if dashRec.Code != http.StatusOK {
		t.Fatalf("dashboard failed: %d %s", dashRec.Code, dashRec.Body.String())
	}
	var dashOut struct {
		ProjectStats []any `json:"project_stats"`
	}
	_ = json.Unmarshal(dashRec.Body.Bytes(), &dashOut)
	if len(dashOut.ProjectStats) != 1 {
		t.Fatalf("expected 1 project stat, got %d", len(dashOut.ProjectStats))
	}

	// 7. Root and SPA routes must return 200 HTML without 301 redirect loop
	for _, p := range []string{"/", "/index.html", "/login"} {
		rec := doReq("GET", p, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d (location=%q)", p, rec.Code, rec.Header().Get("Location"))
		}
	}
}
