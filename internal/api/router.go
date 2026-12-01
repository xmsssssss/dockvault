package api

import (
	"io"
	"io/fs"
	"net/http"
	"strings"

	"dockvault/internal/api/web"
	"dockvault/internal/crypto"
	"dockvault/internal/engine"
	"dockvault/internal/models"

	"github.com/gin-gonic/gin"
)

// Server wraps HTTP API handlers and engine dependencies.
type Server struct {
	Mgr *engine.Manager
}

// NewRouter constructs the Gin engine with API routes and embedded SPA static files.
func NewRouter(mgr *engine.Manager) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(corsMiddleware())

	s := &Server{Mgr: mgr}

	api := r.Group("/api")
	{
		// Public auth endpoints
		api.GET("/auth/status", s.AuthStatus)
		api.POST("/auth/setup", s.AuthSetup)
		api.POST("/auth/login", s.AuthLogin)
		api.POST("/auth/logout", s.AuthLogout)
		api.GET("/health", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"status": "ok"})
		})

		// Protected endpoints
		auth := api.Group("")
		auth.Use(s.AuthMiddleware())
		{
			auth.GET("/auth/me", s.AuthMe)
			auth.POST("/auth/password", s.AuthChangePassword)
			auth.POST("/auth/totp/setup", s.TOTPSetup)
			auth.POST("/auth/totp/enable", s.TOTPEnable)
			auth.POST("/auth/totp/disable", s.TOTPDisable)

			auth.GET("/dashboard/overview", s.DashboardOverview)

			auth.GET("/docker/resources", s.DockerResources)
			auth.GET("/docker/containers/:id/snapshot", s.DockerSnapshot)
			auth.GET("/docker/fs", s.BrowseLocalFS)

			auth.GET("/storages", s.ListStorages)
			auth.POST("/storages", s.CreateStorage)
			auth.PUT("/storages/:id", s.UpdateStorage)
			auth.DELETE("/storages/:id", s.DeleteStorage)
			auth.POST("/storages/test", s.TestStorage)
			auth.GET("/storages/:id/browse", s.BrowseStorage)

			auth.GET("/projects", s.ListProjects)
			auth.POST("/projects", s.CreateProject)
			auth.GET("/projects/:id", s.GetProject)
			auth.PUT("/projects/:id", s.UpdateProject)
			auth.DELETE("/projects/:id", s.DeleteProject)
			auth.POST("/projects/:id/run", s.RunProject)
			auth.POST("/projects/:id/preflight", s.PreflightProject)
			auth.GET("/projects/:id/records", s.ListProjectRecords)

			auth.GET("/records", s.ListAllRecords)
			auth.POST("/records/:id/verify", s.VerifyRecord)
			auth.GET("/records/:id/download", s.DownloadRecord)
			auth.DELETE("/records/:id", s.DeleteRecord)
			auth.GET("/tasks/:taskKey/logs", s.StreamTaskLogs)
			auth.POST("/tasks/:taskKey/cancel", s.CancelTask)

			auth.GET("/restore/discover", s.RestoreDiscover)
			auth.GET("/restore/manifest", s.RestoreManifest)
			auth.POST("/restore/upload", s.RestoreUploadArchive)
			auth.POST("/restore/inspect-local", s.RestoreInspectLocal)
			auth.GET("/restore/download-file", s.RestoreDownloadFile)
			auth.POST("/restore/execute", s.RestoreExecute)
			auth.POST("/restore/self-import", s.RestoreSelfImport)
			auth.GET("/restore/rollbacks", s.RestoreListRollbacks)
			auth.DELETE("/restore/rollbacks/:name", s.RestoreDeleteRollback)

			auth.GET("/settings", s.GetSettings)
			auth.PUT("/settings", s.UpdateSettings)
			auth.GET("/settings/mcp/token", s.RevealMCPToken)
			auth.POST("/settings/mcp/rotate-token", s.RotateMCPToken)
			auth.POST("/settings/test-notify", s.TestNotify)
			auth.POST("/settings/self-backup", s.TriggerSelfBackup)
			auth.GET("/settings/export", s.ExportConfig)
			auth.POST("/settings/import", s.ImportConfig)
			auth.GET("/audit-logs", s.ListAuditLogs)
		}
	}

	mcpGroup := r.Group("/mcp")
	mcpGroup.Use(s.MCPAuthMiddleware())
	{
		mcpGroup.Any("", s.HandleMCPStreamable)
		mcpGroup.GET("/sse", s.HandleMCPSSE)
		mcpGroup.POST("/message", s.HandleMCPMessage)
	}

	// Serve embedded Vue SPA
	distFS, err := web.DistFS()
	if err == nil {
		r.NoRoute(func(c *gin.Context) {
			if strings.HasPrefix(c.Request.URL.Path, "/api/") {
				c.JSON(http.StatusNotFound, gin.H{"error": "API endpoint not found"})
				return
			}
			reqPath := strings.TrimPrefix(c.Request.URL.Path, "/")
			if reqPath != "" && reqPath != "index.html" && !strings.HasSuffix(reqPath, "/index.html") {
				if f, err := distFS.Open(reqPath); err == nil {
					stat, _ := f.Stat()
					_ = f.Close()
					if stat != nil && !stat.IsDir() {
						c.FileFromFS(reqPath, http.FS(distFS))
						return
					}
				}
			}
			// Fallback to index.html for SPA routes and root ("/" avoids http.FileServer's /index.html 301 loop)
			f, err := distFS.Open("index.html")
			if err != nil {
				c.Status(http.StatusNotFound)
				return
			}
			defer f.Close()
			c.Header("Content-Type", "text/html; charset=utf-8")
			c.Status(http.StatusOK)
			_, _ = io.Copy(c.Writer, f.(fs.File))
		})
	}

	return r
}

func corsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Access-Control-Allow-Credentials", "true")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-MCP-Token, Mcp-Session-Id, Last-Event-ID")
			c.Header("Access-Control-Expose-Headers", "Mcp-Session-Id")
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func (s *Server) AuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		tok := ""
		if authHdr := c.GetHeader("Authorization"); strings.HasPrefix(authHdr, "Bearer ") {
			tok = strings.TrimPrefix(authHdr, "Bearer ")
		} else if cookieTok, err := c.Cookie("dv_token"); err == nil && cookieTok != "" {
			tok = cookieTok
		} else if qTok := c.Query("token"); qTok != "" {
			tok = qTok
		}
		if tok == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return
		}
		claims, err := crypto.ParseJWT(s.Mgr.Cfg.MasterKey, tok)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired token"})
			return
		}
		c.Set("user_id", claims.UserID)
		c.Set("username", claims.Username)
		c.Next()
	}
}

func (s *Server) recordAudit(c *gin.Context, action, target, detail string) {
	username := c.GetString("username")
	if username == "" {
		username = "system"
	}
	_ = s.Mgr.DB.Create(&models.AuditLog{
		Username: username,
		Action:   action,
		Target:   target,
		Detail:   detail,
		IP:       c.ClientIP(),
	}).Error
}
