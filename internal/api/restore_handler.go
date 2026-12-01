package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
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

func (s *Server) RestoreUploadArchive(c *gin.Context) {
	fh, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "archive file is required"})
		return
	}
	uploadsDir := filepath.Join(s.Mgr.Cfg.TempDir, "uploads")
	if err := os.MkdirAll(uploadsDir, 0o755); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	safeName := filepath.Base(fh.Filename)
	safeName = strings.ReplaceAll(safeName, "..", "_")
	dstPath := filepath.Join(uploadsDir, fmt.Sprintf("%d_%s", time.Now().Unix(), safeName))
	if err := c.SaveUploadedFile(fh, dstPath); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	passphrase := c.PostForm("passphrase")
	man, err := s.Mgr.InspectLocalArchive(dstPath, passphrase)
	if err != nil {
		if strings.Contains(err.Error(), "解密") || strings.Contains(err.Error(), "passphrase") {
			c.JSON(http.StatusOK, gin.H{
				"local_archive_path": dstPath,
				"filename":           safeName,
				"encrypted":          true,
				"needs_passphrase":   true,
				"error":              err.Error(),
			})
			return
		}
		_ = os.Remove(dstPath)
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	s.recordAudit(c, "upload_restore_archive", safeName, fmt.Sprintf("size=%d", fh.Size))
	c.JSON(http.StatusOK, gin.H{
		"local_archive_path": dstPath,
		"filename":           safeName,
		"manifest":           man,
	})
}

func (s *Server) RestoreInspectLocal(c *gin.Context) {
	var req struct {
		LocalArchivePath string `json:"local_archive_path" binding:"required"`
		Passphrase       string `json:"passphrase"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	man, err := s.Mgr.InspectLocalArchive(req.LocalArchivePath, req.Passphrase)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, man)
}

func (s *Server) RestoreDownloadFile(c *gin.Context) {
	localArchivePath := c.Query("local_archive_path")
	var sid uint64
	if localArchivePath == "" {
		var err error
		sid, err = strconv.ParseUint(c.Query("storage_id"), 10, 64)
		if err != nil || sid == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "valid storage_id or local_archive_path is required"})
			return
		}
	}
	remotePath := c.Query("remote_path")
	internalPath := c.Query("internal_path")
	passphrase := c.Query("passphrase")
	if (remotePath == "" && localArchivePath == "") || internalPath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "source archive and internal_path are required"})
		return
	}

	filename := path.Base(internalPath)
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	c.Header("Content-Type", "application/octet-stream")
	if err := s.Mgr.ExtractSingleFileFromRemote(c.Request.Context(), uint(sid), remotePath, localArchivePath, internalPath, passphrase, c.Writer); err != nil {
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
	target := req.RemotePath
	if target == "" {
		target = req.LocalArchivePath
	}
	s.recordAudit(c, "execute_restore", target, fmt.Sprintf("mappings=%d clean=%v", len(req.Mappings), req.CleanTarget))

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

func (s *Server) RestoreListRollbacks(c *gin.Context) {
	c.JSON(http.StatusOK, s.Mgr.ListRollbacks())
}

func (s *Server) RestoreDeleteRollback(c *gin.Context) {
	name := c.Param("name")
	if err := s.Mgr.DeleteRollback(name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	s.recordAudit(c, "delete_rollback", name, "deleted rollback snapshot")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
