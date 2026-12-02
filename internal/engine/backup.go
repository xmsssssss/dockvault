package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"dockvault/internal/archive"
	"dockvault/internal/config"
	"dockvault/internal/crypto"
	"dockvault/internal/db"
	"dockvault/internal/docker"
	"dockvault/internal/models"
	"dockvault/internal/notify"
	"dockvault/internal/storage"

	"gorm.io/gorm"
)

// ManifestUnit describes one unit backed up inside an archive for self-describing cross-server restore.
type ManifestUnit struct {
	Name            string   `json:"name"`
	UnitType        string   `json:"unit_type"`
	ArchivePrefix   string   `json:"archive_prefix"`
	SourcePath      string   `json:"source_path"`
	ContainerName   string   `json:"container_name"`
	DBName          string   `json:"db_name,omitempty"`
	DBUser          string   `json:"db_user,omitempty"`
	DumpFilename    string   `json:"dump_filename,omitempty"`
	MountedDests    []string `json:"mounted_dests,omitempty"`
}

// Manifest is stored alongside each archive (.manifest.json) and inside _meta/manifest.json.
type Manifest struct {
	Version            string                     `json:"version"`
	ServerID           string                     `json:"server_id"`
	ProjectName        string                     `json:"project_name"`
	Compression        string                     `json:"compression"`
	Encrypted          bool                       `json:"encrypted"`
	OrchestrationMode  string                     `json:"orchestration_mode"`
	SHA256             string                     `json:"sha256"`
	OriginalSize       int64                      `json:"original_size"`
	ArchiveSize        int64                      `json:"archive_size"`
	CreatedAt          time.Time                  `json:"created_at"`
	Units              []ManifestUnit             `json:"units"`
	ContainerSnapshots []docker.ContainerSnapshot `json:"container_snapshots"`
	ComposeYAML        string                     `json:"compose_yaml"`
	Index              []archive.FileEntry        `json:"index"`
}

// PreflightResult summarizes pre-backup health checks for a project.
type PreflightResult struct {
	OK     bool     `json:"ok"`
	Checks []string `json:"checks"`
	Errors []string `json:"errors"`
}

// PreflightProject verifies disk space, storage connectivity, container/DB readiness, and source paths.
func (m *Manager) PreflightProject(ctx context.Context, projectID uint) (*PreflightResult, error) {
	var proj models.Project
	if err := m.DB.Preload("Storage").Preload("Units", func(tx *gorm.DB) *gorm.DB {
		return tx.Order("sort_order ASC")
	}).First(&proj, projectID).Error; err != nil {
		return nil, err
	}
	res := &PreflightResult{OK: true}
	settings := m.GetSettings()

	if freeMB, err := freeDiskMB(m.Cfg.TempDir); err == nil {
		if freeMB < settings.MinFreeDiskMB {
			res.OK = false
			res.Errors = append(res.Errors, fmt.Sprintf("临时目录剩余空间不足: %d MB < 阈值 %d MB", freeMB, settings.MinFreeDiskMB))
		} else {
			res.Checks = append(res.Checks, fmt.Sprintf("临时目录空间充足 (%d MB 可用)", freeMB))
		}
	}

	if proj.Storage != nil {
		prov, err := storage.NewProvider(proj.Storage, m.Cfg.MasterKey)
		if err != nil {
			res.OK = false
			res.Errors = append(res.Errors, "存储适配器初始化失败: "+err.Error())
		} else if err := prov.Test(ctx); err != nil {
			res.OK = false
			res.Errors = append(res.Errors, "存储连接测试失败: "+err.Error())
		} else {
			res.Checks = append(res.Checks, fmt.Sprintf("存储目标 [%s] 连通正常", proj.Storage.Name))
		}
	}

	selfIns, _ := m.Docker.InspectSelf(ctx)

	for _, u := range proj.Units {
		switch u.UnitType {
		case "host_path":
			if _, err := os.Stat(m.resolveAccessibleHostPath(ctx, u.SourcePath)); err == nil {
				res.Checks = append(res.Checks, fmt.Sprintf("[%s] 宿主机路径可直接读取", u.Name))
			} else if _, ok := m.Docker.ResolveHostPathForContainerPath(ctx, m.Cfg.TempDir); ok {
				res.Checks = append(res.Checks, fmt.Sprintf("[%s] 路径 (%s) 未直接挂载，备份时将自动通过 Docker Helper 只读代理读取", u.Name, u.SourcePath))
			} else {
				res.OK = false
				res.Errors = append(res.Errors, fmt.Sprintf("[%s] 路径不可访问 (%s): %v；请挂载到 /host 或确保 DockVault 以 ./tmp:/app/tmp 运行", u.Name, u.SourcePath, err))
			}
		case "docker_volume":
			vols, err := m.Docker.ListVolumes(ctx)
			if err != nil {
				res.OK = false
				res.Errors = append(res.Errors, fmt.Sprintf("[%s] Docker 通信失败: %v", u.Name, err))
				continue
			}
			found := false
			for _, v := range vols {
				if v.Name == u.SourcePath {
					found = true
					if _, sErr := os.Stat(m.resolveAccessibleHostPath(ctx, v.Mountpoint)); sErr == nil {
						res.Checks = append(res.Checks, fmt.Sprintf("[%s] Docker 卷可直接读取 (%s)", u.Name, v.Name))
					} else {
						res.Checks = append(res.Checks, fmt.Sprintf("[%s] Docker 卷存在 (%s)，将自动通过 Helper 代理读取", u.Name, v.Name))
					}
					break
				}
			}
			if !found {
				res.OK = false
				res.Errors = append(res.Errors, fmt.Sprintf("[%s] 未找到 Docker 卷 %s", u.Name, u.SourcePath))
			}
		case "container_mounts":
			target := u.ContainerName
			if target == "" {
				target = u.ContainerID
			}
			ins, err := m.Docker.InspectContainer(ctx, target)
			if err != nil {
				res.OK = false
				res.Errors = append(res.Errors, fmt.Sprintf("[%s] 未找到容器 %s: %v", u.Name, target, err))
			} else {
				needHelper := 0
				directCount := 0
				for _, mp := range ins.Mounts {
					if skip, _ := shouldSkipContainerMount(ins, selfIns, mp, m.Cfg); skip {
						continue
					}
					if _, sErr := os.Stat(m.resolveAccessibleHostPath(ctx, mp.Source)); sErr != nil {
						needHelper++
					} else {
						directCount++
					}
				}
				if needHelper > 0 {
					res.Checks = append(res.Checks, fmt.Sprintf("[%s] 容器 %s 在线 (直接读取 %d 个, 通过 Docker Helper 只读代理读取 %d 个)", u.Name, target, directCount, needHelper))
				} else {
					res.Checks = append(res.Checks, fmt.Sprintf("[%s] 容器 %s 在线且可采集挂载 (%d 个) 均可直接读取", u.Name, target, directCount))
				}
			}
		case "db_mysql", "db_postgres", "db_redis", "db_mongo", "db_sqlite":
			target := u.ContainerName
			if target == "" {
				target = u.ContainerID
			}
			tool, err := m.Docker.CheckDBTools(ctx, docker.DBSpec{
				Type:      u.UnitType,
				Container: target,
				Path:      u.SourcePath,
			})
			if err != nil {
				res.OK = false
				res.Errors = append(res.Errors, fmt.Sprintf("[%s] 数据库导出工具检测失败 (%s): %v", u.Name, target, err))
			} else {
				dbPass, _ := crypto.DecryptString(m.Cfg.MasterKey, u.DBPassEnc)
				resolved, note := m.Docker.ResolveDBSpec(ctx, docker.DBSpec{
					Type:      u.UnitType,
					Container: target,
					DBName:    u.DBName,
					User:      u.DBUser,
					Password:  dbPass,
					Host:      u.DBHost,
					Port:      u.DBPort,
					Path:      u.SourcePath,
				})
				msg := fmt.Sprintf("[%s] 数据库工具就绪 (%s)", u.Name, tool)
				if resolved.User != "" {
					msg += fmt.Sprintf(", 凭据用户=%s", resolved.User)
				}
				if note != "" {
					msg += " (" + note + ")"
				}
				res.Checks = append(res.Checks, msg)
			}
		}
	}
	return res, nil
}

// RunProjectBackup executes a full orchestrated backup for a project.
func (m *Manager) RunProjectBackup(ctx context.Context, projectID uint, triggerType string) (*models.BackupRecord, error) {
	unlockProj := m.acquireProjectLock(projectID)
	if unlockProj == nil {
		return nil, fmt.Errorf("project %d already has a backup running", projectID)
	}
	defer unlockProj()

	m.acquireSemaphore()
	defer m.releaseSemaphore()

	var proj models.Project
	if err := m.DB.Preload("Storage").Preload("Units").First(&proj, projectID).Error; err != nil {
		return nil, err
	}
	sort.Slice(proj.Units, func(i, j int) bool { return proj.Units[i].SortOrder < proj.Units[j].SortOrder })

	settings := m.GetSettings()
	now := time.Now()
	rec := &models.BackupRecord{
		ProjectID:   proj.ID,
		ProjectName: proj.Name,
		ServerID:    settings.ServerID,
		StorageID:   proj.StorageID,
		TriggerType: triggerType,
		Status:      "running",
		StartedAt:   now,
	}
	if err := m.DB.Create(rec).Error; err != nil {
		return nil, err
	}

	taskKey := fmt.Sprintf("backup-%d", rec.ID)
	runCtx, cancel := context.WithCancel(ctx)
	m.RegisterTaskCancel(taskKey, cancel)
	defer func() {
		cancel()
		m.UnregisterTaskCancel(taskKey)
	}()
	ctx = runCtx

	var logLines []string
	logf := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		logLines = append(logLines, msg)
		m.Logs.Append(taskKey, msg)
	}

	finishWithErr := func(err error) (*models.BackupRecord, error) {
		logf("ERROR: %v", err)
		fin := time.Now()
		rec.Status = "failed"
		rec.FinishedAt = &fin
		rec.DurationMs = fin.Sub(rec.StartedAt).Milliseconds()
		rec.ErrorMessage = err.Error()
		rec.LogSummary = strings.Join(logLines, "\n")
		_ = m.DB.Save(rec).Error
		proj.LastStatus = "failed"
		proj.LastRunAt = &fin
		_ = m.DB.Model(&proj).Updates(map[string]any{"last_status": "failed", "last_run_at": fin}).Error
		m.sendProjectNotification(ctx, settings, &proj, rec)
		return rec, err
	}

	logf("开始备份项目 [%s] (来源节点: %s, 模式: %s)", proj.Name, settings.ServerID, proj.OrchestrationMode)

	// 1. Disk space guard
	if freeMB, err := freeDiskMB(m.Cfg.TempDir); err == nil && freeMB < settings.MinFreeDiskMB {
		return finishWithErr(fmt.Errorf("disk space too low in %s: %d MB < %d MB", m.Cfg.TempDir, freeMB, settings.MinFreeDiskMB))
	}

	if proj.Storage == nil {
		return finishWithErr(fmt.Errorf("no storage target configured"))
	}
	prov, err := storage.NewProvider(proj.Storage, m.Cfg.MasterKey)
	if err != nil {
		return finishWithErr(err)
	}

	// Prepare temp staging directory
	workDir, err := os.MkdirTemp(m.Cfg.TempDir, fmt.Sprintf("dv-p%d-*", proj.ID))
	if err != nil {
		return finishWithErr(err)
	}
	defer os.RemoveAll(workDir)

	// 2. Collect referenced containers for orchestration & snapshots
	containersToManage := collectManagedContainers(proj.Units)
	var snapshots []docker.ContainerSnapshot
	for _, mc := range containersToManage {
		if snap, err := m.Docker.CaptureSnapshot(ctx, mc.Name); err == nil {
			snapshots = append(snapshots, *snap)
		}
	}
	composeYAML := docker.GenerateComposeYAML(snapshots)

	// 3. Pre-hook
	if strings.TrimSpace(proj.PreHookCmd) != "" {
		logf("执行前置钩子 (Pre-Hook)...")
		if out, err := runShellCommand(ctx, proj.PreHookCmd); err != nil {
			return finishWithErr(fmt.Errorf("pre-hook failed: %w (%s)", err, out))
		}
	}

	// 4. Orchestration: stop or pause cooperating containers if configured
	var stoppedContainers []string
	var pausedContainers []string
	resumeContainers := func() {
		for i := len(stoppedContainers) - 1; i >= 0; i-- {
			name := stoppedContainers[i]
			logf("按逆序拉起容器: %s", name)
			if err := m.Docker.StartContainer(context.Background(), name); err != nil {
				logf("警告: 拉起容器 %s 失败: %v", name, err)
			}
		}
		stoppedContainers = nil
		for i := len(pausedContainers) - 1; i >= 0; i-- {
			name := pausedContainers[i]
			logf("解除暂停容器: %s", name)
			if err := m.Docker.UnpauseContainer(context.Background(), name); err != nil {
				logf("警告: 解除暂停容器 %s 失败: %v", name, err)
			}
		}
		pausedContainers = nil
	}
	defer resumeContainers()

	selfIns, _ := m.Docker.InspectSelf(ctx)

	switch proj.OrchestrationMode {
	case "cold_stop":
		for _, mc := range containersToManage {
			ins, err := m.Docker.InspectContainer(ctx, mc.Name)
			if err == nil && ins.State.Running {
				if selfIns != nil && ins.ID == selfIns.ID {
					logf("跳过停止 DockVault 自身容器 (%s)，以保证备份流程持续运行", mc.Name)
					continue
				}
				logf("冷备模式: 停止容器 %s (StopOrder=%d)...", mc.Name, mc.StopOrder)
				if err := m.Docker.StopContainer(ctx, mc.Name, 30); err != nil {
					return finishWithErr(fmt.Errorf("stop container %s: %w", mc.Name, err))
				}
				stoppedContainers = append(stoppedContainers, mc.Name)
			}
		}
	case "pause":
		for _, mc := range containersToManage {
			ins, err := m.Docker.InspectContainer(ctx, mc.Name)
			if err == nil && ins.State.Running && !ins.State.Paused {
				if selfIns != nil && ins.ID == selfIns.ID {
					logf("跳过暂停 DockVault 自身容器 (%s)，以保证备份流程持续运行", mc.Name)
					continue
				}
				logf("冻结模式: 暂停容器 %s...", mc.Name)
				if err := m.Docker.PauseContainer(ctx, mc.Name); err != nil {
					return finishWithErr(fmt.Errorf("pause container %s: %w", mc.Name, err))
				}
				pausedContainers = append(pausedContainers, mc.Name)
			}
		}
	}

	// 5. Stage DB dumps & build archive source specs
	var sources []archive.SourceSpec
	var manifestUnits []ManifestUnit
	hasDBUnits := false

	for idx, u := range proj.Units {
		slug := fmt.Sprintf("%02d_%s", idx+1, sanitizeSlug(u.Name))
		unitPrefix := "units/" + slug
		excludes := splitLines(u.ExcludePatterns)

		switch u.UnitType {
		case "host_path":
			resolved, err := m.resolveOrStageSource(ctx, workDir, slug, u.SourcePath, u.SourcePath, u.SourcePath, logf)
			if err != nil {
				return finishWithErr(fmt.Errorf("host_path %s: %w", u.Name, err))
			}
			sources = append(sources, archive.SourceSpec{
				Prefix:          unitPrefix,
				SourcePath:      resolved,
				ExcludePatterns: appendWorkDirExclude(workDir, resolved, excludes),
			})
			manifestUnits = append(manifestUnits, ManifestUnit{
				Name:          u.Name,
				UnitType:      u.UnitType,
				ArchivePrefix: unitPrefix,
				SourcePath:    u.SourcePath,
			})

		case "docker_volume":
			vols, err := m.Docker.ListVolumes(ctx)
			if err != nil {
				return finishWithErr(fmt.Errorf("list docker volumes: %w", err))
			}
			var mountpoint string
			for _, v := range vols {
				if v.Name == u.SourcePath {
					mountpoint = v.Mountpoint
					break
				}
			}
			if mountpoint == "" {
				return finishWithErr(fmt.Errorf("docker volume %s not found", u.SourcePath))
			}
			resolved, err := m.resolveOrStageSource(ctx, workDir, slug, mountpoint, u.SourcePath, u.SourcePath, logf)
			if err != nil {
				return finishWithErr(fmt.Errorf("docker_volume %s: %w", u.Name, err))
			}
			sources = append(sources, archive.SourceSpec{
				Prefix:          unitPrefix,
				SourcePath:      resolved,
				ExcludePatterns: appendWorkDirExclude(workDir, resolved, excludes),
			})
			manifestUnits = append(manifestUnits, ManifestUnit{
				Name:          u.Name,
				UnitType:      u.UnitType,
				ArchivePrefix: unitPrefix,
				SourcePath:    u.SourcePath,
			})

		case "container_mounts":
			target := u.ContainerName
			if target == "" {
				target = u.ContainerID
			}
			ins, err := m.Docker.InspectContainer(ctx, target)
			if err != nil {
				return finishWithErr(fmt.Errorf("inspect container %s: %w", target, err))
			}
			for mIdx, mp := range ins.Mounts {
				if skip, reason := shouldSkipContainerMount(ins, selfIns, mp, m.Cfg); skip {
					if reason != "" {
						logf("跳过挂载 %s (%s): %s", mp.Source, mp.Destination, reason)
					}
					continue
				}
				subPrefix := fmt.Sprintf("%s/mount_%02d", unitPrefix, mIdx+1)
				stageSlug := fmt.Sprintf("%s_m%02d", slug, mIdx+1)
				helperSource := mp.Source
				if mp.Type == "volume" && mp.Name != "" {
					helperSource = mp.Name
				}
				resolved, err := m.resolveOrStageSource(ctx, workDir, stageSlug, mp.Source, helperSource, mp.Source, logf)
				if err != nil {
					return finishWithErr(fmt.Errorf("container %s mount %s: %w", target, mp.Source, err))
				}
				sources = append(sources, archive.SourceSpec{
					Prefix:          subPrefix,
					SourcePath:      resolved,
					ExcludePatterns: appendWorkDirExclude(workDir, resolved, excludes),
				})
				manifestUnits = append(manifestUnits, ManifestUnit{
					Name:          fmt.Sprintf("%s (%s)", u.Name, mp.Destination),
					UnitType:      u.UnitType,
					ArchivePrefix: subPrefix,
					SourcePath:    mp.Source,
					ContainerName: strings.TrimPrefix(ins.Name, "/"),
					MountedDests:  []string{mp.Destination},
				})
			}

		case "db_mysql", "db_postgres", "db_redis", "db_mongo", "db_sqlite":
			hasDBUnits = true
			target := u.ContainerName
			if target == "" {
				target = u.ContainerID
			}
			dbPass, _ := crypto.DecryptString(m.Cfg.MasterKey, u.DBPassEnc)
			ext := ".sql"
			switch u.UnitType {
			case "db_redis":
				ext = ".rdb"
			case "db_mongo":
				ext = ".archive"
			case "db_sqlite":
				ext = ".sqlite"
			}
			dumpName := slug + ext
			dumpDir := filepath.Join(workDir, "db_stage", slug)
			_ = os.MkdirAll(dumpDir, 0o755)
			dumpPath := filepath.Join(dumpDir, dumpName)

			logf("执行数据库热备 [%s] (%s -> %s)...", u.Name, u.UnitType, target)
			dbSpec, credNote := m.Docker.ResolveDBSpec(ctx, docker.DBSpec{
				Type:      u.UnitType,
				Container: target,
				DBName:    u.DBName,
				User:      u.DBUser,
				Password:  dbPass,
				Host:      u.DBHost,
				Port:      u.DBPort,
				Path:      u.SourcePath,
				ExtraArgs: u.DBExtraArgs,
			})
			if credNote != "" {
				logf("数据库 [%s] %s", u.Name, credNote)
			}
			bytesDumped, err := m.Docker.DumpDatabase(ctx, dbSpec, dumpPath)
			if err != nil {
				return finishWithErr(fmt.Errorf("db dump %s: %w", u.Name, err))
			}
			logf("数据库 [%s] 导出完成 (%s)", u.Name, formatBytes(bytesDumped))
			sources = append(sources, archive.SourceSpec{
				Prefix:     unitPrefix,
				SourcePath: dumpPath,
			})
			manifestUnits = append(manifestUnits, ManifestUnit{
				Name:          u.Name,
				UnitType:      u.UnitType,
				ArchivePrefix: unitPrefix,
				ContainerName: target,
				DBName:        u.DBName,
				DBUser:        dbSpec.User,
				DumpFilename:  dumpName,
			})
		}
	}

	// 6. Change detection (skip if unchanged)
	if proj.SkipIfUnchanged && !hasDBUnits && proj.LastFingerprint != "" {
		if fp, err := archive.ComputeFingerprint(sources); err == nil && fp == proj.LastFingerprint {
			resumeContainers()
			fin := time.Now()
			rec.Status = "skipped"
			rec.FinishedAt = &fin
			rec.DurationMs = fin.Sub(rec.StartedAt).Milliseconds()
			rec.Fingerprint = fp
			logf("检测到文件内容与上次备份完全一致，已按策略跳过本次打包上传")
			rec.LogSummary = strings.Join(logLines, "\n")
			_ = m.DB.Save(rec).Error
			_ = m.DB.Model(&proj).Updates(map[string]any{"last_status": "skipped", "last_run_at": fin}).Error
			return rec, nil
		}
	}

	// 7. Pack & compress archive
	comp := strings.ToLower(proj.Compression)
	ext := ".tar.zst"
	if comp == "gzip" {
		ext = ".tar.gz"
	} else {
		comp = "zstd"
	}

	tsName := now.Format("20060102_150405")
	rawArchiveName := fmt.Sprintf("%s_%s%s", sanitizeSlug(proj.Name), tsName, ext)
	rawArchivePath := filepath.Join(workDir, rawArchiveName)

	extraFiles := map[string][]byte{}
	if composeYAML != "" {
		extraFiles["_meta/compose-reference.yaml"] = []byte(composeYAML)
	}

	logf("正在打包并压缩 (%s)...", comp)
	packRes, err := archive.PackArchive(rawArchivePath, comp, sources, extraFiles)
	if err != nil {
		return finishWithErr(fmt.Errorf("pack archive: %w", err))
	}

	// Resume containers immediately after local archive is ready (minimize downtime!)
	resumeContainers()

	// Post-hook
	if strings.TrimSpace(proj.PostHookCmd) != "" {
		logf("执行后置钩子 (Post-Hook)...")
		if out, err := runShellCommand(ctx, proj.PostHookCmd); err != nil {
			logf("警告: 后置钩子返回错误: %v (%s)", err, out)
		}
	}

	finalArchivePath := rawArchivePath
	finalArchiveName := rawArchiveName
	if proj.EncryptionEnabled {
		pass, decErr := crypto.DecryptString(m.Cfg.MasterKey, proj.EncryptionPassEnc)
		if decErr != nil || pass == "" {
			return finishWithErr(fmt.Errorf("archive encryption enabled but passphrase missing"))
		}
		encPath := rawArchivePath + ".enc"
		logf("正在使用 AES-256-GCM 加密归档...")
		if err := crypto.EncryptFile(rawArchivePath, encPath, pass); err != nil {
			return finishWithErr(fmt.Errorf("encrypt archive: %w", err))
		}
		finalArchivePath = encPath
		finalArchiveName = rawArchiveName + ".enc"
	}

	shaHex, finalSize, err := crypto.SHA256File(finalArchivePath)
	if err != nil {
		return finishWithErr(err)
	}

	ratio := 0.0
	if packRes.OriginalSize > 0 {
		ratio = float64(finalSize) / float64(packRes.OriginalSize)
	}
	logf("打包完成: 原始 %s -> 归档 %s (压缩比 %.1f%%, SHA256: %s...)",
		formatBytes(packRes.OriginalSize), formatBytes(finalSize), ratio*100, shaHex[:12])

	// 8. Build & write manifest
	manifest := Manifest{
		Version:            "1.0",
		ServerID:           settings.ServerID,
		ProjectName:        proj.Name,
		Compression:        comp,
		Encrypted:          proj.EncryptionEnabled,
		OrchestrationMode:  proj.OrchestrationMode,
		SHA256:             shaHex,
		OriginalSize:       packRes.OriginalSize,
		ArchiveSize:        finalSize,
		CreatedAt:          now,
		Units:              manifestUnits,
		ContainerSnapshots: snapshots,
		ComposeYAML:        composeYAML,
		Index:              packRes.Index,
	}
	manifestBytes, _ := json.MarshalIndent(manifest, "", "  ")

	// 9. Upload archive + manifest to remote storage
	remoteDir := path.Join(prov.BasePath(), settings.ServerID, sanitizeSlug(proj.Name), now.Format("2006-01"))
	remoteArchivePath := path.Join(remoteDir, finalArchiveName)
	remoteManifestPath := path.Join(remoteDir, finalArchiveName+".manifest.json")

	rateLimit := proj.UploadRateLimitKB
	if rateLimit <= 0 {
		rateLimit = settings.UploadRateLimitKB
	}

	logf("开始上传到存储目标 [%s] -> %s", proj.Storage.Name, remoteArchivePath)
	var lastPct int64 = -1
	var lastWritten int64
	uploadStart := time.Now()
	lastLogAt := uploadStart
	err = prov.UploadFile(ctx, finalArchivePath, remoteArchivePath, storage.UploadOptions{
		RateLimitKB: rateLimit,
		MaxRetries:  settings.UploadRetries,
		OnProgress: func(written, total int64) {
			if total <= 0 {
				return
			}
			pct := written * 100 / total
			elapsed := time.Since(uploadStart).Seconds()
			speedStr := ""
			if elapsed >= 0.5 && written > 0 {
				bps := float64(written) / elapsed
				speedStr = fmt.Sprintf(", 速度 %s/s", formatBytes(int64(bps)))
				if written < total && bps > 1 {
					etaSec := int64(float64(total-written) / bps)
					speedStr += fmt.Sprintf(", 预计剩余 %s", formatETA(etaSec))
				}
			}
			if pct == 100 && lastPct != 100 {
				lastPct = pct
				lastWritten = written
				lastLogAt = time.Now()
				logf("上传进度: 100%% (%s / %s%s)，已发送至存储网关，等待远端写入确认...", formatBytes(written), formatBytes(total), speedStr)
			} else if (pct != lastPct && pct/10 != lastPct/10) || (written > lastWritten && time.Since(lastLogAt) >= 8*time.Second) {
				lastPct = pct
				lastWritten = written
				lastLogAt = time.Now()
				logf("上传进度: %d%% (%s / %s%s)", pct, formatBytes(written), formatBytes(total), speedStr)
			}
		},
		OnRetry: func(attempt int, wait time.Duration, err error) {
			lastPct = -1
			lastWritten = 0
			uploadStart = time.Now().Add(wait)
			lastLogAt = uploadStart
			logf("第 %d 次上传失败 (%v)，%s 后自动重试...", attempt, err, wait.Round(time.Second))
		},
	})
	if err != nil {
		return finishWithErr(fmt.Errorf("upload archive: %w", err))
	}
	if err := prov.WriteBytes(ctx, remoteManifestPath, manifestBytes); err != nil {
		return finishWithErr(fmt.Errorf("upload manifest: %w", err))
	}
	logf("上传完成!")

	// 10. Local hot cache retention (optional)
	localCachePath := ""
	if proj.LocalKeepCount > 0 {
		cacheDir := filepath.Join(m.Cfg.DataDir, "local_cache", sanitizeSlug(proj.Name))
		if err := os.MkdirAll(cacheDir, 0o755); err == nil {
			dst := filepath.Join(cacheDir, finalArchiveName)
			if copyErr := copyFile(finalArchivePath, dst); copyErr == nil {
				_ = os.WriteFile(dst+".manifest.json", manifestBytes, 0o644)
				localCachePath = dst
				logf("已保存本地热备缓存: %s", dst)
				m.pruneLocalCache(cacheDir, proj.LocalKeepCount, logf)
			}
		}
	}

	// Mark success before remote retention pruning
	fin := time.Now()
	rec.Status = "success"
	rec.FinishedAt = &fin
	rec.DurationMs = fin.Sub(rec.StartedAt).Milliseconds()
	rec.OriginalSize = packRes.OriginalSize
	rec.ArchiveSize = finalSize
	rec.CompressionRatio = ratio
	rec.RemotePath = remoteArchivePath
	rec.ManifestPath = remoteManifestPath
	rec.LocalPath = localCachePath
	rec.SHA256 = shaHex
	rec.Encrypted = proj.EncryptionEnabled
	rec.Fingerprint = packRes.Fingerprint
	if err := m.DB.Save(rec).Error; err != nil {
		return finishWithErr(err)
	}

	// 11. Count-based retention pruning on remote storage (strictly scoped to server_id + project_id)
	if proj.RetentionCount > 0 {
		m.pruneRemoteBackups(ctx, prov, settings.ServerID, proj.ID, proj.RetentionCount, logf)
	}

	rec.LogSummary = strings.Join(logLines, "\n")
	_ = m.DB.Model(rec).Update("log_summary", rec.LogSummary).Error
	_ = m.DB.Model(&proj).Updates(map[string]any{
		"last_status":      "success",
		"last_run_at":      fin,
		"last_fingerprint": packRes.Fingerprint,
	}).Error

	logf("项目 [%s] 备份全流程成功完成，耗时 %dms", proj.Name, rec.DurationMs)
	m.sendProjectNotification(ctx, settings, &proj, rec)
	return rec, nil
}

// RunSelfBackup snapshots DockVault's own SQLite database & master key to OpenList/{server_id}/_self/.
func (m *Manager) RunSelfBackup(ctx context.Context, triggerType string) (*models.BackupRecord, error) {
	settings := m.GetSettings()
	if settings.SelfBackupStorageID == 0 {
		return nil, fmt.Errorf("self-backup storage target not configured")
	}
	var st models.StorageTarget
	if err := m.DB.First(&st, settings.SelfBackupStorageID).Error; err != nil {
		return nil, err
	}
	prov, err := storage.NewProvider(&st, m.Cfg.MasterKey)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	rec := &models.BackupRecord{
		ProjectID:   0,
		ProjectName: "_self",
		ServerID:    settings.ServerID,
		StorageID:   st.ID,
		TriggerType: triggerType,
		Status:      "running",
		StartedAt:   now,
	}
	_ = m.DB.Create(rec).Error

	workDir, err := os.MkdirTemp(m.Cfg.TempDir, "dv-self-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	stageDir := filepath.Join(workDir, "self")
	_ = os.MkdirAll(stageDir, 0o755)
	finishSelfErr := func(err error) (*models.BackupRecord, error) {
		fin := time.Now()
		rec.Status = "failed"
		rec.FinishedAt = &fin
		rec.DurationMs = fin.Sub(now).Milliseconds()
		rec.ErrorMessage = err.Error()
		_ = m.DB.Save(rec).Error
		_ = notify.Send(context.Background(), settings.Notify, notify.Event{
			Title:    "系统自身灾备失败",
			Message:  "错误: " + err.Error(),
			Status:   "failed",
			Project:  "_self",
			ServerID: settings.ServerID,
		})
		return rec, err
	}

	if err := db.HotBackupSQLite(m.DB, filepath.Join(stageDir, "backup.db")); err != nil {
		return finishSelfErr(err)
	}
	masterKeyFile := filepath.Join(m.Cfg.DataDir, ".master.key")
	if _, err := os.Stat(masterKeyFile); err == nil {
		_ = copyFile(masterKeyFile, filepath.Join(stageDir, ".master.key"))
	}

	archiveName := fmt.Sprintf("self_%s_%s.tar.zst", settings.ServerID, now.Format("20060102_150405"))
	archivePath := filepath.Join(workDir, archiveName)
	packRes, err := archive.PackArchive(archivePath, "zstd", []archive.SourceSpec{
		{Prefix: "self", SourcePath: stageDir},
	}, nil)
	if err != nil {
		return finishSelfErr(err)
	}

	shaHex, size, _ := crypto.SHA256File(archivePath)
	remotePath := path.Join(prov.BasePath(), settings.ServerID, "_self", archiveName)
	if err := prov.UploadFile(ctx, archivePath, remotePath, storage.UploadOptions{
		RateLimitKB: settings.UploadRateLimitKB,
		MaxRetries:  settings.UploadRetries,
	}); err != nil {
		return finishSelfErr(err)
	}

	fin := time.Now()
	rec.Status = "success"
	rec.FinishedAt = &fin
	rec.DurationMs = fin.Sub(now).Milliseconds()
	rec.OriginalSize = packRes.OriginalSize
	rec.ArchiveSize = size
	rec.RemotePath = remotePath
	rec.SHA256 = shaHex
	if settings.SelfBackupKeep > 0 {
		m.pruneRemoteBackups(ctx, prov, settings.ServerID, 0, settings.SelfBackupKeep, func(string, ...any) {})
	}
	_ = m.DB.Save(rec).Error
	if triggerType == "manual" {
		_ = notify.Send(context.Background(), settings.Notify, notify.Event{
			Title:    "系统自身灾备成功",
			Message:  fmt.Sprintf("归档大小: %s | 耗时: %dms", formatBytes(size), rec.DurationMs),
			Status:   "success",
			Project:  "_self",
			ServerID: settings.ServerID,
		})
	}
	return rec, nil
}

func (m *Manager) pruneRemoteBackups(ctx context.Context, prov storage.Provider, serverID string, projectID uint, keep int, logf func(string, ...any)) {
	var records []models.BackupRecord
	m.DB.Where("server_id = ? AND project_id = ? AND status = ? AND pruned = ? AND remote_path != ''",
		serverID, projectID, "success", false).
		Order("started_at DESC").Find(&records)

	if len(records) <= keep {
		return
	}
	toDelete := records[keep:]
	logf("执行数量轮替保留策略: 保留最新 %d 份，清理 %d 份旧备份...", keep, len(toDelete))
	for _, old := range toDelete {
		if err := prov.Delete(ctx, old.RemotePath); err != nil {
			logf("警告: 删除旧远程归档 %s 失败: %v", old.RemotePath, err)
			continue
		}
		if old.ManifestPath != "" {
			_ = prov.Delete(ctx, old.ManifestPath)
		}
		_ = m.DB.Model(&old).Update("pruned", true).Error
		logf("已清理旧备份: %s", old.RemotePath)
	}
}

func (m *Manager) pruneLocalCache(cacheDir string, keep int, logf func(string, ...any)) {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}
	var archives []os.FileInfo
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".manifest.json") {
			continue
		}
		if fi, err := e.Info(); err == nil {
			archives = append(archives, fi)
		}
	}
	sort.Slice(archives, func(i, j int) bool {
		return archives[i].ModTime().After(archives[j].ModTime())
	})
	if len(archives) <= keep {
		return
	}
	for _, old := range archives[keep:] {
		p := filepath.Join(cacheDir, old.Name())
		_ = os.Remove(p)
		_ = os.Remove(p + ".manifest.json")
		logf("已清理本地旧热缓存: %s", old.Name())
	}
}

func (m *Manager) sendProjectNotification(ctx context.Context, settings GlobalSettings, proj *models.Project, rec *models.BackupRecord) {
	switch proj.NotifyPolicy {
	case "none":
		return
	case "fail_only", "inherit", "":
		if rec.Status != "failed" {
			return
		}
	case "always":
		if rec.Status == "skipped" {
			return
		}
	}
	title := fmt.Sprintf("备份%s: %s", map[string]string{"success": "成功", "failed": "失败"}[rec.Status], proj.Name)
	msg := fmt.Sprintf("耗时: %dms | 归档大小: %s", rec.DurationMs, formatBytes(rec.ArchiveSize))
	if rec.ErrorMessage != "" {
		msg += "\n错误: " + rec.ErrorMessage
	}
	_ = notify.Send(ctx, settings.Notify, notify.Event{
		Title:    title,
		Message:  msg,
		Status:   rec.Status,
		Project:  proj.Name,
		ServerID: settings.ServerID,
	})
}

// resolveAccessibleHostPath maps a host path if DockVault is running inside Docker with /host mount
// or direct self bind mounts (e.g. /root/dockvault/data -> /app/data), otherwise falls back to the raw path.
func (m *Manager) resolveAccessibleHostPath(ctx context.Context, p string) string {
	if _, err := os.Stat(p); err == nil {
		return p
	}
	candidate := filepath.Join("/host", p)
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	if m.Docker != nil {
		if mapped, ok := m.Docker.ResolveContainerPathForHostPath(ctx, p); ok {
			if _, err := os.Stat(mapped); err == nil {
				return mapped
			}
		}
	}
	return p
}

// resolveOrStageSource returns a directly readable path inside DockVault when available,
// or automatically stages an unmapped host bind/volume via a transient Alpine helper container.
func (m *Manager) resolveOrStageSource(ctx context.Context, workDir, stageSlug, directPath, helperSource, displayPath string, logf func(string, ...any)) (string, error) {
	resolved := m.resolveAccessibleHostPath(ctx, directPath)
	if _, err := os.Stat(resolved); err == nil {
		return resolved, nil
	}
	logf("路径 %s 未直接映射进 DockVault，自动通过临时 Helper 容器只读代理采集...", displayPath)
	stageDir := filepath.Join(workDir, "helper_stage", stageSlug)
	return m.Docker.StageHostPathViaHelper(ctx, m.Cfg.HelperImage, helperSource, stageDir)
}

func shouldSkipContainerMount(targetIns, selfIns *docker.ContainerInspect, mp docker.MountPoint, cfg *config.Config) (bool, string) {
	if mp.Type == "tmpfs" || mp.Source == "" {
		return true, ""
	}
	dst := filepath.ToSlash(filepath.Clean(mp.Destination))
	src := filepath.ToSlash(filepath.Clean(mp.Source))
	if dst == "/var/run/docker.sock" || src == "/var/run/docker.sock" || strings.HasSuffix(src, ".sock") || strings.HasSuffix(dst, ".sock") {
		return true, "Docker/Unix Socket 挂载"
	}
	if fi, err := os.Stat(mp.Source); err == nil && fi.Mode()&os.ModeSocket != 0 {
		return true, "Socket 文件"
	}
	if selfIns != nil && targetIns != nil && targetIns.ID == selfIns.ID {
		tempDir := ""
		if cfg != nil && cfg.TempDir != "" {
			tempDir = filepath.ToSlash(filepath.Clean(cfg.TempDir))
		}
		if tempDir != "" && dst == tempDir {
			return true, "DockVault 自身临时工作目录"
		}
		if dst == "/host" || strings.HasPrefix(dst, "/host/") || dst == "/var/lib/docker/volumes" {
			return true, "DockVault 宿主机只读发现目录"
		}
	}
	return false, ""
}

func appendWorkDirExclude(workDir, resolvedSource string, excludes []string) []string {
	cleanWork := filepath.Clean(workDir)
	cleanSrc := filepath.Clean(resolvedSource)
	rel, err := filepath.Rel(cleanSrc, cleanWork)
	if err != nil {
		return excludes
	}
	relSlash := filepath.ToSlash(rel)
	if relSlash == "." || strings.HasPrefix(relSlash, "..") {
		return excludes
	}
	out := make([]string, len(excludes), len(excludes)+1)
	copy(out, excludes)
	out = append(out, strings.TrimSuffix(relSlash, "/")+"/")
	return out
}

type managedContainer struct {
	Name      string
	StopOrder int
}

func collectManagedContainers(units []models.ProjectUnit) []managedContainer {
	byName := map[string]int{}
	for _, u := range units {
		name := u.ContainerName
		if name == "" {
			name = u.ContainerID
		}
		if name == "" {
			continue
		}
		if cur, ok := byName[name]; !ok || u.StopOrder < cur {
			byName[name] = u.StopOrder
		}
	}
	out := make([]managedContainer, 0, len(byName))
	for name, order := range byName {
		out = append(out, managedContainer{Name: name, StopOrder: order})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StopOrder != out[j].StopOrder {
			return out[i].StopOrder < out[j].StopOrder
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func splitLines(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func runShellCommand(ctx context.Context, cmdStr string) (string, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "powershell", "-Command", cmdStr)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", cmdStr)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

func formatETA(sec int64) string {
	if sec < 60 {
		return fmt.Sprintf("~%ds", sec)
	}
	if sec < 3600 {
		return fmt.Sprintf("~%dm%ds", sec/60, sec%60)
	}
	return fmt.Sprintf("~%dh%dm", sec/3600, (sec%3600)/60)
}
