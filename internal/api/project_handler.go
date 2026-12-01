package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"dockvault/internal/crypto"
	"dockvault/internal/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type projectUnitDTO struct {
	ID              uint   `json:"id"`
	SortOrder       int    `json:"sort_order"`
	Name            string `json:"name" binding:"required"`
	UnitType        string `json:"unit_type" binding:"required"`
	SourcePath      string `json:"source_path"`
	ContainerID     string `json:"container_id"`
	ContainerName   string `json:"container_name"`
	ExcludePatterns string `json:"exclude_patterns"`
	DBName          string `json:"db_name"`
	DBUser          string `json:"db_user"`
	DBPass          string `json:"db_pass,omitempty"`
	HasDBPass       bool   `json:"has_db_pass"`
	DBHost          string `json:"db_host"`
	DBPort          int    `json:"db_port"`
	DBExtraArgs     string `json:"db_extra_args"`
	StopOrder       int    `json:"stop_order"`
}

type projectDTO struct {
	ID                uint             `json:"id"`
	Name              string           `json:"name" binding:"required"`
	Description       string           `json:"description"`
	Enabled           bool             `json:"enabled"`
	CronExpr          string           `json:"cron_expr" binding:"required"`
	StorageID         uint             `json:"storage_id" binding:"required"`
	StorageName       string           `json:"storage_name,omitempty"`
	Compression       string           `json:"compression"`
	EncryptionEnabled bool             `json:"encryption_enabled"`
	EncryptionPass    string           `json:"encryption_pass,omitempty"`
	HasEncryptionPass bool             `json:"has_encryption_pass"`
	OrchestrationMode string           `json:"orchestration_mode"`
	RetentionCount    int              `json:"retention_count"`
	LocalKeepCount    int              `json:"local_keep_count"`
	SkipIfUnchanged   bool             `json:"skip_if_unchanged"`
	UploadRateLimitKB int              `json:"upload_rate_limit_kb"`
	PreHookCmd        string           `json:"pre_hook_cmd"`
	PostHookCmd       string           `json:"post_hook_cmd"`
	NotifyPolicy      string           `json:"notify_policy"`
	LastStatus        string           `json:"last_status"`
	LastRunAt         *time.Time       `json:"last_run_at"`
	NextRunAt         *time.Time       `json:"next_run_at"`
	Units             []projectUnitDTO `json:"units"`
}

func toProjectDTO(p models.Project) projectDTO {
	units := make([]projectUnitDTO, 0, len(p.Units))
	for _, u := range p.Units {
		units = append(units, projectUnitDTO{
			ID:              u.ID,
			SortOrder:       u.SortOrder,
			Name:            u.Name,
			UnitType:        u.UnitType,
			SourcePath:      u.SourcePath,
			ContainerID:     u.ContainerID,
			ContainerName:   u.ContainerName,
			ExcludePatterns: u.ExcludePatterns,
			DBName:          u.DBName,
			DBUser:          u.DBUser,
			HasDBPass:       u.DBPassEnc != "",
			DBHost:          u.DBHost,
			DBPort:          u.DBPort,
			DBExtraArgs:     u.DBExtraArgs,
			StopOrder:       u.StopOrder,
		})
	}
	stName := ""
	if p.Storage != nil {
		stName = p.Storage.Name
	}
	return projectDTO{
		ID:                p.ID,
		Name:              p.Name,
		Description:       p.Description,
		Enabled:           p.Enabled,
		CronExpr:          p.CronExpr,
		StorageID:         p.StorageID,
		StorageName:       stName,
		Compression:       p.Compression,
		EncryptionEnabled: p.EncryptionEnabled,
		HasEncryptionPass: p.EncryptionPassEnc != "",
		OrchestrationMode: p.OrchestrationMode,
		RetentionCount:    p.RetentionCount,
		LocalKeepCount:    p.LocalKeepCount,
		SkipIfUnchanged:   p.SkipIfUnchanged,
		UploadRateLimitKB: p.UploadRateLimitKB,
		PreHookCmd:        p.PreHookCmd,
		PostHookCmd:       p.PostHookCmd,
		NotifyPolicy:      p.NotifyPolicy,
		LastStatus:        p.LastStatus,
		LastRunAt:         p.LastRunAt,
		NextRunAt:         p.NextRunAt,
		Units:             units,
	}
}

func (s *Server) ListProjects(c *gin.Context) {
	var projects []models.Project
	s.Mgr.DB.Preload("Storage").Preload("Units", func(tx *gorm.DB) *gorm.DB {
		return tx.Order("sort_order ASC")
	}).Order("id ASC").Find(&projects)
	out := make([]projectDTO, 0, len(projects))
	for _, p := range projects {
		out = append(out, toProjectDTO(p))
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) GetProject(c *gin.Context) {
	var p models.Project
	if err := s.Mgr.DB.Preload("Storage").Preload("Units", func(tx *gorm.DB) *gorm.DB {
		return tx.Order("sort_order ASC")
	}).First(&p, c.Param("id")).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "project not found"})
		return
	}
	c.JSON(http.StatusOK, toProjectDTO(p))
}

func (s *Server) CreateProject(c *gin.Context) {
	var req projectDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	encPass := ""
	if req.EncryptionEnabled && req.EncryptionPass != "" {
		encPass, _ = crypto.EncryptString(s.Mgr.Cfg.MasterKey, req.EncryptionPass)
	}
	if req.Compression == "" {
		req.Compression = "zstd"
	}
	if req.OrchestrationMode == "" {
		req.OrchestrationMode = "hot"
	}
	if req.NotifyPolicy == "" {
		req.NotifyPolicy = "fail_only"
	}
	proj := models.Project{
		Name:              req.Name,
		Description:       req.Description,
		Enabled:           req.Enabled,
		CronExpr:          req.CronExpr,
		StorageID:         req.StorageID,
		Compression:       req.Compression,
		EncryptionEnabled: req.EncryptionEnabled,
		EncryptionPassEnc: encPass,
		OrchestrationMode: req.OrchestrationMode,
		RetentionCount:    req.RetentionCount,
		LocalKeepCount:    req.LocalKeepCount,
		SkipIfUnchanged:   req.SkipIfUnchanged,
		UploadRateLimitKB: req.UploadRateLimitKB,
		PreHookCmd:        req.PreHookCmd,
		PostHookCmd:       req.PostHookCmd,
		NotifyPolicy:      req.NotifyPolicy,
	}
	for i, u := range req.Units {
		dbEnc := ""
		if u.DBPass != "" {
			dbEnc, _ = crypto.EncryptString(s.Mgr.Cfg.MasterKey, u.DBPass)
		}
		order := u.SortOrder
		if order == 0 {
			order = i + 1
		}
		proj.Units = append(proj.Units, models.ProjectUnit{
			SortOrder:       order,
			Name:            u.Name,
			UnitType:        u.UnitType,
			SourcePath:      u.SourcePath,
			ContainerID:     u.ContainerID,
			ContainerName:   u.ContainerName,
			ExcludePatterns: u.ExcludePatterns,
			DBName:          u.DBName,
			DBUser:          u.DBUser,
			DBPassEnc:       dbEnc,
			DBHost:          u.DBHost,
			DBPort:          u.DBPort,
			DBExtraArgs:     u.DBExtraArgs,
			StopOrder:       u.StopOrder,
		})
	}
	if err := s.Mgr.DB.Create(&proj).Error; err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	s.Mgr.Scheduler.Reload()
	s.recordAudit(c, "create_project", proj.Name, fmt.Sprintf("units=%d", len(proj.Units)))
	s.Mgr.DB.Preload("Storage").Preload("Units").First(&proj, proj.ID)
	c.JSON(http.StatusOK, toProjectDTO(proj))
}

func (s *Server) UpdateProject(c *gin.Context) {
	var proj models.Project
	if err := s.Mgr.DB.Preload("Units").First(&proj, c.Param("id")).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "project not found"})
		return
	}
	var req projectDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	existingUnitPass := map[uint]string{}
	for _, eu := range proj.Units {
		existingUnitPass[eu.ID] = eu.DBPassEnc
	}

	proj.Name = req.Name
	proj.Description = req.Description
	proj.Enabled = req.Enabled
	proj.CronExpr = req.CronExpr
	proj.StorageID = req.StorageID
	if req.Compression != "" {
		proj.Compression = req.Compression
	}
	proj.EncryptionEnabled = req.EncryptionEnabled
	if req.EncryptionEnabled && req.EncryptionPass != "" {
		proj.EncryptionPassEnc, _ = crypto.EncryptString(s.Mgr.Cfg.MasterKey, req.EncryptionPass)
	} else if !req.EncryptionEnabled {
		proj.EncryptionPassEnc = ""
	}
	if req.OrchestrationMode != "" {
		proj.OrchestrationMode = req.OrchestrationMode
	}
	proj.RetentionCount = req.RetentionCount
	proj.LocalKeepCount = req.LocalKeepCount
	proj.SkipIfUnchanged = req.SkipIfUnchanged
	proj.UploadRateLimitKB = req.UploadRateLimitKB
	proj.PreHookCmd = req.PreHookCmd
	proj.PostHookCmd = req.PostHookCmd
	if req.NotifyPolicy != "" {
		proj.NotifyPolicy = req.NotifyPolicy
	}

	err := s.Mgr.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(&proj).Error; err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", proj.ID).Delete(&models.ProjectUnit{}).Error; err != nil {
			return err
		}
		for i, u := range req.Units {
			dbEnc := existingUnitPass[u.ID]
			if u.DBPass != "" {
				dbEnc, _ = crypto.EncryptString(s.Mgr.Cfg.MasterKey, u.DBPass)
			}
			order := u.SortOrder
			if order == 0 {
				order = i + 1
			}
			unit := models.ProjectUnit{
				ProjectID:       proj.ID,
				SortOrder:       order,
				Name:            u.Name,
				UnitType:        u.UnitType,
				SourcePath:      u.SourcePath,
				ContainerID:     u.ContainerID,
				ContainerName:   u.ContainerName,
				ExcludePatterns: u.ExcludePatterns,
				DBName:          u.DBName,
				DBUser:          u.DBUser,
				DBPassEnc:       dbEnc,
				DBHost:          u.DBHost,
				DBPort:          u.DBPort,
				DBExtraArgs:     u.DBExtraArgs,
				StopOrder:       u.StopOrder,
			}
			if err := tx.Create(&unit).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	s.Mgr.Scheduler.Reload()
	s.recordAudit(c, "update_project", proj.Name, fmt.Sprintf("units=%d", len(req.Units)))
	s.Mgr.DB.Preload("Storage").Preload("Units", func(tx *gorm.DB) *gorm.DB {
		return tx.Order("sort_order ASC")
	}).First(&proj, proj.ID)
	c.JSON(http.StatusOK, toProjectDTO(proj))
}

func (s *Server) DeleteProject(c *gin.Context) {
	_ = s.Mgr.DB.Delete(&models.Project{}, c.Param("id")).Error
	s.Mgr.Scheduler.Reload()
	s.recordAudit(c, "delete_project", c.Param("id"), "deleted")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) RunProject(c *gin.Context) {
	pid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid project id"})
		return
	}
	var proj models.Project
	if err := s.Mgr.DB.First(&proj, pid).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "project not found"})
		return
	}
	s.recordAudit(c, "run_backup", proj.Name, "manual trigger")

	go func() {
		_, _ = s.Mgr.RunProjectBackup(context.Background(), uint(pid), "manual")
	}()

	// Wait briefly so caller can grab newly created record_id/task_key if desired
	time.Sleep(150 * time.Millisecond)
	var latest models.BackupRecord
	s.Mgr.DB.Where("project_id = ?", pid).Order("id DESC").First(&latest)
	c.JSON(http.StatusAccepted, gin.H{
		"ok":        true,
		"record_id": latest.ID,
		"task_key":  fmt.Sprintf("backup-%d", latest.ID),
	})
}

func (s *Server) PreflightProject(c *gin.Context) {
	pid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid project id"})
		return
	}
	res, err := s.Mgr.PreflightProject(c.Request.Context(), uint(pid))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

func (s *Server) ListProjectRecords(c *gin.Context) {
	var list []models.BackupRecord
	s.Mgr.DB.Where("project_id = ?", c.Param("id")).Order("started_at DESC").Limit(100).Find(&list)
	c.JSON(http.StatusOK, list)
}

func (s *Server) ListAllRecords(c *gin.Context) {
	var list []models.BackupRecord
	q := s.Mgr.DB.Order("started_at DESC").Limit(200)
	if pid := c.Query("project_id"); pid != "" {
		q = q.Where("project_id = ?", pid)
	}
	q.Find(&list)
	c.JSON(http.StatusOK, list)
}

func (s *Server) VerifyRecord(c *gin.Context) {
	rid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid record id"})
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	_ = c.ShouldBindJSON(&req)
	count, totalBytes, err := s.Mgr.VerifyBackup(c.Request.Context(), uint(rid), req.Passphrase)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": err.Error()})
		return
	}
	s.recordAudit(c, "verify_backup", c.Param("id"), fmt.Sprintf("entries=%d bytes=%d", count, totalBytes))
	c.JSON(http.StatusOK, gin.H{"ok": true, "entry_count": count, "total_bytes": totalBytes})
}

func (s *Server) DownloadRecord(c *gin.Context) {
	rid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid record id"})
		return
	}
	localPath, filename, cleanup, err := s.Mgr.PrepareRecordDownload(c.Request.Context(), uint(rid))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	defer cleanup()
	s.recordAudit(c, "download_record", filename, fmt.Sprintf("record_id=%d", rid))
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	c.File(localPath)
}

func (s *Server) DeleteRecord(c *gin.Context) {
	rid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid record id"})
		return
	}
	deleteRemote := c.Query("delete_remote") == "1" || c.Query("delete_remote") == "true"
	if err := s.Mgr.DeleteBackupRecord(c.Request.Context(), uint(rid), deleteRemote); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	s.recordAudit(c, "delete_record", c.Param("id"), fmt.Sprintf("delete_remote=%v", deleteRemote))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) CancelTask(c *gin.Context) {
	taskKey := c.Param("taskKey")
	if !s.Mgr.CancelTask(taskKey) {
		c.JSON(http.StatusNotFound, gin.H{"error": "task is not running or already finished"})
		return
	}
	s.recordAudit(c, "cancel_task", taskKey, "cancelled by operator")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) StreamTaskLogs(c *gin.Context) {
	taskKey := c.Param("taskKey")
	if c.Query("history") == "1" {
		c.JSON(http.StatusOK, gin.H{"lines": s.Mgr.Logs.GetHistory(taskKey)})
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")

	afterSeq := 0
	if lastID := c.GetHeader("Last-Event-ID"); lastID != "" {
		afterSeq, _ = strconv.Atoi(lastID)
	}
	ch, unsub := s.Mgr.Logs.SubscribeAfter(taskKey, afterSeq)
	defer unsub()

	c.Stream(func(w io.Writer) bool {
		select {
		case <-c.Request.Context().Done():
			return false
		case entry, ok := <-ch:
			if !ok {
				return false
			}
			_, _ = fmt.Fprintf(w, "id:%d\n", entry.Seq)
			c.SSEvent("log", entry.Line)
			return true
		case <-time.After(15 * time.Second):
			c.SSEvent("ping", "keepalive")
			return true
		}
	})
}
