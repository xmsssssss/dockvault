package api

import (
	"net/http"

	"dockvault/internal/crypto"
	"dockvault/internal/models"
	"dockvault/internal/storage"

	"github.com/gin-gonic/gin"
)

type storageDTO struct {
	ID            uint   `json:"id"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	Endpoint      string `json:"endpoint"`
	Username      string `json:"username"`
	Password      string `json:"password,omitempty"`
	HasPassword   bool   `json:"has_password"`
	BasePath      string `json:"base_path"`
	SkipTLSVerify bool   `json:"skip_tls_verify"`
	IsDefault     bool   `json:"is_default"`
}

func toStorageDTO(st models.StorageTarget) storageDTO {
	return storageDTO{
		ID:            st.ID,
		Name:          st.Name,
		Type:          st.Type,
		Endpoint:      st.Endpoint,
		Username:      st.Username,
		HasPassword:   st.PasswordEnc != "",
		BasePath:      st.BasePath,
		SkipTLSVerify: st.SkipTLSVerify,
		IsDefault:     st.IsDefault,
	}
}

func (s *Server) ListStorages(c *gin.Context) {
	var list []models.StorageTarget
	s.Mgr.DB.Order("id ASC").Find(&list)
	out := make([]storageDTO, 0, len(list))
	for _, item := range list {
		out = append(out, toStorageDTO(item))
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) CreateStorage(c *gin.Context) {
	var req storageDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	passEnc, err := crypto.EncryptString(s.Mgr.Cfg.MasterKey, req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if req.BasePath == "" {
		req.BasePath = "/backups"
	}
	st := models.StorageTarget{
		Name:          req.Name,
		Type:          req.Type,
		Endpoint:      req.Endpoint,
		Username:      req.Username,
		PasswordEnc:   passEnc,
		BasePath:      req.BasePath,
		SkipTLSVerify: req.SkipTLSVerify,
		IsDefault:     req.IsDefault,
	}
	if st.IsDefault {
		_ = s.Mgr.DB.Model(&models.StorageTarget{}).Where("1=1").Update("is_default", false).Error
	}
	if err := s.Mgr.DB.Create(&st).Error; err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	s.recordAudit(c, "create_storage", st.Name, st.Type)
	c.JSON(http.StatusOK, toStorageDTO(st))
}

func (s *Server) UpdateStorage(c *gin.Context) {
	var st models.StorageTarget
	if err := s.Mgr.DB.First(&st, c.Param("id")).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "storage not found"})
		return
	}
	var req storageDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	st.Name = req.Name
	st.Type = req.Type
	st.Endpoint = req.Endpoint
	st.Username = req.Username
	if req.Password != "" {
		enc, err := crypto.EncryptString(s.Mgr.Cfg.MasterKey, req.Password)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		st.PasswordEnc = enc
		st.TokenEnc = ""
	}
	if req.BasePath != "" {
		st.BasePath = req.BasePath
	}
	st.SkipTLSVerify = req.SkipTLSVerify
	st.IsDefault = req.IsDefault
	if st.IsDefault {
		_ = s.Mgr.DB.Model(&models.StorageTarget{}).Where("id != ?", st.ID).Update("is_default", false).Error
	}
	if err := s.Mgr.DB.Save(&st).Error; err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	s.recordAudit(c, "update_storage", st.Name, st.Type)
	c.JSON(http.StatusOK, toStorageDTO(st))
}

func (s *Server) DeleteStorage(c *gin.Context) {
	var cnt int64
	s.Mgr.DB.Model(&models.Project{}).Where("storage_id = ?", c.Param("id")).Count(&cnt)
	if cnt > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "storage is referenced by existing projects"})
		return
	}
	_ = s.Mgr.DB.Delete(&models.StorageTarget{}, c.Param("id")).Error
	s.recordAudit(c, "delete_storage", c.Param("id"), "deleted")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) TestStorage(c *gin.Context) {
	var req storageDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	passEnc := ""
	if req.Password != "" {
		passEnc, _ = crypto.EncryptString(s.Mgr.Cfg.MasterKey, req.Password)
	} else if req.ID > 0 {
		var existing models.StorageTarget
		if err := s.Mgr.DB.First(&existing, req.ID).Error; err == nil {
			passEnc = existing.PasswordEnc
		}
	}
	prov, err := storage.NewProvider(&models.StorageTarget{
		Type:          req.Type,
		Endpoint:      req.Endpoint,
		Username:      req.Username,
		PasswordEnc:   passEnc,
		BasePath:      req.BasePath,
		SkipTLSVerify: req.SkipTLSVerify,
	}, s.Mgr.Cfg.MasterKey)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": err.Error()})
		return
	}
	if err := prov.Test(c.Request.Context()); err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) BrowseStorage(c *gin.Context) {
	var st models.StorageTarget
	if err := s.Mgr.DB.First(&st, c.Param("id")).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "storage not found"})
		return
	}
	prov, err := storage.NewProvider(&st, s.Mgr.Cfg.MasterKey)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	targetPath := c.Query("path")
	if targetPath == "" {
		targetPath = prov.BasePath()
	}
	entries, err := prov.List(c.Request.Context(), targetPath)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"path": targetPath, "entries": entries})
}
