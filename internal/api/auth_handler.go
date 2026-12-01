package api

import (
	"net/http"
	"sync"
	"time"

	"dockvault/internal/crypto"
	"dockvault/internal/models"

	"github.com/gin-gonic/gin"
)

type loginAttempt struct {
	count   int
	resetAt time.Time
}

var (
	loginLimiterMu sync.Mutex
	loginAttempts  = map[string]*loginAttempt{}
)

func checkLoginRateLimit(ip string) bool {
	loginLimiterMu.Lock()
	defer loginLimiterMu.Unlock()
	now := time.Now()
	rec, ok := loginAttempts[ip]
	if !ok || now.After(rec.resetAt) {
		return true
	}
	return rec.count < 10
}

func recordLoginFailure(ip string) {
	loginLimiterMu.Lock()
	defer loginLimiterMu.Unlock()
	now := time.Now()
	rec, ok := loginAttempts[ip]
	if !ok || now.After(rec.resetAt) {
		loginAttempts[ip] = &loginAttempt{count: 1, resetAt: now.Add(5 * time.Minute)}
		return
	}
	rec.count++
}

func clearLoginFailures(ip string) {
	loginLimiterMu.Lock()
	defer loginLimiterMu.Unlock()
	delete(loginAttempts, ip)
}

func (s *Server) AuthStatus(c *gin.Context) {
	var cnt int64
	s.Mgr.DB.Model(&models.User{}).Count(&cnt)
	settings := s.Mgr.GetSettings()
	c.JSON(http.StatusOK, gin.H{
		"initialized": cnt > 0,
		"server_id":   settings.ServerID,
	})
}

func (s *Server) AuthSetup(c *gin.Context) {
	var cnt int64
	s.Mgr.DB.Model(&models.User{}).Count(&cnt)
	if cnt > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "system already initialized"})
		return
	}
	var req struct {
		Username string `json:"username" binding:"required"`
		Password string `json:"password" binding:"required,min=6"`
		ServerID string `json:"server_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	hash, err := crypto.HashPassword(req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	user := models.User{
		Username:     req.Username,
		PasswordHash: hash,
	}
	if err := s.Mgr.DB.Create(&user).Error; err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.ServerID != "" {
		settings := s.Mgr.GetSettings()
		settings.ServerID = req.ServerID
		_ = s.Mgr.SaveSettings(settings)
	}
	tok, _ := crypto.GenerateJWT(s.Mgr.Cfg.MasterKey, user.ID, user.Username)
	c.SetCookie("dv_token", tok, 86400, "/", "", false, true)
	c.JSON(http.StatusOK, gin.H{"token": tok, "user": user})
}

func (s *Server) AuthLogin(c *gin.Context) {
	ip := c.ClientIP()
	if !checkLoginRateLimit(ip) {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many failed login attempts, please wait 5 minutes"})
		return
	}
	var req struct {
		Username string `json:"username" binding:"required"`
		Password string `json:"password" binding:"required"`
		TOTPCode string `json:"totp_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var user models.User
	if err := s.Mgr.DB.Where("username = ?", req.Username).First(&user).Error; err != nil {
		recordLoginFailure(ip)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid username or password"})
		return
	}
	if !crypto.CheckPassword(req.Password, user.PasswordHash) {
		recordLoginFailure(ip)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid username or password"})
		return
	}
	if user.TOTPEnabled {
		if req.TOTPCode == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "totp_required", "totp_required": true})
			return
		}
		secret, err := crypto.DecryptString(s.Mgr.Cfg.MasterKey, user.TOTPSecret)
		if err != nil || !crypto.VerifyTOTP(secret, req.TOTPCode) {
			recordLoginFailure(ip)
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid 2FA verification code"})
			return
		}
	}
	clearLoginFailures(ip)
	tok, err := crypto.GenerateJWT(s.Mgr.Cfg.MasterKey, user.ID, user.Username)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.SetCookie("dv_token", tok, 86400, "/", "", false, true)
	_ = s.Mgr.DB.Create(&models.AuditLog{
		Username: user.Username,
		Action:   "login",
		Target:   "auth",
		Detail:   "logged in",
		IP:       ip,
	}).Error
	c.JSON(http.StatusOK, gin.H{"token": tok, "user": user})
}

func (s *Server) AuthLogout(c *gin.Context) {
	c.SetCookie("dv_token", "", -1, "/", "", false, true)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) AuthMe(c *gin.Context) {
	uid := c.GetUint("user_id")
	var user models.User
	if err := s.Mgr.DB.First(&user, uid).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	c.JSON(http.StatusOK, user)
}

func (s *Server) AuthChangePassword(c *gin.Context) {
	uid := c.GetUint("user_id")
	var req struct {
		OldPassword string `json:"old_password" binding:"required"`
		NewPassword string `json:"new_password" binding:"required,min=6"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var user models.User
	if err := s.Mgr.DB.First(&user, uid).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	if !crypto.CheckPassword(req.OldPassword, user.PasswordHash) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "current password is incorrect"})
		return
	}
	hash, err := crypto.HashPassword(req.NewPassword)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	_ = s.Mgr.DB.Model(&user).Update("password_hash", hash).Error
	s.recordAudit(c, "change_password", user.Username, "password updated")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) TOTPSetup(c *gin.Context) {
	uid := c.GetUint("user_id")
	var user models.User
	if err := s.Mgr.DB.First(&user, uid).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	secret, url, err := crypto.GenerateTOTPSecret("DockVault", user.Username)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	enc, err := crypto.EncryptString(s.Mgr.Cfg.MasterKey, secret)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	_ = s.Mgr.DB.Model(&user).Update("totp_secret", enc).Error
	c.JSON(http.StatusOK, gin.H{"secret": secret, "otpauth_url": url})
}

func (s *Server) TOTPEnable(c *gin.Context) {
	uid := c.GetUint("user_id")
	var req struct {
		Code string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var user models.User
	if err := s.Mgr.DB.First(&user, uid).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	secret, err := crypto.DecryptString(s.Mgr.Cfg.MasterKey, user.TOTPSecret)
	if err != nil || !crypto.VerifyTOTP(secret, req.Code) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid TOTP code"})
		return
	}
	_ = s.Mgr.DB.Model(&user).Update("totp_enabled", true).Error
	s.recordAudit(c, "enable_2fa", user.Username, "TOTP enabled")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) TOTPDisable(c *gin.Context) {
	uid := c.GetUint("user_id")
	var req struct {
		Password string `json:"password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var user models.User
	if err := s.Mgr.DB.First(&user, uid).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	if !crypto.CheckPassword(req.Password, user.PasswordHash) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "password incorrect"})
		return
	}
	_ = s.Mgr.DB.Model(&user).Updates(map[string]any{"totp_enabled": false, "totp_secret": ""}).Error
	s.recordAudit(c, "disable_2fa", user.Username, "TOTP disabled")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
