package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dockvault/internal/archive"
	"dockvault/internal/crypto"
	"dockvault/internal/docker"
	"dockvault/internal/models"
	"dockvault/internal/notify"
	"dockvault/internal/storage"
)

// RemoteBackupSummary represents one discoverable backup archive on remote storage.
type RemoteBackupSummary struct {
	ServerID     string    `json:"server_id"`
	ProjectName  string    `json:"project_name"`
	Filename     string    `json:"filename"`
	RemotePath   string    `json:"remote_path"`
	ManifestPath string    `json:"manifest_path"`
	Size         int64     `json:"size"`
	Modified     time.Time `json:"modified"`
	IsSelfBackup bool      `json:"is_self_backup"`
}

// RestoreMapping maps a unit inside a backup archive to a target container or host path.
type RestoreMapping struct {
	UnitArchivePrefix string `json:"unit_archive_prefix"`
	UnitType          string `json:"unit_type"`
	TargetMode        string `json:"target_mode"` // container_mount | container_db | host_path
	TargetContainer   string `json:"target_container"`
	TargetMountDest   string `json:"target_mount_dest"`
	TargetHostPath    string `json:"target_host_path"`
	DBName            string `json:"db_name"`
	DBUser            string `json:"db_user"`
	DBPass            string `json:"db_pass"`
	DBHost            string `json:"db_host"`
	DBPort            int    `json:"db_port"`
	DumpFilename      string `json:"dump_filename"`
}

// RestoreRequest configures a cross-server or local restore operation.
type RestoreRequest struct {
	StorageID        uint             `json:"storage_id"`
	RemotePath       string           `json:"remote_path"`
	LocalArchivePath string           `json:"local_archive_path"`
	Passphrase       string           `json:"passphrase"`
	AutoStopStart    bool             `json:"auto_stop_start"`
	CleanTarget      bool             `json:"clean_target"`
	RollbackSnapshot bool             `json:"rollback_snapshot"`
	Mappings         []RestoreMapping `json:"mappings"`
}

// DiscoverRemoteBackups traverses OpenList/{basePath}/{server}/{project}/{YYYY-MM}/ to list available backups.
func (m *Manager) DiscoverRemoteBackups(ctx context.Context, storageID uint) ([]RemoteBackupSummary, error) {
	var st models.StorageTarget
	if err := m.DB.First(&st, storageID).Error; err != nil {
		return nil, err
	}
	prov, err := storage.NewProvider(&st, m.Cfg.MasterKey)
	if err != nil {
		return nil, err
	}

	var results []RemoteBackupSummary
	servers, err := prov.List(ctx, prov.BasePath())
	if err != nil {
		return nil, err
	}
	for _, srv := range servers {
		if !srv.IsDir {
			continue
		}
		projects, err := prov.List(ctx, srv.Path)
		if err != nil {
			continue
		}
		for _, proj := range projects {
			if !proj.IsDir {
				continue
			}
			if proj.Name == "_self" {
				files, err := prov.List(ctx, proj.Path)
				if err != nil {
					continue
				}
				for _, f := range files {
					if f.IsDir || strings.HasSuffix(f.Name, ".manifest.json") {
						continue
					}
					results = append(results, RemoteBackupSummary{
						ServerID:     srv.Name,
						ProjectName:  "_self",
						Filename:     f.Name,
						RemotePath:   f.Path,
						Size:         f.Size,
						Modified:     f.Modified,
						IsSelfBackup: true,
					})
				}
				continue
			}

			months, err := prov.List(ctx, proj.Path)
			if err != nil {
				continue
			}
			for _, mon := range months {
				if !mon.IsDir {
					continue
				}
				files, err := prov.List(ctx, mon.Path)
				if err != nil {
					continue
				}
				manifestSet := map[string]string{}
				for _, f := range files {
					if !f.IsDir && strings.HasSuffix(f.Name, ".manifest.json") {
						base := strings.TrimSuffix(f.Name, ".manifest.json")
						manifestSet[base] = f.Path
					}
				}
				for _, f := range files {
					if f.IsDir || strings.HasSuffix(f.Name, ".manifest.json") {
						continue
					}
					results = append(results, RemoteBackupSummary{
						ServerID:     srv.Name,
						ProjectName:  proj.Name,
						Filename:     f.Name,
						RemotePath:   f.Path,
						ManifestPath: manifestSet[f.Name],
						Size:         f.Size,
						Modified:     f.Modified,
					})
				}
			}
		}
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].Modified.After(results[j].Modified)
	})
	return results, nil
}

// FetchRemoteManifest reads and parses a remote .manifest.json file.
func (m *Manager) FetchRemoteManifest(ctx context.Context, storageID uint, manifestPath string) (*Manifest, error) {
	var st models.StorageTarget
	if err := m.DB.First(&st, storageID).Error; err != nil {
		return nil, err
	}
	prov, err := storage.NewProvider(&st, m.Cfg.MasterKey)
	if err != nil {
		return nil, err
	}
	raw, err := prov.ReadBytes(ctx, manifestPath, 16*1024*1024)
	if err != nil {
		return nil, err
	}
	var man Manifest
	if err := json.Unmarshal(raw, &man); err != nil {
		return nil, err
	}
	return &man, nil
}

func (m *Manager) decryptAndDetectArchive(srcPath, passphrase, workDir string, logf func(string, ...any)) (string, string, error) {
	baseName := filepath.Base(srcPath)
	workingPath := srcPath
	if strings.HasSuffix(strings.ToLower(srcPath), ".enc") || crypto.IsEncryptedArchive(srcPath) {
		if passphrase == "" {
			return "", "", fmt.Errorf("归档已加密，请提供解密密码")
		}
		decPath := filepath.Join(workDir, strings.TrimSuffix(baseName, ".enc"))
		logf("正在解密归档...")
		if err := crypto.DecryptFile(srcPath, decPath, passphrase); err != nil {
			return "", "", err
		}
		workingPath = decPath
	}
	comp := "zstd"
	if strings.Contains(strings.ToLower(workingPath), ".tar.gz") || strings.HasSuffix(strings.ToLower(workingPath), ".tgz") {
		comp = "gzip"
	}
	return workingPath, comp, nil
}

func (m *Manager) resolveUploadedArchivePath(localArchivePath string) (string, error) {
	uploadsRoot := filepath.Clean(filepath.Join(m.Cfg.TempDir, "uploads"))
	cleaned := filepath.Clean(localArchivePath)
	rel, err := filepath.Rel(uploadsRoot, cleaned)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return "", fmt.Errorf("invalid uploaded archive path")
	}
	if _, err := os.Stat(cleaned); err != nil {
		return "", err
	}
	return cleaned, nil
}

func (m *Manager) prepareLocalArchive(ctx context.Context, prov storage.Provider, remotePath, passphrase, workDir string, logf func(string, ...any)) (string, string, error) {
	baseName := path.Base(remotePath)
	dlPath := filepath.Join(workDir, baseName)

	// Check local hot cache first
	var rec models.BackupRecord
	if err := m.DB.Where("remote_path = ? AND local_path != ''", remotePath).First(&rec).Error; err == nil {
		if _, sErr := os.Stat(rec.LocalPath); sErr == nil {
			logf("命中本地热备缓存，跳过远程下载: %s", rec.LocalPath)
			dlPath = rec.LocalPath
			return m.decryptAndDetectArchive(dlPath, passphrase, workDir, logf)
		}
	}

	logf("正在从远程存储下载归档: %s", remotePath)
	if err := prov.DownloadFile(ctx, remotePath, dlPath, nil); err != nil {
		return "", "", err
	}
	return m.decryptAndDetectArchive(dlPath, passphrase, workDir, logf)
}

// InspectLocalArchive parses an uploaded archive to build a best-effort Manifest for RestoreView.
func (m *Manager) InspectLocalArchive(localArchivePath, passphrase string) (*Manifest, error) {
	safePath, err := m.resolveUploadedArchivePath(localArchivePath)
	if err != nil {
		return nil, err
	}
	workDir, err := os.MkdirTemp(m.Cfg.TempDir, "dv-inspect-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	workingPath, comp, err := m.decryptAndDetectArchive(safePath, passphrase, workDir, func(string, ...any) {})
	if err != nil {
		return nil, err
	}
	entries, composeYAML, err := archive.IndexArchive(workingPath, comp)
	if err != nil {
		return nil, err
	}

	unitMap := map[string]*ManifestUnit{}
	var unitKeys []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Path, "units/") {
			continue
		}
		parts := strings.Split(e.Path, "/")
		if len(parts) < 2 {
			continue
		}
		slug := parts[1]
		prefix := "units/" + slug
		u, ok := unitMap[prefix]
		if !ok {
			uType := "host_path"
			if len(parts) >= 3 && strings.HasPrefix(parts[2], "mount_") {
				uType = "container_mounts"
			}
			u = &ManifestUnit{
				Name:          slug,
				UnitType:      uType,
				ArchivePrefix: prefix,
			}
			unitMap[prefix] = u
			unitKeys = append(unitKeys, prefix)
		}
		if !e.IsDir && len(parts) == 3 {
			switch {
			case strings.HasSuffix(parts[2], ".sql"):
				u.UnitType = "db_mysql"
				u.DumpFilename = parts[2]
			case strings.HasSuffix(parts[2], ".rdb"):
				u.UnitType = "db_redis"
				u.DumpFilename = parts[2]
			case strings.HasSuffix(parts[2], ".archive"):
				u.UnitType = "db_mongo"
				u.DumpFilename = parts[2]
			case strings.HasSuffix(parts[2], ".sqlite"):
				u.UnitType = "db_sqlite"
				u.DumpFilename = parts[2]
			}
		}
	}
	sort.Strings(unitKeys)
	units := make([]ManifestUnit, 0, len(unitKeys))
	for _, k := range unitKeys {
		units = append(units, *unitMap[k])
	}

	fi, _ := os.Stat(safePath)
	var archSize int64
	if fi != nil {
		archSize = fi.Size()
	}
	return &Manifest{
		Version:     "1.0",
		ServerID:    "local-upload",
		ProjectName: filepath.Base(safePath),
		Compression: comp,
		Encrypted:   strings.HasSuffix(strings.ToLower(safePath), ".enc") || crypto.IsEncryptedArchive(safePath),
		ArchiveSize: archSize,
		CreatedAt:   time.Now(),
		Units:       units,
		ComposeYAML: composeYAML,
		Index:       entries,
	}, nil
}

// PrepareRecordDownload returns a readable local file path (from cache or remote download) and cleanup callback.
func (m *Manager) PrepareRecordDownload(ctx context.Context, recordID uint) (string, string, func(), error) {
	var rec models.BackupRecord
	if err := m.DB.First(&rec, recordID).Error; err != nil {
		return "", "", nil, err
	}
	if rec.LocalPath != "" {
		if _, err := os.Stat(rec.LocalPath); err == nil {
			return rec.LocalPath, filepath.Base(rec.LocalPath), func() {}, nil
		}
	}
	if rec.RemotePath == "" {
		return "", "", nil, fmt.Errorf("archive path not available")
	}
	var st models.StorageTarget
	if err := m.DB.First(&st, rec.StorageID).Error; err != nil {
		return "", "", nil, err
	}
	prov, err := storage.NewProvider(&st, m.Cfg.MasterKey)
	if err != nil {
		return "", "", nil, err
	}
	workDir, err := os.MkdirTemp(m.Cfg.TempDir, "dv-dl-*")
	if err != nil {
		return "", "", nil, err
	}
	baseName := path.Base(rec.RemotePath)
	dlPath := filepath.Join(workDir, baseName)
	if err := prov.DownloadFile(ctx, rec.RemotePath, dlPath, nil); err != nil {
		_ = os.RemoveAll(workDir)
		return "", "", nil, err
	}
	return dlPath, baseName, func() { _ = os.RemoveAll(workDir) }, nil
}

// DeleteBackupRecord removes a backup record and optionally deletes the remote archive & manifest.
func (m *Manager) DeleteBackupRecord(ctx context.Context, recordID uint, deleteRemote bool) error {
	var rec models.BackupRecord
	if err := m.DB.First(&rec, recordID).Error; err != nil {
		return err
	}
	if deleteRemote && rec.RemotePath != "" && rec.StorageID > 0 {
		var st models.StorageTarget
		if err := m.DB.First(&st, rec.StorageID).Error; err == nil {
			if prov, err := storage.NewProvider(&st, m.Cfg.MasterKey); err == nil {
				_ = prov.Delete(ctx, rec.RemotePath)
				if rec.ManifestPath != "" {
					_ = prov.Delete(ctx, rec.ManifestPath)
				}
			}
		}
	}
	if rec.LocalPath != "" {
		_ = os.Remove(rec.LocalPath)
		_ = os.Remove(rec.LocalPath + ".manifest.json")
	}
	return m.DB.Delete(&rec).Error
}

// RollbackInfo describes a pre-restore rollback snapshot stored in DataDir/rollbacks.
type RollbackInfo struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

// ListRollbacks lists saved rollback snapshot folders.
func (m *Manager) ListRollbacks() []RollbackInfo {
	rbRoot := filepath.Join(m.Cfg.DataDir, "rollbacks")
	entries, err := os.ReadDir(rbRoot)
	if err != nil {
		return []RollbackInfo{}
	}
	var out []RollbackInfo
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		var sz int64
		if f, err := os.Stat(filepath.Join(rbRoot, e.Name(), "before.tar.zst")); err == nil {
			sz = f.Size()
		}
		out = append(out, RollbackInfo{
			Name:      e.Name(),
			Size:      sz,
			CreatedAt: fi.ModTime(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// DeleteRollback removes one rollback snapshot folder cleanly.
func (m *Manager) DeleteRollback(name string) error {
	clean := filepath.Base(name)
	if clean == "." || clean == ".." || clean == "" {
		return fmt.Errorf("invalid rollback name")
	}
	return os.RemoveAll(filepath.Join(m.Cfg.DataDir, "rollbacks", clean))
}

// VerifyBackup downloads (or reads local cache), checks SHA-256 and tar stream integrity.
func (m *Manager) VerifyBackup(ctx context.Context, recordID uint, passphrase string) (int, int64, error) {
	var rec models.BackupRecord
	if err := m.DB.First(&rec, recordID).Error; err != nil {
		return 0, 0, err
	}
	var st models.StorageTarget
	if err := m.DB.First(&st, rec.StorageID).Error; err != nil {
		return 0, 0, err
	}
	prov, err := storage.NewProvider(&st, m.Cfg.MasterKey)
	if err != nil {
		return 0, 0, err
	}

	workDir, err := os.MkdirTemp(m.Cfg.TempDir, "dv-verify-*")
	if err != nil {
		return 0, 0, err
	}
	defer os.RemoveAll(workDir)

	if passphrase == "" && rec.Encrypted && rec.ProjectID > 0 {
		var proj models.Project
		if err := m.DB.First(&proj, rec.ProjectID).Error; err == nil {
			passphrase, _ = crypto.DecryptString(m.Cfg.MasterKey, proj.EncryptionPassEnc)
		}
	}

	localArchive, comp, err := m.prepareLocalArchive(ctx, prov, rec.RemotePath, passphrase, workDir, func(string, ...any) {})
	if err != nil {
		return 0, 0, err
	}

	count, totalBytes, err := archive.VerifyArchive(localArchive, comp)
	if err != nil {
		return count, totalBytes, err
	}
	now := time.Now()
	_ = m.DB.Model(&rec).Updates(map[string]any{"verified": true, "verified_at": now}).Error
	return count, totalBytes, nil
}

// ExtractSingleFileFromRemote downloads (or reads an uploaded archive) and streams one internal file to dst.
func (m *Manager) ExtractSingleFileFromRemote(ctx context.Context, storageID uint, remotePath, localArchivePath, internalPath, passphrase string, dst io.Writer) error {
	workDir, err := os.MkdirTemp(m.Cfg.TempDir, "dv-single-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)

	var localArchive, comp string
	if localArchivePath != "" {
		safePath, err := m.resolveUploadedArchivePath(localArchivePath)
		if err != nil {
			return err
		}
		localArchive, comp, err = m.decryptAndDetectArchive(safePath, passphrase, workDir, func(string, ...any) {})
		if err != nil {
			return err
		}
	} else {
		var st models.StorageTarget
		if err := m.DB.First(&st, storageID).Error; err != nil {
			return err
		}
		prov, err := storage.NewProvider(&st, m.Cfg.MasterKey)
		if err != nil {
			return err
		}
		localArchive, comp, err = m.prepareLocalArchive(ctx, prov, remotePath, passphrase, workDir, func(string, ...any) {})
		if err != nil {
			return err
		}
	}
	_, err = archive.ExtractSingleFile(localArchive, comp, internalPath, dst)
	return err
}

// ExecuteRestore runs a cross-server or local restore into selected containers or host paths.
func (m *Manager) ExecuteRestore(ctx context.Context, taskID string, req RestoreRequest) (retErr error) {
	runCtx, cancel := context.WithCancel(ctx)
	m.RegisterTaskCancel(taskID, cancel)
	defer func() {
		cancel()
		m.UnregisterTaskCancel(taskID)
		settings := m.GetSettings()
		targetLabel := req.RemotePath
		if targetLabel == "" {
			targetLabel = filepath.Base(req.LocalArchivePath)
		}
		if retErr != nil {
			_ = notify.Send(context.Background(), settings.Notify, notify.Event{
				Title:    "跨机/本地数据恢复失败",
				Message:  fmt.Sprintf("档案: %s\n错误: %v", targetLabel, retErr),
				Status:   "failed",
				Project:  "restore",
				ServerID: settings.ServerID,
			})
		} else {
			_ = notify.Send(context.Background(), settings.Notify, notify.Event{
				Title:    "数据恢复执行完成",
				Message:  fmt.Sprintf("档案: %s | 恢复单元数: %d", targetLabel, len(req.Mappings)),
				Status:   "success",
				Project:  "restore",
				ServerID: settings.ServerID,
			})
		}
	}()
	ctx = runCtx

	logf := func(format string, args ...any) {
		m.Logs.Append(taskID, fmt.Sprintf(format, args...))
	}

	workDir, err := os.MkdirTemp(m.Cfg.TempDir, "dv-restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)

	var localArchive, comp string
	if req.LocalArchivePath != "" {
		safePath, err := m.resolveUploadedArchivePath(req.LocalArchivePath)
		if err != nil {
			logf("ERROR: %v", err)
			return err
		}
		localArchive, comp, err = m.decryptAndDetectArchive(safePath, req.Passphrase, workDir, logf)
		if err != nil {
			logf("ERROR: %v", err)
			return err
		}
	} else {
		var st models.StorageTarget
		if err := m.DB.First(&st, req.StorageID).Error; err != nil {
			return err
		}
		prov, err := storage.NewProvider(&st, m.Cfg.MasterKey)
		if err != nil {
			return err
		}
		localArchive, comp, err = m.prepareLocalArchive(ctx, prov, req.RemotePath, req.Passphrase, workDir, logf)
		if err != nil {
			logf("ERROR: %v", err)
			return err
		}
	}

	// Track containers stopped so we always start them back cleanly
	stopped := map[string]bool{}
	defer func() {
		for cname := range stopped {
			logf("正在拉起已恢复容器: %s", cname)
			if err := m.Docker.StartContainer(context.Background(), cname); err != nil {
				logf("警告: 启动容器 %s 失败: %v", cname, err)
			}
		}
	}()

	for idx, mp := range req.Mappings {
		logf("处理恢复单元 %d/%d: %s -> %s", idx+1, len(req.Mappings), mp.UnitArchivePrefix, mp.TargetMode)
		switch mp.TargetMode {
		case "host_path":
			if mp.TargetHostPath == "" {
				return fmt.Errorf("target_host_path is required")
			}
			if req.RollbackSnapshot {
				rbDir := filepath.Join(m.Cfg.DataDir, "rollbacks", fmt.Sprintf("rb_%d_%d", time.Now().Unix(), idx))
				_ = os.MkdirAll(rbDir, 0o755)
				logf("创建本地回滚快照至 %s", rbDir)
				_, _ = archive.PackArchive(filepath.Join(rbDir, "before.tar.zst"), "zstd", []archive.SourceSpec{{Prefix: "before", SourcePath: mp.TargetHostPath}}, nil)
			}
			n, err := archive.ExtractSubtreeToDir(localArchive, comp, mp.UnitArchivePrefix, mp.TargetHostPath, req.CleanTarget)
			if err != nil {
				return err
			}
			logf("宿主机目录恢复完成 (%d 项)", n)

		case "container_mount":
			ins, err := m.Docker.InspectContainer(ctx, mp.TargetContainer)
			if err != nil {
				return fmt.Errorf("inspect target container %s: %w", mp.TargetContainer, err)
			}
			var targetMount *docker.MountPoint
			for i := range ins.Mounts {
				if ins.Mounts[i].Destination == mp.TargetMountDest {
					targetMount = &ins.Mounts[i]
					break
				}
			}
			if targetMount == nil {
				return fmt.Errorf("container %s does not have mount destination %s", mp.TargetContainer, mp.TargetMountDest)
			}

			if req.AutoStopStart && ins.State.Running && !stopped[mp.TargetContainer] {
				logf("恢复前安全停止容器: %s", mp.TargetContainer)
				if err := m.Docker.StopContainer(ctx, mp.TargetContainer, 30); err != nil {
					return err
				}
				stopped[mp.TargetContainer] = true
			}

			tarName := fmt.Sprintf("unit_%d.tar", idx)
			tarPath := filepath.Join(workDir, tarName)
			matched, err := archive.ExtractSubtreeToTar(localArchive, comp, mp.UnitArchivePrefix, tarPath)
			if err != nil {
				return err
			}
			logf("提取单元数据流 (%d 项)，准备写入 %s:%s", matched, mp.TargetContainer, mp.TargetMountDest)

			if hostWorkDir, ok := m.Docker.ResolveHostPathForContainerPath(ctx, workDir); ok {
				out, err := m.Docker.RestoreMountViaHelper(ctx, m.Cfg.HelperImage, targetMount.Source, hostWorkDir, tarName, req.CleanTarget)
				if err != nil {
					return fmt.Errorf("helper restore failed: %w (%s)", err, out)
				}
				logf("辅助容器写入完成 (已保留数字 UID/GID 权限)")
			} else if _, err := os.Stat(targetMount.Source); err == nil {
				// Running directly on the Linux host
				n, err := archive.ExtractSubtreeToDir(localArchive, comp, mp.UnitArchivePrefix, targetMount.Source, req.CleanTarget)
				if err != nil {
					return err
				}
				logf("直接写入挂载源完成 (%d 项)", n)
			} else {
				// Fallback to Docker PutContainerArchive API
				f, err := os.Open(tarPath)
				if err != nil {
					return err
				}
				putErr := m.Docker.PutContainerArchive(ctx, mp.TargetContainer, mp.TargetMountDest, f)
				_ = f.Close()
				if putErr != nil {
					return putErr
				}
				logf("已通过 Docker Archive API 写入容器挂载点")
			}

		case "container_db":
			if mp.TargetContainer == "" {
				return fmt.Errorf("target_container is required for database restore")
			}
			ins, err := m.Docker.InspectContainer(ctx, mp.TargetContainer)
			if err != nil {
				return err
			}
			if !ins.State.Running {
				logf("数据库导入需要容器运行中，正在启动 %s...", mp.TargetContainer)
				if err := m.Docker.StartContainer(ctx, mp.TargetContainer); err != nil {
					return err
				}
				time.Sleep(3 * time.Second)
			}
			dumpName := mp.DumpFilename
			if dumpName == "" {
				dumpName = "dump.sql"
			}
			internalPath := path.Join(mp.UnitArchivePrefix, dumpName)
			localDump := filepath.Join(workDir, fmt.Sprintf("db_restore_%d", idx))
			outF, err := os.Create(localDump)
			if err != nil {
				return err
			}
			_, extErr := archive.ExtractSingleFile(localArchive, comp, internalPath, outF)
			_ = outF.Close()
			if extErr != nil {
				return extErr
			}

			logf("正在向容器 [%s] 执行热导入 (%s)...", mp.TargetContainer, mp.UnitType)
			dbSpec, credNote := m.Docker.ResolveDBSpec(ctx, docker.DBSpec{
				Type:      mp.UnitType,
				Container: mp.TargetContainer,
				DBName:    mp.DBName,
				User:      mp.DBUser,
				Password:  mp.DBPass,
				Host:      mp.DBHost,
				Port:      mp.DBPort,
			})
			if credNote != "" {
				logf("数据库 [%s] %s", mp.TargetContainer, credNote)
			}
			if err := m.Docker.RestoreDatabase(ctx, dbSpec, localDump); err != nil {
				return err
			}
			logf("数据库 [%s] 热导入成功!", mp.TargetContainer)

		default:
			return fmt.Errorf("unsupported target_mode: %s", mp.TargetMode)
		}
	}

	logf("全部恢复步骤执行完毕!")
	return nil
}

// ImportSelfBackupFromRemote downloads a _self backup from OpenList and restores backup.db + .master.key.
func (m *Manager) ImportSelfBackupFromRemote(ctx context.Context, storageID uint, remotePath string) error {
	var st models.StorageTarget
	if err := m.DB.First(&st, storageID).Error; err != nil {
		return err
	}
	prov, err := storage.NewProvider(&st, m.Cfg.MasterKey)
	if err != nil {
		return err
	}
	workDir, err := os.MkdirTemp(m.Cfg.TempDir, "dv-self-restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)

	dlPath := filepath.Join(workDir, path.Base(remotePath))
	if err := prov.DownloadFile(ctx, remotePath, dlPath, nil); err != nil {
		return err
	}
	outDir := filepath.Join(workDir, "extracted")
	if _, err := archive.ExtractSubtreeToDir(dlPath, "zstd", "self", outDir, true); err != nil {
		return err
	}
	newDB := filepath.Join(outDir, "backup.db")
	if _, err := os.Stat(newDB); err != nil {
		return fmt.Errorf("self backup missing backup.db")
	}
	if sqlDB, err := m.DB.DB(); err == nil {
		_ = sqlDB.Close()
	}
	if err := copyFile(newDB, filepath.Join(m.Cfg.DataDir, "backup.db")); err != nil {
		return err
	}
	if mk := filepath.Join(outDir, ".master.key"); fileExists(mk) {
		_ = copyFile(mk, filepath.Join(m.Cfg.DataDir, ".master.key"))
	}
	return nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
