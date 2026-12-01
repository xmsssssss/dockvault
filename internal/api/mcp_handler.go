package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"dockvault/internal/engine"
	"dockvault/internal/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type mcpSession struct {
	ch   chan string
	done chan struct{}
}

type mcpSessionStore struct {
	mu       sync.RWMutex
	sessions map[string]*mcpSession
}

var defaultMCPSessions = &mcpSessionStore{
	sessions: make(map[string]*mcpSession),
}

func (st *mcpSessionStore) create() (string, *mcpSession) {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	sess := &mcpSession{
		ch:   make(chan string, 32),
		done: make(chan struct{}),
	}
	st.mu.Lock()
	st.sessions[id] = sess
	st.mu.Unlock()
	return id, sess
}

func (st *mcpSessionStore) get(id string) (*mcpSession, bool) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	s, ok := st.sessions[id]
	return s, ok
}

func (st *mcpSessionStore) remove(id string) {
	st.mu.Lock()
	if s, ok := st.sessions[id]; ok {
		close(s.done)
		delete(st.sessions, id)
	}
	st.mu.Unlock()
}

type jsonRPCReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// MCPAuthMiddleware validates Bearer / X-MCP-Token / ?token= credentials when MCP is enabled.
func (s *Server) MCPAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		mcpCfg := s.Mgr.GetSettings().MCP
		if !mcpCfg.Enabled {
			c.AbortWithStatusJSON(http.StatusForbidden, jsonRPCResp{
				JSONRPC: "2.0",
				Error:   &jsonRPCError{Code: -32001, Message: "DockVault MCP service is disabled in settings"},
			})
			return
		}
		tok := extractMCPToken(c)
		if tok == "" || mcpCfg.Token == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(mcpCfg.Token)) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, jsonRPCResp{
				JSONRPC: "2.0",
				Error:   &jsonRPCError{Code: -32002, Message: "invalid or missing MCP access token"},
			})
			return
		}
		c.Set("username", "mcp-client")
		c.Next()
	}
}

func extractMCPToken(c *gin.Context) string {
	if authHdr := strings.TrimSpace(c.GetHeader("Authorization")); authHdr != "" {
		if strings.HasPrefix(authHdr, "Bearer ") {
			return strings.TrimSpace(strings.TrimPrefix(authHdr, "Bearer "))
		}
		if strings.HasPrefix(authHdr, "bearer ") {
			return strings.TrimSpace(strings.TrimPrefix(authHdr, "bearer "))
		}
		return authHdr
	}
	if xTok := strings.TrimSpace(c.GetHeader("X-MCP-Token")); xTok != "" {
		return xTok
	}
	return strings.TrimSpace(c.Query("token"))
}

// HandleMCPStreamable implements MCP Streamable HTTP transport (GET / POST / DELETE /mcp).
func (s *Server) HandleMCPStreamable(c *gin.Context) {
	switch c.Request.Method {
	case http.MethodDelete:
		if sid := c.GetHeader("Mcp-Session-Id"); sid != "" {
			defaultMCPSessions.remove(sid)
		}
		c.Status(http.StatusOK)
		return

	case http.MethodGet:
		if !strings.Contains(c.GetHeader("Accept"), "text/event-stream") {
			c.JSON(http.StatusMethodNotAllowed, gin.H{
				"error": "Use POST /mcp for MCP Streamable HTTP JSON-RPC requests, or GET /mcp/sse for legacy SSE transport",
			})
			return
		}
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("Connection", "keep-alive")
		c.Stream(func(w io.Writer) bool {
			select {
			case <-c.Request.Context().Done():
				return false
			case <-time.After(20 * time.Second):
				_, _ = fmt.Fprint(w, ": keepalive\n\n")
				return true
			}
		})
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, 4<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, jsonRPCResp{JSONRPC: "2.0", Error: &jsonRPCError{Code: -32700, Message: err.Error()}})
		return
	}
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 {
		c.JSON(http.StatusBadRequest, jsonRPCResp{JSONRPC: "2.0", Error: &jsonRPCError{Code: -32700, Message: "empty JSON-RPC body"}})
		return
	}

	sid := c.GetHeader("Mcp-Session-Id")
	if sid == "" {
		b := make([]byte, 12)
		_, _ = rand.Read(b)
		sid = hex.EncodeToString(b)
	}
	c.Header("Mcp-Session-Id", sid)

	mcpCfg := s.Mgr.GetSettings().MCP
	if trimmed[0] == '[' {
		var batch []jsonRPCReq
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			c.JSON(http.StatusBadRequest, jsonRPCResp{JSONRPC: "2.0", Error: &jsonRPCError{Code: -32700, Message: "invalid JSON-RPC batch: " + err.Error()}})
			return
		}
		responses := make([]jsonRPCResp, 0, len(batch))
		for _, item := range batch {
			if resp := s.dispatchMCPRequest(c.Request.Context(), c, item, mcpCfg); resp != nil {
				responses = append(responses, *resp)
			}
		}
		if len(responses) == 0 {
			c.Status(http.StatusAccepted)
			return
		}
		c.JSON(http.StatusOK, responses)
		return
	}

	var req jsonRPCReq
	if err := json.Unmarshal(trimmed, &req); err != nil {
		c.JSON(http.StatusBadRequest, jsonRPCResp{JSONRPC: "2.0", Error: &jsonRPCError{Code: -32700, Message: "invalid JSON-RPC request: " + err.Error()}})
		return
	}
	resp := s.dispatchMCPRequest(c.Request.Context(), c, req, mcpCfg)
	if resp == nil {
		c.Status(http.StatusAccepted)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// HandleMCPSSE implements legacy MCP HTTP+SSE stream endpoint (GET /mcp/sse).
func (s *Server) HandleMCPSSE(c *gin.Context) {
	sid, sess := defaultMCPSessions.create()
	defer defaultMCPSessions.remove(sid)

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")

	endpointURL := "/mcp/message?sessionId=" + url.QueryEscape(sid)
	if qTok := strings.TrimSpace(c.Query("token")); qTok != "" {
		endpointURL += "&token=" + url.QueryEscape(qTok)
	}

	sentEndpoint := false
	c.Stream(func(w io.Writer) bool {
		if !sentEndpoint {
			sentEndpoint = true
			_, _ = fmt.Fprintf(w, "event: endpoint\ndata: %s\n\n", endpointURL)
			return true
		}
		select {
		case <-c.Request.Context().Done():
			return false
		case <-sess.done:
			return false
		case payload := <-sess.ch:
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload)
			return true
		case <-time.After(15 * time.Second):
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			return true
		}
	})
}

// HandleMCPMessage receives JSON-RPC posts for legacy SSE sessions (POST /mcp/message).
func (s *Server) HandleMCPMessage(c *gin.Context) {
	sid := c.Query("sessionId")
	sess, ok := defaultMCPSessions.get(sid)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "unknown or expired MCP session"})
		return
	}
	var req jsonRPCReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, jsonRPCResp{JSONRPC: "2.0", Error: &jsonRPCError{Code: -32700, Message: err.Error()}})
		return
	}
	resp := s.dispatchMCPRequest(c.Request.Context(), c, req, s.Mgr.GetSettings().MCP)
	if resp != nil {
		b, _ := json.Marshal(resp)
		select {
		case sess.ch <- string(b):
		case <-sess.done:
		case <-time.After(5 * time.Second):
		}
	}
	c.Status(http.StatusAccepted)
}

func isJSONRPCNotification(id json.RawMessage) bool {
	s := strings.TrimSpace(string(id))
	return s == "" || s == "null"
}

func (s *Server) dispatchMCPRequest(ctx context.Context, c *gin.Context, req jsonRPCReq, cfg engine.MCPSettings) *jsonRPCResp {
	isNotif := isJSONRPCNotification(req.ID)
	mkErr := func(code int, msg string) *jsonRPCResp {
		if isNotif {
			return nil
		}
		return &jsonRPCResp{JSONRPC: "2.0", ID: req.ID, Error: &jsonRPCError{Code: code, Message: msg}}
	}
	mkOK := func(result any) *jsonRPCResp {
		if isNotif {
			return nil
		}
		return &jsonRPCResp{JSONRPC: "2.0", ID: req.ID, Result: result}
	}

	switch req.Method {
	case "notifications/initialized", "notifications/cancelled":
		return nil

	case "ping":
		return mkOK(map[string]any{})

	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ver := "2025-03-26"
		switch p.ProtocolVersion {
		case "2025-06-18", "2025-03-26", "2024-11-05":
			ver = p.ProtocolVersion
		}
		return mkOK(map[string]any{
			"protocolVersion": ver,
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"listChanged": false},
				"prompts":   map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    "dockvault-mcp",
				"version": "1.0.0",
			},
			"instructions": "DockVault MCP server provides backup health statistics, project/container inspection, task log diagnostics, and safe backup control operations.",
		})

	case "tools/list":
		return mkOK(map[string]any{"tools": mcpToolDefinitions()})

	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return mkErr(-32602, "invalid tools/call params: "+err.Error())
		}
		return mkOK(s.executeMCPTool(ctx, c, p.Name, p.Arguments, cfg))

	case "resources/list":
		return mkOK(map[string]any{
			"resources": []map[string]any{
				{
					"uri":         "dockvault://stats/overview",
					"name":        "DockVault 备份统计总览",
					"description": "实时备份统计、近 30 日趋势、项目成功率、存储占用与节点状态",
					"mimeType":    "application/json",
				},
				{
					"uri":         "dockvault://projects",
					"name":        "DockVault 备份项目列表",
					"description": "全部已配置的备份项目及单元配置摘要（不含密钥）",
					"mimeType":    "application/json",
				},
			},
		})

	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return mkErr(-32602, "invalid resources/read params")
		}
		res, err := s.readMCPResource(ctx, p.URI)
		if err != nil {
			return mkErr(-32002, err.Error())
		}
		return mkOK(res)

	case "prompts/list":
		return mkOK(map[string]any{
			"prompts": []map[string]any{
				{
					"name":        "backup-health-report",
					"description": "生成当前 DockVault 备份节点健康度、成功率、存储容量与异常巡检报告",
				},
				{
					"name":        "diagnose-backup-failure",
					"description": "根据失败备份记录分析日志、容器/数据库凭据与存储问题",
					"arguments": []map[string]any{
						{"name": "record_id", "description": "备份记录 ID", "required": true},
					},
				},
			},
		})

	case "prompts/get":
		var p struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return mkErr(-32602, "invalid prompts/get params")
		}
		switch p.Name {
		case "backup-health-report":
			return mkOK(map[string]any{
				"description": "巡检 DockVault 备份统计与最近运行记录",
				"messages": []map[string]any{
					{
						"role": "user",
						"content": map[string]any{
							"type": "text",
							"text": "请调用 get_overview_stats、list_projects 和 list_backup_records（查看近期状态与 failed 记录），用中文总结：1）节点健康与磁盘空间；2）24 小时成功/失败统计及各项目压缩率与云端占用；3）需要立即处理的异常与优化建议。",
						},
					},
				},
			})
		case "diagnose-backup-failure":
			rid := p.Arguments["record_id"]
			return mkOK(map[string]any{
				"description": "排查指定失败备份记录",
				"messages": []map[string]any{
					{
						"role": "user",
						"content": map[string]any{
							"type": "text",
							"text": fmt.Sprintf("请调用 get_task_logs(record_id=%s) 获取执行日志，结合 preflight_project 和 list_docker_resources 分析失败原因，并给出具体修复操作步骤。", rid),
						},
					},
				},
			})
		default:
			return mkErr(-32602, "unknown prompt: "+p.Name)
		}

	default:
		return mkErr(-32601, "method not found: "+req.Method)
	}
}

type mcpToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

func mcpToolDefinitions() []mcpToolDef {
	ro := map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}
	rw := map[string]any{"readOnlyHint": false, "destructiveHint": false}
	return []mcpToolDef{
		{
			Name:        "get_overview_stats",
			Description: "获取 DockVault 备份统计总览：节点状态、磁盘剩余、项目统计（成功率、平均耗时、压缩节省率、远端占用字节数）以及近 N 天趋势。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]any{"type": "integer", "description": "可选，仅筛选指定项目 ID 的每日趋势"},
					"days":       map[string]any{"type": "integer", "description": "趋势天数（1-30，默认 7）"},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "list_projects",
			Description: "列出全部备份项目配置、调度 Cron、目标存储、压缩加密方式及单元详情（已脱敏）。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"enabled_only": map[string]any{"type": "boolean", "description": "为 true 时仅返回已启用定时调度的项目"},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "list_backup_records",
			Description: "查询备份执行历史记录，可按项目 ID/名称、状态筛选。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id":          map[string]any{"type": "integer", "description": "可选，按项目 ID 筛选"},
					"project_name":        map[string]any{"type": "string", "description": "可选，按项目名称筛选"},
					"status":              map[string]any{"type": "string", "enum": []string{"success", "failed", "running", "skipped"}, "description": "可选，按状态筛选"},
					"limit":               map[string]any{"type": "integer", "description": "返回条数（1-100，默认 20）"},
					"include_log_summary": map[string]any{"type": "boolean", "description": "是否附带日志摘要"},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "get_task_logs",
			Description: "查看正在运行或已结束任务的执行日志（可通过 task_key 如 backup-12 或 record_id 查询）。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_key":  map[string]any{"type": "string", "description": "任务 key，例如 backup-12"},
					"record_id": map[string]any{"type": "integer", "description": "备份记录 ID（与 task_key 二选一）"},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "list_docker_resources",
			Description: "检查当前 Docker 运行中/已停止容器、Compose 编排归属、自动识别的数据库类型、挂载点与存储目标状态。",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			Annotations: ro,
		},
		{
			Name:        "preflight_project",
			Description: "对指定项目执行备份前健康预检（存储连通性、容器/挂载可达性、数据库热备工具与环境变量凭据探测）。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id":   map[string]any{"type": "integer", "description": "项目 ID"},
					"project_name": map[string]any{"type": "string", "description": "项目名称"},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "trigger_backup",
			Description: "立即触发指定项目的备份任务。可设置 wait_seconds 等待最多 60 秒返回同步结果，否则异步执行并返回 task_key。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id":   map[string]any{"type": "integer", "description": "项目 ID"},
					"project_name": map[string]any{"type": "string", "description": "项目名称"},
					"wait_seconds": map[string]any{"type": "integer", "description": "可选，同步等待任务完成的秒数（0-60，默认 0 异步返回）"},
				},
			},
			Annotations: rw,
		},
		{
			Name:        "cancel_task",
			Description: "安全终止正在运行的备份或恢复任务，并自动拉起已暂停/停止的容器。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_key":  map[string]any{"type": "string", "description": "任务 key，例如 backup-12"},
					"record_id": map[string]any{"type": "integer", "description": "或直接传入运行中的备份记录 ID"},
				},
			},
			Annotations: rw,
		},
		{
			Name:        "toggle_project",
			Description: "启用或禁用指定备份项目的定时调度（并立即重载 Cron 调度器）。",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"enabled"},
				"properties": map[string]any{
					"project_id":   map[string]any{"type": "integer", "description": "项目 ID"},
					"project_name": map[string]any{"type": "string", "description": "项目名称"},
					"enabled":      map[string]any{"type": "boolean", "description": "true 启用调度，false 禁用调度"},
				},
			},
			Annotations: rw,
		},
		{
			Name:        "verify_backup_record",
			Description: "下载并校验指定备份记录的归档 SHA256 与压缩包可读性。",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"record_id"},
				"properties": map[string]any{
					"record_id":  map[string]any{"type": "integer", "description": "备份记录 ID"},
					"passphrase": map[string]any{"type": "string", "description": "若归档开启加密且未在项目中保存密钥时可选传入"},
				},
			},
			Annotations: rw,
		},
		{
			Name:        "run_self_backup",
			Description: "立即触发 DockVault 自身配置数据库与主密钥（_self）的容灾备份。",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			Annotations: rw,
		},
	}
}

func (s *Server) executeMCPTool(ctx context.Context, c *gin.Context, name string, args map[string]any, cfg engine.MCPSettings) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	isWriteTool := map[string]bool{
		"trigger_backup":       true,
		"cancel_task":          true,
		"toggle_project":       true,
		"verify_backup_record": true,
		"run_self_backup":      true,
	}[name]

	if isWriteTool && !cfg.AllowWrite {
		return mcpTextResult(map[string]any{
			"error": "MCP 控制写入操作当前已禁用（仅允许只读统计/查询），请在 DockVault 设置中开启“允许 AI 执行控制操作”",
		}, true)
	}

	var (
		res any
		err error
	)

	switch name {
	case "get_overview_stats":
		pid := argInt(args, "project_id", 0)
		days := argInt(args, "days", 7)
		res = s.buildOverviewData(ctx, pid, days)

	case "list_projects":
		out := s.listProjectDTOs(argBool(args, "enabled_only"))
		res = map[string]any{"count": len(out), "projects": out}

	case "list_backup_records":
		limit := argInt(args, "limit", 20)
		if limit <= 0 {
			limit = 20
		}
		if limit > 100 {
			limit = 100
		}
		q := s.Mgr.DB.Order("started_at DESC").Limit(limit)
		if pid := argInt(args, "project_id", 0); pid > 0 {
			q = q.Where("project_id = ?", pid)
		} else if pname := argString(args, "project_name"); pname != "" {
			if p, pErr := s.findProjectByIDOrName(0, pname); pErr == nil {
				q = q.Where("project_id = ?", p.ID)
			} else {
				q = q.Where("project_name = ?", pname)
			}
		}
		if st := argString(args, "status"); st != "" {
			q = q.Where("status = ?", st)
		}
		var list []models.BackupRecord
		q.Find(&list)
		if !argBool(args, "include_log_summary") {
			for i := range list {
				list[i].LogSummary = ""
			}
		}
		res = map[string]any{"count": len(list), "records": list}

	case "get_task_logs":
		taskKey := argString(args, "task_key")
		rid := argInt(args, "record_id", 0)
		if taskKey == "" && rid > 0 {
			taskKey = fmt.Sprintf("backup-%d", rid)
		}
		if taskKey == "" {
			err = fmt.Errorf("请提供 task_key 或 record_id")
			break
		}
		lines := s.Mgr.Logs.GetHistory(taskKey)
		var rec models.BackupRecord
		var recPtr *models.BackupRecord
		if rid == 0 && strings.HasPrefix(taskKey, "backup-") {
			_, _ = fmt.Sscanf(taskKey, "backup-%d", &rid)
		}
		if rid > 0 {
			if dErr := s.Mgr.DB.First(&rec, rid).Error; dErr == nil {
				recPtr = &rec
				if len(lines) == 0 && rec.LogSummary != "" {
					lines = strings.Split(rec.LogSummary, "\n")
				}
			}
		}
		res = map[string]any{
			"task_key": taskKey,
			"lines":    lines,
			"record":   recPtr,
		}

	case "list_docker_resources":
		containers, volumes, dErr := s.Mgr.Docker.DiscoverResources(ctx)
		dockerErr := ""
		if dErr != nil {
			dockerErr = dErr.Error()
		}
		var storages []models.StorageTarget
		s.Mgr.DB.Order("id ASC").Find(&storages)
		stOut := make([]gin.H, 0, len(storages))
		for _, st := range storages {
			stOut = append(stOut, gin.H{
				"id":         st.ID,
				"name":       st.Name,
				"type":       st.Type,
				"base_path":  st.BasePath,
				"is_default": st.IsDefault,
			})
		}
		res = map[string]any{
			"docker_ok":  dErr == nil,
			"error":      dockerErr,
			"containers": containers,
			"volumes":    volumes,
			"storages":   stOut,
		}

	case "preflight_project":
		proj, pErr := s.findProjectByIDOrName(argInt(args, "project_id", 0), argString(args, "project_name"))
		if pErr != nil {
			err = pErr
			break
		}
		res, err = s.Mgr.PreflightProject(ctx, proj.ID)

	case "trigger_backup":
		proj, pErr := s.findProjectByIDOrName(argInt(args, "project_id", 0), argString(args, "project_name"))
		if pErr != nil {
			err = pErr
			break
		}
		s.recordAudit(c, "mcp_trigger_backup", proj.Name, "triggered via MCP")
		waitSec := argInt(args, "wait_seconds", 0)
		if waitSec < 0 {
			waitSec = 0
		}
		if waitSec > 60 {
			waitSec = 60
		}
		doneCh := make(chan struct {
			rec *models.BackupRecord
			err error
		}, 1)
		go func(pid uint) {
			rec, bErr := s.Mgr.RunProjectBackup(context.Background(), pid, "mcp")
			doneCh <- struct {
				rec *models.BackupRecord
				err error
			}{rec, bErr}
		}(proj.ID)

		if waitSec > 0 {
			select {
			case done := <-doneCh:
				res = map[string]any{
					"completed": true,
					"record":    done.rec,
					"error":     errStr(done.err),
				}
			case <-time.After(time.Duration(waitSec) * time.Second):
				var latest models.BackupRecord
				s.Mgr.DB.Where("project_id = ?", proj.ID).Order("id DESC").First(&latest)
				res = map[string]any{
					"completed": false,
					"status":    "running",
					"record_id": latest.ID,
					"task_key":  fmt.Sprintf("backup-%d", latest.ID),
					"message":   "等待超时，备份仍在后台继续运行，可调用 get_task_logs 跟踪进度",
				}
			}
		} else {
			time.Sleep(150 * time.Millisecond)
			var latest models.BackupRecord
			s.Mgr.DB.Where("project_id = ?", proj.ID).Order("id DESC").First(&latest)
			res = map[string]any{
				"accepted":     true,
				"project_id":   proj.ID,
				"project_name": proj.Name,
				"record_id":    latest.ID,
				"task_key":     fmt.Sprintf("backup-%d", latest.ID),
			}
		}

	case "cancel_task":
		taskKey := argString(args, "task_key")
		if taskKey == "" {
			if rid := argInt(args, "record_id", 0); rid > 0 {
				taskKey = fmt.Sprintf("backup-%d", rid)
			}
		}
		if taskKey == "" {
			err = fmt.Errorf("请提供 task_key 或 record_id")
			break
		}
		ok := s.Mgr.CancelTask(taskKey)
		if !ok {
			err = fmt.Errorf("任务 %s 未在运行或已结束", taskKey)
			break
		}
		s.recordAudit(c, "mcp_cancel_task", taskKey, "cancelled via MCP")
		res = map[string]any{"ok": true, "task_key": taskKey}

	case "toggle_project":
		proj, pErr := s.findProjectByIDOrName(argInt(args, "project_id", 0), argString(args, "project_name"))
		if pErr != nil {
			err = pErr
			break
		}
		if _, exists := args["enabled"]; !exists {
			err = fmt.Errorf("缺少必填参数 enabled")
			break
		}
		enabled := argBool(args, "enabled")
		if uErr := s.Mgr.DB.Model(&models.Project{}).Where("id = ?", proj.ID).Update("enabled", enabled).Error; uErr != nil {
			err = uErr
			break
		}
		s.Mgr.Scheduler.Reload()
		s.recordAudit(c, "mcp_toggle_project", proj.Name, fmt.Sprintf("enabled=%v", enabled))
		res = map[string]any{"ok": true, "project_id": proj.ID, "project_name": proj.Name, "enabled": enabled}

	case "verify_backup_record":
		rid := argInt(args, "record_id", 0)
		if rid <= 0 {
			err = fmt.Errorf("请提供有效的 record_id")
			break
		}
		count, totalBytes, vErr := s.Mgr.VerifyBackup(ctx, uint(rid), argString(args, "passphrase"))
		if vErr != nil {
			err = vErr
			break
		}
		s.recordAudit(c, "mcp_verify_backup", fmt.Sprintf("%d", rid), fmt.Sprintf("entries=%d bytes=%d", count, totalBytes))
		res = map[string]any{"ok": true, "record_id": rid, "entry_count": count, "total_bytes": totalBytes}

	case "run_self_backup":
		s.recordAudit(c, "mcp_self_backup", "system", "triggered via MCP")
		var rec *models.BackupRecord
		rec, err = s.Mgr.RunSelfBackup(context.Background(), "mcp")
		if err == nil {
			res = map[string]any{"ok": true, "record": rec}
		}

	default:
		err = fmt.Errorf("unknown MCP tool: %s", name)
	}

	if err != nil {
		return mcpTextResult(map[string]any{"error": err.Error()}, true)
	}
	return mcpTextResult(res, false)
}

func (s *Server) readMCPResource(ctx context.Context, uri string) (map[string]any, error) {
	switch uri {
	case "dockvault://stats/overview":
		b, _ := json.MarshalIndent(s.buildOverviewData(ctx, 0, 30), "", "  ")
		return map[string]any{
			"contents": []map[string]any{
				{"uri": uri, "mimeType": "application/json", "text": string(b)},
			},
		}, nil
	case "dockvault://projects":
		b, _ := json.MarshalIndent(s.listProjectDTOs(false), "", "  ")
		return map[string]any{
			"contents": []map[string]any{
				{"uri": uri, "mimeType": "application/json", "text": string(b)},
			},
		}, nil
	default:
		return nil, fmt.Errorf("unknown resource URI: %s", uri)
	}
}

func (s *Server) listProjectDTOs(enabledOnly bool) []projectDTO {
	var list []models.Project
	q := s.Mgr.DB.Preload("Storage").Preload("Units", func(tx *gorm.DB) *gorm.DB {
		return tx.Order("sort_order ASC")
	}).Order("id ASC")
	if enabledOnly {
		q = q.Where("enabled = ?", true)
	}
	q.Find(&list)
	out := make([]projectDTO, 0, len(list))
	for _, p := range list {
		out = append(out, toProjectDTO(p))
	}
	return out
}

func (s *Server) findProjectByIDOrName(id int, name string) (*models.Project, error) {
	var proj models.Project
	if id > 0 {
		if err := s.Mgr.DB.First(&proj, id).Error; err != nil {
			return nil, fmt.Errorf("未找到 ID=%d 的备份项目", id)
		}
		return &proj, nil
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("请提供 project_id 或 project_name")
	}
	if err := s.Mgr.DB.Where("name = ?", name).First(&proj).Error; err == nil {
		return &proj, nil
	}
	if err := s.Mgr.DB.Where("LOWER(name) = LOWER(?)", name).First(&proj).Error; err == nil {
		return &proj, nil
	}
	return nil, fmt.Errorf("未找到名称为 %q 的备份项目", name)
}

func mcpTextResult(payload any, isError bool) map[string]any {
	b, _ := json.MarshalIndent(payload, "", "  ")
	return map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": string(b)},
		},
		"isError": isError,
	}
}

func argInt(m map[string]any, key string, def int) int {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return def
}

func argString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func argBool(m map[string]any, key string) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	b, _ := v.(bool)
	return b
}

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
