package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"
)

// OpenListAPI implements Provider for OpenList / AList v3 REST APIs.
type OpenListAPI struct {
	endpoint string
	username string
	password string
	basePath string
	client   *http.Client
	mu       sync.Mutex
	token    string
}

// NewOpenListAPI creates an OpenList REST API storage provider.
func NewOpenListAPI(endpoint, username, password, cachedToken, basePath string, skipTLS bool) *OpenListAPI {
	return &OpenListAPI{
		endpoint: strings.TrimRight(strings.TrimSpace(endpoint), "/"),
		username: username,
		password: password,
		token:    cachedToken,
		basePath: cleanRemotePath(basePath),
		client:   newHTTPClient(skipTLS, 0),
	}
}

func (o *OpenListAPI) Type() string     { return "openlist_api" }
func (o *OpenListAPI) BasePath() string { return o.basePath }

type openListResp struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (o *OpenListAPI) login(ctx context.Context) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	payload, _ := json.Marshal(map[string]string{
		"username": o.username,
		"password": o.password,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.endpoint+"/api/auth/login", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Transport: o.client.Transport, Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var out openListResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("openlist login decode: %w", err)
	}
	if out.Code != 200 {
		return "", fmt.Errorf("openlist login failed (%d): %s", out.Code, out.Message)
	}
	var data struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(out.Data, &data); err != nil || data.Token == "" {
		return "", errors.New("openlist login returned empty token")
	}
	o.token = data.Token
	return o.token, nil
}

func (o *OpenListAPI) ensureToken(ctx context.Context) (string, error) {
	o.mu.Lock()
	tok := o.token
	o.mu.Unlock()
	if tok != "" {
		return tok, nil
	}
	return o.login(ctx)
}

func (o *OpenListAPI) doJSON(ctx context.Context, method, apiPath string, body any) (json.RawMessage, error) {
	tok, err := o.ensureToken(ctx)
	if err != nil {
		return nil, err
	}
	var reqBody []byte
	if body != nil {
		reqBody, _ = json.Marshal(body)
	}

	call := func(token string) (*openListResp, int, error) {
		var r io.Reader
		if reqBody != nil {
			r = bytes.NewReader(reqBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, o.endpoint+apiPath, r)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Authorization", token)
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Transport: o.client.Transport, Timeout: 30 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		var out openListResp
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return nil, resp.StatusCode, err
		}
		return &out, resp.StatusCode, nil
	}

	out, status, err := call(tok)
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized || out.Code == 401 {
		tok, err = o.login(ctx)
		if err != nil {
			return nil, err
		}
		out, _, err = call(tok)
		if err != nil {
			return nil, err
		}
	}
	if out.Code != 200 {
		return nil, fmt.Errorf("openlist %s error (%d): %s", apiPath, out.Code, out.Message)
	}
	return out.Data, nil
}

func (o *OpenListAPI) Test(ctx context.Context) error {
	if _, err := o.login(ctx); err != nil {
		return err
	}
	return o.MkdirAll(ctx, o.basePath)
}

func (o *OpenListAPI) MkdirAll(ctx context.Context, remoteDir string) error {
	target := cleanRemotePath(remoteDir)
	if target == "/" {
		return nil
	}
	// Check if already exists via list
	if _, err := o.doJSON(ctx, http.MethodPost, "/api/fs/list", map[string]any{
		"path":     target,
		"page":     1,
		"per_page": 1,
		"refresh":  false,
	}); err == nil {
		return nil
	}

	parts := strings.Split(strings.Trim(target, "/"), "/")
	cur := ""
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		cur += "/" + seg
		_, err := o.doJSON(ctx, http.MethodPost, "/api/fs/mkdir", map[string]string{
			"path": cur,
		})
		if err != nil && !strings.Contains(strings.ToLower(err.Error()), "exist") {
			// Verify whether the directory actually exists before failing
			if _, listErr := o.doJSON(ctx, http.MethodPost, "/api/fs/list", map[string]any{
				"path":     cur,
				"page":     1,
				"per_page": 1,
			}); listErr != nil {
				return err
			}
		}
	}
	return nil
}

func (o *OpenListAPI) UploadFile(ctx context.Context, localPath, remotePath string, opts UploadOptions) error {
	fullRemote := cleanRemotePath(remotePath)
	if err := o.MkdirAll(ctx, path.Dir(fullRemote)); err != nil {
		return fmt.Errorf("ensure remote dir: %w", err)
	}

	info, err := os.Stat(localPath)
	if err != nil {
		return err
	}

	retries := opts.MaxRetries
	if retries <= 0 {
		retries = 3
	}

	return withRetryNotify(ctx, retries, opts.OnRetry, func(_ int) error {
		f, err := os.Open(localPath)
		if err != nil {
			return err
		}
		defer f.Close()

		reader := newThrottledReader(ctx, f, info.Size(), opts.RateLimitKB, opts.OnProgress)
		return o.putStreamOnce(ctx, fullRemote, reader, info.Size())
	})
}

func (o *OpenListAPI) WriteBytes(ctx context.Context, remotePath string, data []byte) error {
	fullRemote := cleanRemotePath(remotePath)
	if err := o.MkdirAll(ctx, path.Dir(fullRemote)); err != nil {
		return err
	}
	size := int64(len(data))
	return withRetry(ctx, 2, func(_ int) error {
		return o.putStreamOnce(ctx, fullRemote, bytes.NewReader(data), size)
	})
}

func (o *OpenListAPI) putStreamOnce(ctx context.Context, fullRemote string, body io.Reader, size int64) error {
	tok, err := o.ensureToken(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, o.endpoint+"/api/fs/put", body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Authorization", tok)
	req.Header.Set("File-Path", url.PathEscape(fullRemote))
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := o.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var out openListResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return fmt.Errorf("openlist upload decode (status %d): %w", resp.StatusCode, err)
	}
	if out.Code == 401 || resp.StatusCode == http.StatusUnauthorized {
		_, _ = o.login(ctx)
		return fmt.Errorf("openlist token expired")
	}
	if out.Code != 200 {
		// OpenList cloud drivers (e.g. Tianyi Cloud 189) may throw a post-commit timestamp
		// parsing error after the upload already succeeded on the remote backend.
		if isOpenListPostUploadQuirk(out.Message) && o.verifyRemoteFileSize(ctx, fullRemote, size) {
			return nil
		}
		return fmt.Errorf("openlist upload failed (%d): %s", out.Code, out.Message)
	}
	return nil
}

func isOpenListPostUploadQuirk(msg string) bool {
	return strings.Contains(msg, "parsing time")
}

func (o *OpenListAPI) verifyRemoteFileSize(ctx context.Context, fullRemote string, expectedSize int64) bool {
	dir := path.Dir(fullRemote)
	base := path.Base(fullRemote)
	for attempt := 0; attempt < 2; attempt++ {
		if entries, err := o.List(ctx, dir); err == nil {
			for _, entry := range entries {
				if !entry.IsDir && entry.Name == base && entry.Size == expectedSize {
					return true
				}
			}
		}
		if attempt == 0 {
			timer := time.NewTimer(1500 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return false
			case <-timer.C:
			}
		}
	}
	return false
}

func (o *OpenListAPI) getDownloadURL(ctx context.Context, remotePath string) (string, bool, error) {
	fullRemote := cleanRemotePath(remotePath)
	raw, err := o.doJSON(ctx, http.MethodPost, "/api/fs/get", map[string]any{
		"path":     fullRemote,
		"password": "",
	})
	if err != nil {
		return "", false, err
	}
	var info struct {
		RawURL string `json:"raw_url"`
		Sign   string `json:"sign"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return "", false, err
	}
	if info.RawURL != "" {
		if strings.HasPrefix(info.RawURL, "/") {
			return o.endpoint + info.RawURL, true, nil
		}
		return info.RawURL, false, nil
	}
	dl := o.endpoint + "/d" + fullRemote
	if info.Sign != "" {
		dl += "?sign=" + url.QueryEscape(info.Sign)
	}
	return dl, true, nil
}

func (o *OpenListAPI) DownloadFile(ctx context.Context, remotePath, localPath string, onProgress func(done, total int64)) error {
	dlURL, needAuth, err := o.getDownloadURL(ctx, remotePath)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return err
	}
	if needAuth {
		if tok, err := o.ensureToken(ctx); err == nil {
			req.Header.Set("Authorization", tok)
		}
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("download failed with status %d", resp.StatusCode)
	}

	out, err := os.Create(localPath)
	if err != nil {
		return err
	}
	defer out.Close()

	reader := newThrottledReader(ctx, resp.Body, resp.ContentLength, 0, onProgress)
	if _, err := io.Copy(out, reader); err != nil {
		return err
	}
	return nil
}

func (o *OpenListAPI) ReadBytes(ctx context.Context, remotePath string, maxBytes int64) ([]byte, error) {
	dlURL, needAuth, err := o.getDownloadURL(ctx, remotePath)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return nil, err
	}
	if needAuth {
		if tok, err := o.ensureToken(ctx); err == nil {
			req.Header.Set("Authorization", tok)
		}
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("read failed with status %d", resp.StatusCode)
	}
	if maxBytes > 0 {
		return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	}
	return io.ReadAll(resp.Body)
}

func (o *OpenListAPI) List(ctx context.Context, remoteDir string) ([]RemoteEntry, error) {
	target := cleanRemotePath(remoteDir)
	raw, err := o.doJSON(ctx, http.MethodPost, "/api/fs/list", map[string]any{
		"path":     target,
		"password": "",
		"page":     1,
		"per_page": 0,
		"refresh":  true,
	})
	if err != nil {
		return nil, err
	}
	var data struct {
		Content []struct {
			Name     string    `json:"name"`
			Size     int64     `json:"size"`
			IsDir    bool      `json:"is_dir"`
			Modified time.Time `json:"modified"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	entries := make([]RemoteEntry, 0, len(data.Content))
	for _, item := range data.Content {
		entries = append(entries, RemoteEntry{
			Name:     item.Name,
			Path:     joinRemote(target, item.Name),
			IsDir:    item.IsDir,
			Size:     item.Size,
			Modified: item.Modified,
		})
	}
	return entries, nil
}

func (o *OpenListAPI) Delete(ctx context.Context, remotePath string) error {
	target := cleanRemotePath(remotePath)
	dir := path.Dir(target)
	name := path.Base(target)
	_, err := o.doJSON(ctx, http.MethodPost, "/api/fs/remove", map[string]any{
		"dir":   dir,
		"names": []string{name},
	})
	return err
}
