package api

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"time"

	"dockvault/internal/crypto"
	"dockvault/internal/engine"
	"dockvault/internal/models"

	"github.com/gin-gonic/gin"
)

func (s *Server) RestoreDiscover(c *gin.Context) {
	sid, err := strconv.ParseUint(c.Query("storage_id"), 10, 64)
	if err != nil || sid == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "valid storage_id is required"})
		return
	}
	items, err := s.Mgr.DiscoverRemoteBackups(c.Request.Context(), uint(sid))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, items)
}

func (s *Server) RestoreManifest(c *gin.Context) {
	sid, err := strconv.ParseUint(c.Query("storage_id"), 10, 64)
	if err != nil || sid == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "valid storage_id is required"})
		return
	}
	manifestPath := c.Query("path")
	if manifestPath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "path is required"})
		return
	}
	man, err := s.Mgr.FetchRemoteManifest(c.Request.Context(), uint(sid), manifestPath)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, man)
}

func (s *Server) RestoreDownloadFile(c *gin.Context) {
	sid, err := strconv.ParseUint(c.Query("storage_id"), 10, 64)
	if err != nil || sid == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "valid storage_id is required"})
		return
	}
	remotePath := c.Query("remote_path")
	internalPath := c.Query("internal_path")
	passphrase := c.Query("passphrase")
	if remotePath == "" || internalPath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "remote_path and internal_path are required"})
		return
	}

	filename := path.Base(internalPath)
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	c.Header("Content-Type", "application/octet-stream")
	if err := s.Mgr.ExtractSingleFileFromRemote(c.Request.Context(), uint(sid), remotePath, internalPath, passphrase, c.Writer); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
}

func (s *Server) RestoreExecute(c *gin.Context) {
	var req struct {
		engine.RestoreRequest
		TOTPCode string `json:"totp_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if len(req.Mappings) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "at least one restore mapping is required"})
		return
	}

	// Enforce 2FA verification on destructive restore operations if user has TOTP enabled
	var user models.User
	if err := s.Mgr.DB.First(&user, c.GetUint("user_id")).Error; err == nil && user.TOTPEnabled {
		secret, decErr := crypto.DecryptString(s.Mgr.Cfg.MasterKey, user.TOTPSecret)
		if decErr != nil || !crypto.VerifyTOTP(secret, req.TOTPCode) {
			c.JSON(http.StatusForbidden, gin.H{"error": "TOTP 2FA code required to execute restore"})
			return
		}
	}

	taskKey := fmt.Sprintf("restore-%d", time.Now().UnixNano())
	s.recordAudit(c, "execute_restore", req.RemotePath, fmt.Sprintf("mappings=%d clean=%v", len(req.Mappings), req.CleanTarget))

	go func() {
		if err := s.Mgr.ExecuteRestore(context.Background(), taskKey, req.RestoreRequest); err != nil {
			s.Mgr.Logs.Append(taskKey, "FAILED: "+err.Error())
		} else {
			s.Mgr.Logs.Append(taskKey, "DONE")
		}
	}()

	c.JSON(http.StatusAccepted, gin.H{
		"ok":       true,
		"task_key": taskKey,
	})
}

func (s *Server) RestoreSelfImport(c *gin.Context) {
	var req struct {
		StorageID  uint   `json:"storage_id" binding:"required"`
		RemotePath string `json:"remote_path" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := s.Mgr.ImportSelfBackupFromRemote(c.Request.Context(), req.StorageID, req.RemotePath); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	s.recordAudit(c, "self_import", req.RemotePath, "restored backup.db from remote")
	c.JSON(http.StatusOK, gin.H{"ok": true, "message": "自身配置库已导入，请重启容器或重新加载生效"})
}
