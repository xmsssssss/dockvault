package models

import "time"

// User represents an administrator account.
type User struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	Username     string    `gorm:"uniqueIndex;size:64;not null" json:"username"`
	PasswordHash string    `gorm:"not null" json:"-"`
	TOTPSecret   string    `gorm:"size:255" json:"-"`
	TOTPEnabled  bool      `gorm:"default:false" json:"totp_enabled"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Setting stores global key-value configuration in SQLite.
type Setting struct {
	Key       string    `gorm:"primaryKey;size:128" json:"key"`
	Value     string    `gorm:"type:text" json:"value"`
	UpdatedAt time.Time `json:"updated_at"`
}

// StorageTarget defines a remote OpenList/WebDAV or local storage backend.
type StorageTarget struct {
	ID            uint      `gorm:"primaryKey" json:"id"`
	Name          string    `gorm:"uniqueIndex;size:128;not null" json:"name"`
	Type          string    `gorm:"size:32;not null" json:"type"` // openlist_api | webdav | local
	Endpoint      string    `gorm:"size:512" json:"endpoint"`
	Username      string    `gorm:"size:128" json:"username"`
	PasswordEnc   string    `gorm:"type:text" json:"-"`
	TokenEnc      string    `gorm:"type:text" json:"-"`
	BasePath      string    `gorm:"size:512;default:'/backups'" json:"base_path"`
	SkipTLSVerify bool      `gorm:"default:false" json:"skip_tls_verify"`
	IsDefault     bool      `gorm:"default:false" json:"is_default"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Project represents a scheduled backup job grouping cooperating containers, DBs, and folders.
type Project struct {
	ID                uint          `gorm:"primaryKey" json:"id"`
	Name              string        `gorm:"uniqueIndex;size:128;not null" json:"name"`
	Description       string        `gorm:"size:512" json:"description"`
	Enabled           bool          `gorm:"default:true" json:"enabled"`
	CronExpr          string        `gorm:"size:64;not null" json:"cron_expr"`
	StorageID         uint          `gorm:"not null" json:"storage_id"`
	Storage           *StorageTarget `gorm:"foreignKey:StorageID" json:"storage,omitempty"`
	Compression       string        `gorm:"size:16;default:'zstd'" json:"compression"` // zstd | gzip
	EncryptionEnabled bool          `gorm:"default:false" json:"encryption_enabled"`
	EncryptionPassEnc string        `gorm:"type:text" json:"-"`
	OrchestrationMode string        `gorm:"size:32;default:'hot'" json:"orchestration_mode"` // hot | cold_stop | pause
	RetentionCount    int           `gorm:"default:10" json:"retention_count"`               // 0 = unlimited
	LocalKeepCount    int           `gorm:"default:0" json:"local_keep_count"`
	SkipIfUnchanged   bool          `gorm:"default:false" json:"skip_if_unchanged"`
	UploadRateLimitKB int           `gorm:"default:0" json:"upload_rate_limit_kb"`
	PreHookCmd        string        `gorm:"type:text" json:"pre_hook_cmd"`
	PostHookCmd       string        `gorm:"type:text" json:"post_hook_cmd"`
	NotifyPolicy      string        `gorm:"size:32;default:'fail_only'" json:"notify_policy"` // inherit | fail_only | always | none
	LastFingerprint   string        `gorm:"size:128" json:"last_fingerprint"`
	LastStatus        string        `gorm:"size:32" json:"last_status"`
	LastRunAt         *time.Time    `json:"last_run_at"`
	NextRunAt         *time.Time    `json:"next_run_at"`
	Units             []ProjectUnit `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"units"`
	CreatedAt         time.Time     `json:"created_at"`
	UpdatedAt         time.Time     `json:"updated_at"`
}

// ProjectUnit defines one data source (host folder, volume, container mounts, or DB dump) in a project.
type ProjectUnit struct {
	ID              uint      `gorm:"primaryKey" json:"id"`
	ProjectID       uint      `gorm:"index;not null" json:"project_id"`
	SortOrder       int       `gorm:"default:0" json:"sort_order"`
	Name            string    `gorm:"size:128;not null" json:"name"`
	UnitType        string    `gorm:"size:32;not null" json:"unit_type"` // host_path | docker_volume | container_mounts | db_mysql | db_postgres | db_redis | db_mongo | db_sqlite
	SourcePath      string    `gorm:"size:512" json:"source_path"`
	ContainerID     string    `gorm:"size:128" json:"container_id"`
	ContainerName   string    `gorm:"size:128" json:"container_name"`
	ExcludePatterns string    `gorm:"type:text" json:"exclude_patterns"` // newline-separated patterns
	DBName          string    `gorm:"size:128" json:"db_name"`
	DBUser          string    `gorm:"size:128" json:"db_user"`
	DBPassEnc       string    `gorm:"type:text" json:"-"`
	DBHost          string    `gorm:"size:128" json:"db_host"`
	DBPort          int       `gorm:"default:0" json:"db_port"`
	DBExtraArgs     string    `gorm:"size:512" json:"db_extra_args"`
	StopOrder       int       `gorm:"default:0" json:"stop_order"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// BackupRecord captures execution metrics, remote archive location, and verification status.
type BackupRecord struct {
	ID               uint       `gorm:"primaryKey" json:"id"`
	ProjectID        uint       `gorm:"index;not null" json:"project_id"`
	ProjectName      string     `gorm:"size:128;index" json:"project_name"`
	ServerID         string     `gorm:"size:128;index" json:"server_id"`
	StorageID        uint       `json:"storage_id"`
	TriggerType      string     `gorm:"size:32" json:"trigger_type"` // cron | manual | self
	Status           string     `gorm:"size:32;index" json:"status"` // running | success | failed | skipped
	StartedAt        time.Time  `gorm:"index" json:"started_at"`
	FinishedAt       *time.Time `json:"finished_at"`
	DurationMs       int64      `json:"duration_ms"`
	OriginalSize     int64      `json:"original_size"`
	ArchiveSize      int64      `json:"archive_size"`
	CompressionRatio float64    `json:"compression_ratio"`
	RemotePath       string     `gorm:"size:512" json:"remote_path"`
	ManifestPath     string     `gorm:"size:512" json:"manifest_path"`
	LocalPath        string     `gorm:"size:512" json:"local_path"`
	SHA256           string     `gorm:"size:128" json:"sha256"`
	Encrypted        bool       `gorm:"default:false" json:"encrypted"`
	Verified         bool       `gorm:"default:false" json:"verified"`
	VerifiedAt       *time.Time `json:"verified_at"`
	Fingerprint      string     `gorm:"size:128" json:"fingerprint"`
	ErrorMessage     string     `gorm:"type:text" json:"error_message"`
	LogSummary       string     `gorm:"type:text" json:"log_summary"`
	Pruned           bool       `gorm:"default:false;index" json:"pruned"`
	CreatedAt        time.Time  `json:"created_at"`
}

// AuditLog tracks security-relevant user actions.
type AuditLog struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Username  string    `gorm:"size:64;index" json:"username"`
	Action    string    `gorm:"size:64;index" json:"action"`
	Target    string    `gorm:"size:256" json:"target"`
	Detail    string    `gorm:"type:text" json:"detail"`
	IP        string    `gorm:"size:64" json:"ip"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
}
