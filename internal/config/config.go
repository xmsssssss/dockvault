package config

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Config holds runtime configuration loaded from environment variables and persisted secrets.
type Config struct {
	Port                 string
	DataDir              string
	TempDir              string
	ServerID             string
	AdminUser            string
	AdminPass            string
	MasterKey            []byte
	DockerHost           string
	HelperImage          string
	MaxConcurrentBackups int
	MinFreeDiskMB        int64
}

// Load reads environment variables, ensures working directories exist, and loads or creates the master key.
func Load() (*Config, error) {
	dataDir := getEnv("DATA_DIR", "./data")
	tempDir := getEnv("TEMP_DIR", "./tmp")

	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		return nil, err
	}

	masterKey, err := loadOrCreateMasterKey(dataDir, os.Getenv("MASTER_KEY"))
	if err != nil {
		return nil, err
	}

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "server-01"
	}

	defaultDockerHost := "unix:///var/run/docker.sock"
	if runtime.GOOS == "windows" {
		defaultDockerHost = "npipe:////./pipe/docker_engine"
	}

	maxConc := getEnvInt("MAX_CONCURRENT_BACKUPS", 2)
	if maxConc < 1 {
		maxConc = 1
	}

	minDisk := int64(getEnvInt("MIN_FREE_DISK_MB", 512))
	if minDisk < 64 {
		minDisk = 64
	}

	return &Config{
		Port:                 getEnv("PORT", "8090"),
		DataDir:              dataDir,
		TempDir:              tempDir,
		ServerID:             strings.TrimSpace(os.Getenv("SERVER_ID")),
		AdminUser:            strings.TrimSpace(os.Getenv("ADMIN_USER")),
		AdminPass:            os.Getenv("ADMIN_PASS"),
		MasterKey:            masterKey,
		DockerHost:           getEnv("DOCKER_HOST", defaultDockerHost),
		HelperImage:          getEnv("HELPER_IMAGE", "alpine:3.20"),
		MaxConcurrentBackups: maxConc,
		MinFreeDiskMB:        minDisk,
	}, nil
}

func loadOrCreateMasterKey(dataDir, envKey string) ([]byte, error) {
	envKey = strings.TrimSpace(envKey)
	if envKey != "" {
		if decoded, err := hex.DecodeString(envKey); err == nil && len(decoded) >= 32 {
			return decoded[:32], nil
		}
		key := make([]byte, 32)
		copy(key, []byte(envKey))
		return key, nil
	}

	keyPath := filepath.Join(dataDir, ".master.key")
	if raw, err := os.ReadFile(keyPath); err == nil {
		decoded, err := hex.DecodeString(strings.TrimSpace(string(raw)))
		if err == nil && len(decoded) == 32 {
			return decoded, nil
		}
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)), 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func getEnv(key, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(val)
	if err != nil {
		return fallback
	}
	return parsed
}
