package storage

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"path"
	"strings"
	"time"

	"dockvault/internal/crypto"
	"dockvault/internal/models"
)

// RemoteEntry describes a file or folder in a storage target.
type RemoteEntry struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	IsDir    bool      `json:"is_dir"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// UploadOptions configures retries, bandwidth cap, and progress callbacks.
type UploadOptions struct {
	RateLimitKB int
	MaxRetries  int
	OnProgress  func(written, total int64)
	OnRetry     func(attempt int, wait time.Duration, err error)
}

// Provider is the unified interface for OpenList API, WebDAV, and local storage targets.
type Provider interface {
	Type() string
	BasePath() string
	Test(ctx context.Context) error
	MkdirAll(ctx context.Context, remoteDir string) error
	UploadFile(ctx context.Context, localPath, remotePath string, opts UploadOptions) error
	DownloadFile(ctx context.Context, remotePath, localPath string, onProgress func(done, total int64)) error
	ReadBytes(ctx context.Context, remotePath string, maxBytes int64) ([]byte, error)
	WriteBytes(ctx context.Context, remotePath string, data []byte) error
	List(ctx context.Context, remoteDir string) ([]RemoteEntry, error)
	Delete(ctx context.Context, remotePath string) error
}

// NewProvider constructs a storage Provider from a persisted StorageTarget model.
func NewProvider(target *models.StorageTarget, masterKey []byte) (Provider, error) {
	if target == nil {
		return nil, errors.New("storage target is nil")
	}
	password, err := crypto.DecryptString(masterKey, target.PasswordEnc)
	if err != nil {
		return nil, err
	}
	cachedToken, _ := crypto.DecryptString(masterKey, target.TokenEnc)
	basePath := cleanRemotePath(target.BasePath)
	if basePath == "" || basePath == "/" {
		basePath = "/backups"
	}

	switch target.Type {
	case "openlist_api":
		return NewOpenListAPI(target.Endpoint, target.Username, password, cachedToken, basePath, target.SkipTLSVerify), nil
	case "webdav":
		return NewWebDAV(target.Endpoint, target.Username, password, basePath, target.SkipTLSVerify), nil
	case "local":
		return NewLocal(target.Endpoint, basePath), nil
	default:
		return nil, errors.New("unsupported storage type: " + target.Type)
	}
}

func newHTTPClient(skipTLS bool, timeout time.Duration) *http.Client {
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: skipTLS}, //nolint:gosec
		ExpectContinueTimeout: 2 * time.Second,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
}

func cleanRemotePath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if p == "" {
		return "/"
	}
	cleaned := path.Clean("/" + p)
	return cleaned
}

func joinRemote(base, rel string) string {
	b := cleanRemotePath(base)
	r := strings.TrimPrefix(cleanRemotePath(rel), "/")
	if r == "" {
		return b
	}
	return path.Clean(b + "/" + r)
}

// withRetry retries transient upload/network operations with exponential backoff.
func withRetry(ctx context.Context, maxRetries int, fn func(attempt int) error) error {
	return withRetryNotify(ctx, maxRetries, nil, fn)
}

func withRetryNotify(ctx context.Context, maxRetries int, onRetry func(attempt int, wait time.Duration, err error), fn func(attempt int) error) error {
	if maxRetries < 1 {
		maxRetries = 1
	}
	var lastErr error
	for i := 0; i < maxRetries; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := fn(i + 1); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if i < maxRetries-1 {
			wait := time.Duration(1<<i) * 5 * time.Second
			if wait > 60*time.Second {
				wait = 60 * time.Second
			}
			if onRetry != nil {
				onRetry(i+1, wait, lastErr)
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	return lastErr
}

// throttledReader enforces a KB/s upload limit and emits progress callbacks.
type throttledReader struct {
	ctx        context.Context
	r          io.Reader
	total      int64
	readBytes  int64
	bytesPerMs float64
	start      time.Time
	lastReport time.Time
	onProgress func(written, total int64)
}

func newThrottledReader(ctx context.Context, r io.Reader, total int64, rateLimitKB int, onProgress func(written, total int64)) *throttledReader {
	var bytesPerMs float64
	if rateLimitKB > 0 {
		bytesPerMs = float64(rateLimitKB*1024) / 1000.0
	}
	now := time.Now()
	return &throttledReader{
		ctx:        ctx,
		r:          r,
		total:      total,
		bytesPerMs: bytesPerMs,
		start:      now,
		lastReport: now,
		onProgress: onProgress,
	}
}

func (t *throttledReader) Read(p []byte) (int, error) {
	if t.ctx.Err() != nil {
		return 0, t.ctx.Err()
	}
	if t.bytesPerMs > 0 && len(p) > 64*1024 {
		p = p[:64*1024]
	}
	n, err := t.r.Read(p)
	if n > 0 {
		t.readBytes += int64(n)
		if t.bytesPerMs > 0 {
			expectedMs := float64(t.readBytes) / t.bytesPerMs
			elapsedMs := float64(time.Since(t.start).Milliseconds())
			if expectedMs > elapsedMs+5 {
				sleepDur := time.Duration(expectedMs-elapsedMs) * time.Millisecond
				timer := time.NewTimer(sleepDur)
				select {
				case <-t.ctx.Done():
					timer.Stop()
					return n, t.ctx.Err()
				case <-timer.C:
				}
			}
		}
		if t.onProgress != nil && (time.Since(t.lastReport) > 500*time.Millisecond || t.readBytes == t.total) {
			t.lastReport = time.Now()
			t.onProgress(t.readBytes, t.total)
		}
	}
	return n, err
}
