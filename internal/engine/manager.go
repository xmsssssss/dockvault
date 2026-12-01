package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"dockvault/internal/config"
	"dockvault/internal/crypto"
	"dockvault/internal/docker"
	"dockvault/internal/models"
	"dockvault/internal/notify"

	"gorm.io/gorm"
)

// MCPSettings configures external Model Context Protocol (MCP) access for AI agents.
type MCPSettings struct {
	Enabled    bool   `json:"enabled"`
	AllowWrite bool   `json:"allow_write"`
	Token      string `json:"token"`
}

// GenerateMCPToken returns a cryptographically random bearer token for MCP clients.
func GenerateMCPToken() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("dv_mcp_%d", time.Now().UnixNano())
	}
	return "dv_mcp_" + hex.EncodeToString(b)
}

// GlobalSettings represents mutable system settings stored in SQLite.
type GlobalSettings struct {
	ServerID             string        `json:"server_id"`
	SelfBackupEnabled    bool          `json:"self_backup_enabled"`
	SelfBackupStorageID  uint          `json:"self_backup_storage_id"`
	SelfBackupCron       string        `json:"self_backup_cron"`
	SelfBackupKeep       int           `json:"self_backup_keep"`
	MaxConcurrentBackups int           `json:"max_concurrent_backups"`
	MinFreeDiskMB        int64         `json:"min_free_disk_mb"`
	UploadRateLimitKB    int           `json:"upload_rate_limit_kb"`
	UploadRetries        int           `json:"upload_retries"`
	Notify               notify.Config `json:"notify"`
	MCP                  MCPSettings   `json:"mcp"`
}

// LogBroadcaster fans out live task logs to SSE subscribers and keeps an in-memory ring buffer.
type LogEntry struct {
	Seq  int
	Line string
}

type LogBroadcaster struct {
	mu      sync.RWMutex
	buffers map[string][]LogEntry
	nextSeq map[string]int
	subs    map[string]map[chan LogEntry]struct{}
}

func NewLogBroadcaster() *LogBroadcaster {
	return &LogBroadcaster{
		buffers: make(map[string][]LogEntry),
		nextSeq: make(map[string]int),
		subs:    make(map[string]map[chan LogEntry]struct{}),
	}
}

func (lb *LogBroadcaster) Append(taskKey, line string) {
	formatted := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), line)
	lb.mu.Lock()
	seq := lb.nextSeq[taskKey] + 1
	lb.nextSeq[taskKey] = seq
	entry := LogEntry{Seq: seq, Line: formatted}
	buf := append(lb.buffers[taskKey], entry)
	if len(buf) > 500 {
		buf = buf[len(buf)-500:]
	}
	lb.buffers[taskKey] = buf
	for ch := range lb.subs[taskKey] {
		select {
		case ch <- entry:
		default:
		}
	}
	lb.mu.Unlock()
}

func (lb *LogBroadcaster) GetHistory(taskKey string) []string {
	lb.mu.RLock()
	defer lb.mu.RUnlock()
	src := lb.buffers[taskKey]
	out := make([]string, len(src))
	for i, e := range src {
		out[i] = e.Line
	}
	return out
}

func (lb *LogBroadcaster) Subscribe(taskKey string) (<-chan LogEntry, func()) {
	return lb.SubscribeAfter(taskKey, 0)
}

func (lb *LogBroadcaster) SubscribeAfter(taskKey string, afterSeq int) (<-chan LogEntry, func()) {
	lb.mu.Lock()
	var history []LogEntry
	for _, e := range lb.buffers[taskKey] {
		if e.Seq > afterSeq {
			history = append(history, e)
		}
	}
	capSize := len(history) + 128
	ch := make(chan LogEntry, capSize)
	for _, e := range history {
		ch <- e
	}
	if lb.subs[taskKey] == nil {
		lb.subs[taskKey] = make(map[chan LogEntry]struct{})
	}
	lb.subs[taskKey][ch] = struct{}{}
	lb.mu.Unlock()

	unsub := func() {
		lb.mu.Lock()
		if m := lb.subs[taskKey]; m != nil {
			delete(m, ch)
			if len(m) == 0 {
				delete(lb.subs, taskKey)
			}
		}
		lb.mu.Unlock()
		close(ch)
	}
	return ch, unsub
}

// Manager coordinates backups, restores, concurrency locks, settings, and scheduling.
type Manager struct {
	Cfg       *config.Config
	DB        *gorm.DB
	Docker    *docker.Client
	Logs      *LogBroadcaster
	Scheduler *Scheduler

	semMu        sync.Mutex
	sem          chan struct{}
	projectLocks sync.Map // uint -> *sync.Mutex
	activeTasks  sync.Map // string -> context.CancelFunc
}

// RegisterTaskCancel stores a cancel function for an active running task.
func (m *Manager) RegisterTaskCancel(taskKey string, cancel context.CancelFunc) {
	m.activeTasks.Store(taskKey, cancel)
}

// UnregisterTaskCancel removes a finished task's cancel function.
func (m *Manager) UnregisterTaskCancel(taskKey string) {
	m.activeTasks.Delete(taskKey)
}

// CancelTask cancels an active backup or restore task by its taskKey.
func (m *Manager) CancelTask(taskKey string) bool {
	v, ok := m.activeTasks.Load(taskKey)
	if !ok {
		return false
	}
	if cancel, ok := v.(context.CancelFunc); ok {
		m.Logs.Append(taskKey, "WARN: 收到手动终止信号，正在停止任务并恢复容器状态...")
		cancel()
		return true
	}
	return false
}

// NewManager constructs the core Engine Manager.
func NewManager(cfg *config.Config, db *gorm.DB, dockerClient *docker.Client) *Manager {
	m := &Manager{
		Cfg:    cfg,
		DB:     db,
		Docker: dockerClient,
		Logs:   NewLogBroadcaster(),
		sem:    make(chan struct{}, cfg.MaxConcurrentBackups),
	}
	m.ensureDefaultSettings()
	m.Scheduler = NewScheduler(m)
	return m
}

func (m *Manager) acquireProjectLock(projectID uint) func() {
	v, _ := m.projectLocks.LoadOrStore(projectID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	if !mu.TryLock() {
		return nil
	}
	return func() { mu.Unlock() }
}

func (m *Manager) acquireSemaphore() {
	m.semMu.Lock()
	sem := m.sem
	m.semMu.Unlock()
	sem <- struct{}{}
}

func (m *Manager) releaseSemaphore() {
	m.semMu.Lock()
	sem := m.sem
	m.semMu.Unlock()
	<-sem
}

func (m *Manager) ensureDefaultSettings() {
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "server-01"
	}
	serverID := m.Cfg.ServerID
	if serverID == "" {
		serverID = hostname
	}
	var existing models.Setting
	if err := m.DB.First(&existing, "key = ?", "global_settings").Error; err != nil {
		def := GlobalSettings{
			ServerID:             serverID,
			SelfBackupEnabled:    false,
			SelfBackupCron:       "30 3 * * *",
			SelfBackupKeep:       7,
			MaxConcurrentBackups: m.Cfg.MaxConcurrentBackups,
			MinFreeDiskMB:        m.Cfg.MinFreeDiskMB,
			UploadRateLimitKB:    0,
			UploadRetries:        3,
		}
		_ = m.SaveSettings(def)
	} else if m.Cfg.ServerID != "" {
		s := m.GetSettings()
		if s.ServerID != m.Cfg.ServerID {
			s.ServerID = m.Cfg.ServerID
			_ = m.SaveSettings(s)
		}
	}
}

// GetSettings loads GlobalSettings from SQLite, decrypting sensitive notification fields.
func (m *Manager) GetSettings() GlobalSettings {
	var row models.Setting
	var s GlobalSettings
	if err := m.DB.First(&row, "key = ?", "global_settings").Error; err == nil && row.Value != "" {
		_ = json.Unmarshal([]byte(row.Value), &s)
	}
	if s.ServerID == "" {
		hostname, _ := os.Hostname()
		if hostname == "" {
			hostname = "server-01"
		}
		s.ServerID = hostname
	}
	if s.SelfBackupCron == "" {
		s.SelfBackupCron = "30 3 * * *"
	}
	if s.SelfBackupKeep <= 0 {
		s.SelfBackupKeep = 7
	}
	if s.MaxConcurrentBackups <= 0 {
		s.MaxConcurrentBackups = m.Cfg.MaxConcurrentBackups
	}
	if s.MinFreeDiskMB <= 0 {
		s.MinFreeDiskMB = m.Cfg.MinFreeDiskMB
	}
	if s.UploadRetries <= 0 {
		s.UploadRetries = 3
	}
	// Decrypt secrets stored encrypted with prefix "enc:"
	for _, ptr := range s.Notify.SecretPtrs() {
		*ptr = m.maybeDecrypt(*ptr)
	}
	s.MCP.Token = m.maybeDecrypt(s.MCP.Token)
	return s
}

// SaveSettings persists GlobalSettings and updates runtime scheduler/semaphore.
func (m *Manager) SaveSettings(s GlobalSettings) error {
	toStore := s
	toStore.ServerID = sanitizeSlug(toStore.ServerID)
	if toStore.ServerID == "" {
		toStore.ServerID = "server-01"
	}
	for _, ptr := range toStore.Notify.SecretPtrs() {
		if *ptr != "" && !strings.HasPrefix(*ptr, "enc:") {
			if enc, err := crypto.EncryptString(m.Cfg.MasterKey, *ptr); err == nil {
				*ptr = "enc:" + enc
			}
		}
	}
	if toStore.MCP.Token != "" && !strings.HasPrefix(toStore.MCP.Token, "enc:") {
		if enc, err := crypto.EncryptString(m.Cfg.MasterKey, toStore.MCP.Token); err == nil {
			toStore.MCP.Token = "enc:" + enc
		}
	}

	b, err := json.Marshal(toStore)
	if err != nil {
		return err
	}
	row := models.Setting{
		Key:       "global_settings",
		Value:     string(b),
		UpdatedAt: time.Now(),
	}
	if err := m.DB.Save(&row).Error; err != nil {
		return err
	}

	if s.MaxConcurrentBackups > 0 {
		m.semMu.Lock()
		m.sem = make(chan struct{}, s.MaxConcurrentBackups)
		m.semMu.Unlock()
	}
	if m.Scheduler != nil {
		m.Scheduler.Reload()
	}
	return nil
}

func (m *Manager) maybeDecrypt(val string) string {
	if strings.HasPrefix(val, "enc:") {
		if dec, err := crypto.DecryptString(m.Cfg.MasterKey, strings.TrimPrefix(val, "enc:")); err == nil {
			return dec
		}
	}
	return val
}

// FreeTempDiskMB returns available megabytes on the TempDir filesystem.
func (m *Manager) FreeTempDiskMB() int64 {
	mb, err := freeDiskMB(m.Cfg.TempDir)
	if err != nil {
		return -1
	}
	return mb
}

func sanitizeSlug(s string) string {
	s = strings.TrimSpace(s)
	replacer := strings.NewReplacer("/", "-", "\\", "-", " ", "_", "..", "_")
	return replacer.Replace(s)
}
