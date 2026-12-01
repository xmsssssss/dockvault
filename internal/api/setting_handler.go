package api

import (
	"context"
	"encoding/json"
	"net/http"

	"dockvault/internal/engine"
	"dockvault/internal/models"
	"dockvault/internal/notify"

	"github.com/gin-gonic/gin"
)

const secretKeepSentinel = "__KEEP_EXISTING__"

func (s *Server) GetSettings(c *gin.Context) {
	settings := s.Mgr.GetSettings()
	masked := settings
	if masked.Notify.TelegramBotToken != "" {
		masked.Notify.TelegramBotToken = secretKeepSentinel
	}
	if masked.Notify.SMTPPass != "" {
		masked.Notify.SMTPPass = secretKeepSentinel
	}
	c.JSON(http.StatusOK, masked)
}

func (s *Server) UpdateSettings(c *gin.Context) {
	var req engine.GlobalSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cur := s.Mgr.GetSettings()
	if req.Notify.TelegramBotToken == secretKeepSentinel {
		req.Notify.TelegramBotToken = cur.Notify.TelegramBotToken
	}
	if req.Notify.SMTPPass == secretKeepSentinel {
		req.Notify.SMTPPass = cur.Notify.SMTPPass
	}
	if err := s.Mgr.SaveSettings(req); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	s.recordAudit(c, "update_settings", "global", "server_id="+req.ServerID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) TestNotify(c *gin.Context) {
	var req notify.Config
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cur := s.Mgr.GetSettings()
	if req.TelegramBotToken == secretKeepSentinel {
		req.TelegramBotToken = cur.Notify.TelegramBotToken
	}
	if req.SMTPPass == secretKeepSentinel {
		req.SMTPPass = cur.Notify.SMTPPass
	}
	err := notify.Send(c.Request.Context(), req, notify.Event{
		Title:    "DockVault 测试通知",
		Message:  "这是一条来自服务器备份系统的通道测试消息。",
		Status:   "info",
		Project:  "system-test",
		ServerID: cur.ServerID,
	})
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) TriggerSelfBackup(c *gin.Context) {
	s.recordAudit(c, "self_backup", "system", "manual self-backup")
	rec, err := s.Mgr.RunSelfBackup(context.Background(), "manual")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": err.Error(), "record": rec})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "record": rec})
}

type exportedBundle struct {
	Version  string                 `json:"version"`
	Settings engine.GlobalSettings  `json:"settings"`
	Storages []models.StorageTarget `json:"storages"`
	Projects []models.Project       `json:"projects"`
}

func (s *Server) ExportConfig(c *gin.Context) {
	settings := s.Mgr.GetSettings()
	settings.Notify.TelegramBotToken = ""
	settings.Notify.SMTPPass = ""

	var storages []models.StorageTarget
	s.Mgr.DB.Find(&storages)
	var projects []models.Project
	s.Mgr.DB.Preload("Units").Find(&projects)

	bundle := exportedBundle{
		Version:  "1.0",
		Settings: settings,
		Storages: storages,
		Projects: projects,
	}
	b, _ := json.MarshalIndent(bundle, "", "  ")
	c.Header("Content-Disposition", "attachment; filename=dockvault-config-export.json")
	c.Data(http.StatusOK, "application/json", b)
}

func (s *Server) ImportConfig(c *gin.Context) {
	var bundle exportedBundle
	if err := c.ShouldBindJSON(&bundle); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if bundle.Settings.ServerID != "" {
		_ = s.Mgr.SaveSettings(bundle.Settings)
	}
	for _, st := range bundle.Storages {
		st.ID = 0
		var existing models.StorageTarget
		if err := s.Mgr.DB.Where("name = ?", st.Name).First(&existing).Error; err != nil {
			_ = s.Mgr.DB.Create(&st).Error
		}
	}
	for _, p := range bundle.Projects {
		p.ID = 0
		for i := range p.Units {
			p.Units[i].ID = 0
			p.Units[i].ProjectID = 0
		}
		var existing models.Project
		if err := s.Mgr.DB.Where("name = ?", p.Name).First(&existing).Error; err != nil {
			_ = s.Mgr.DB.Create(&p).Error
		}
	}
	s.Mgr.Scheduler.Reload()
	s.recordAudit(c, "import_config", "system", "config imported")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) ListAuditLogs(c *gin.Context) {
	var logs []models.AuditLog
	s.Mgr.DB.Order("created_at DESC").Limit(150).Find(&logs)
	c.JSON(http.StatusOK, logs)
}
