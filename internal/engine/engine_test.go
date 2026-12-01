package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dockvault/internal/config"
	"dockvault/internal/crypto"
	"dockvault/internal/db"
	"dockvault/internal/docker"
	"dockvault/internal/models"
)

func TestBackupRetentionVerifyRestoreAndSelfBackup(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	tempDir := filepath.Join(root, "tmp")
	remoteRoot := filepath.Join(root, "remote_openlist")
	srcDir := filepath.Join(root, "source_app")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "config.yml"), []byte("env: prod\n"), 0o644)

	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("TEMP_DIR", tempDir)
	t.Setenv("SERVER_ID", "node-alpha")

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

	mgr := NewManager(cfg, database, docker.NewClient(cfg.DockerHost))

	st := models.StorageTarget{
		Name:      "local-sim",
		Type:      "local",
		Endpoint:  remoteRoot,
		BasePath:  "/backups",
		IsDefault: true,
	}
	if err := database.Create(&st).Error; err != nil {
		t.Fatal(err)
	}

	encPass, _ := crypto.EncryptString(cfg.MasterKey, "vault-secret")
	proj := models.Project{
		Name:              "web-app",
		Enabled:           true,
		CronExpr:          "0 3 * * *",
		StorageID:         st.ID,
		Compression:       "zstd",
		EncryptionEnabled: true,
		EncryptionPassEnc: encPass,
		OrchestrationMode: "hot",
		RetentionCount:    2,
		LocalKeepCount:    1,
		SkipIfUnchanged:   true,
		Units: []models.ProjectUnit{
			{SortOrder: 1, Name: "app_data", UnitType: "host_path", SourcePath: srcDir},
		},
	}
	if err := database.Create(&proj).Error; err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// 1. First backup succeeds
	rec1, err := mgr.RunProjectBackup(ctx, proj.ID, "manual")
	if err != nil || rec1.Status != "success" {
		t.Fatalf("first backup failed: %v %+v", err, rec1)
	}

	// 2. Second backup with identical content should be skipped
	recSkip, err := mgr.RunProjectBackup(ctx, proj.ID, "manual")
	if err != nil || recSkip.Status != "skipped" {
		t.Fatalf("expected skipped backup, got status=%s err=%v", recSkip.Status, err)
	}

	// 3. Modify content twice more to produce 3 total successful backups -> retention=2 should prune rec1
	for i := 0; i < 2; i++ {
		time.Sleep(1100 * time.Millisecond) // ensure unique timestamp filename
		_ = os.WriteFile(filepath.Join(srcDir, "config.yml"), []byte("env: prod-"+string(rune('a'+i))+"\n"), 0o644)
		rec, err := mgr.RunProjectBackup(ctx, proj.ID, "manual")
		if err != nil || rec.Status != "success" {
			t.Fatalf("backup iteration %d failed: %v", i, err)
		}
	}

	var unpruned int64
	database.Model(&models.BackupRecord{}).Where("project_id = ? AND status = ? AND pruned = ?", proj.ID, "success", false).Count(&unpruned)
	if unpruned != 2 {
		t.Fatalf("expected 2 unpruned backups after retention=2, got %d", unpruned)
	}

	var latest models.BackupRecord
	database.Where("project_id = ? AND status = ? AND pruned = ?", proj.ID, "success", false).Order("started_at DESC").First(&latest)

	// 4. Verify latest encrypted archive
	entries, _, err := mgr.VerifyBackup(ctx, latest.ID, "")
	if err != nil || entries == 0 {
		t.Fatalf("VerifyBackup failed: entries=%d err=%v", entries, err)
	}

	// 5. Restore to a new host path
	restoredDir := filepath.Join(root, "restored")
	err = mgr.ExecuteRestore(ctx, "restore-test", RestoreRequest{
		StorageID:   st.ID,
		RemotePath:  latest.RemotePath,
		Passphrase:  "vault-secret",
		CleanTarget: true,
		Mappings: []RestoreMapping{
			{
				UnitArchivePrefix: "units/01_app_data",
				UnitType:          "host_path",
				TargetMode:        "host_path",
				TargetHostPath:    restoredDir,
			},
		},
	})
	if err != nil {
		t.Fatalf("ExecuteRestore failed: %v", err)
	}
	restoredBytes, err := os.ReadFile(filepath.Join(restoredDir, "config.yml"))
	if err != nil || string(restoredBytes) != "env: prod-b\n" {
		t.Fatalf("restored content mismatch: %q err=%v", string(restoredBytes), err)
	}

	// 6. Self-backup test
	settings := mgr.GetSettings()
	settings.SelfBackupStorageID = st.ID
	_ = mgr.SaveSettings(settings)
	selfRec, err := mgr.RunSelfBackup(ctx, "manual")
	if err != nil || selfRec.Status != "success" {
		t.Fatalf("RunSelfBackup failed: %v %+v", err, selfRec)
	}
}

func TestSelfBackupMountGuards(t *testing.T) {
	self := &docker.ContainerInspect{ID: "self-id"}
	other := &docker.ContainerInspect{ID: "other-id"}
	cfg := &config.Config{DataDir: "/app/data", TempDir: "/app/tmp"}

	// DockVault self container should keep /app/data but skip tmp, host mirrors, and docker.sock
	if skip, _ := shouldSkipContainerMount(self, self, docker.MountPoint{Type: "bind", Source: "/root/dockvault/data", Destination: "/app/data"}, cfg); skip {
		t.Fatal("expected /app/data mount on self container NOT to be skipped")
	}
	for _, dst := range []string{"/app/tmp", "/host/opt/docker", "/var/lib/docker/volumes", "/var/run/docker.sock"} {
		if skip, _ := shouldSkipContainerMount(self, self, docker.MountPoint{Type: "bind", Source: "/x", Destination: dst}, cfg); !skip {
			t.Fatalf("expected %s on self container to be skipped", dst)
		}
	}
	// Other containers still skip sockets but keep normal mounts
	if skip, _ := shouldSkipContainerMount(other, self, docker.MountPoint{Type: "bind", Source: "/root/app/data", Destination: "/data"}, cfg); skip {
		t.Fatal("expected normal mount on other container NOT to be skipped")
	}
	if skip, _ := shouldSkipContainerMount(other, self, docker.MountPoint{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock"}, cfg); !skip {
		t.Fatal("expected docker.sock on other container to be skipped")
	}

	// Exclude active workDir if backing up a parent path
	ex := appendWorkDirExclude("/app/tmp/dv-p2-123", "/app/tmp", []string{"*.log"})
	if len(ex) != 2 || ex[1] != "dv-p2-123/" {
		t.Fatalf("expected workDir exclude dv-p2-123/, got %+v", ex)
	}
}
