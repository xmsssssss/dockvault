package storage

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Local implements Provider backed by a local filesystem directory.
type Local struct {
	rootDir  string
	basePath string
}

// NewLocal creates a local filesystem storage provider.
func NewLocal(rootDir, basePath string) *Local {
	root := strings.TrimSpace(rootDir)
	if root == "" {
		root = "./data/local_storage"
	}
	return &Local{
		rootDir:  root,
		basePath: cleanRemotePath(basePath),
	}
}

func (l *Local) Type() string     { return "local" }
func (l *Local) BasePath() string { return l.basePath }

func (l *Local) resolve(remotePath string) string {
	cleaned := strings.TrimPrefix(cleanRemotePath(remotePath), "/")
	return filepath.Join(l.rootDir, filepath.FromSlash(cleaned))
}

func (l *Local) Test(_ context.Context) error {
	return os.MkdirAll(l.resolve(l.basePath), 0o755)
}

func (l *Local) MkdirAll(_ context.Context, remoteDir string) error {
	return os.MkdirAll(l.resolve(remoteDir), 0o755)
}

func (l *Local) UploadFile(ctx context.Context, localPath, remotePath string, opts UploadOptions) error {
	dstPath := l.resolve(remotePath)
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	src, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer dst.Close()

	reader := newThrottledReader(ctx, src, info.Size(), opts.RateLimitKB, opts.OnProgress)
	_, err = io.Copy(dst, reader)
	return err
}

func (l *Local) WriteBytes(_ context.Context, remotePath string, data []byte) error {
	dstPath := l.resolve(remotePath)
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dstPath, data, 0o644)
}

func (l *Local) DownloadFile(ctx context.Context, remotePath, localPath string, onProgress func(done, total int64)) error {
	srcPath := l.resolve(remotePath)
	info, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.Create(localPath)
	if err != nil {
		return err
	}
	defer dst.Close()
	reader := newThrottledReader(ctx, src, info.Size(), 0, onProgress)
	_, err = io.Copy(dst, reader)
	return err
}

func (l *Local) ReadBytes(_ context.Context, remotePath string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(l.resolve(remotePath))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if maxBytes > 0 {
		return io.ReadAll(io.LimitReader(f, maxBytes))
	}
	return io.ReadAll(f)
}

func (l *Local) List(_ context.Context, remoteDir string) ([]RemoteEntry, error) {
	target := cleanRemotePath(remoteDir)
	dirEntries, err := os.ReadDir(l.resolve(target))
	if err != nil {
		return nil, err
	}
	out := make([]RemoteEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		info, err := de.Info()
		if err != nil {
			continue
		}
		out = append(out, RemoteEntry{
			Name:     de.Name(),
			Path:     joinRemote(target, de.Name()),
			IsDir:    de.IsDir(),
			Size:     info.Size(),
			Modified: info.ModTime(),
		})
	}
	return out, nil
}

func (l *Local) Delete(_ context.Context, remotePath string) error {
	err := os.Remove(l.resolve(remotePath))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
