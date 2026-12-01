package storage

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

// WebDAV implements Provider using standard WebDAV HTTP methods (compatible with OpenList /dav/).
type WebDAV struct {
	endpoint string
	username string
	password string
	basePath string
	client   *http.Client
}

// NewWebDAV creates a WebDAV storage provider.
func NewWebDAV(endpoint, username, password, basePath string, skipTLS bool) *WebDAV {
	return &WebDAV{
		endpoint: strings.TrimRight(strings.TrimSpace(endpoint), "/"),
		username: username,
		password: password,
		basePath: cleanRemotePath(basePath),
		client:   newHTTPClient(skipTLS, 0),
	}
}

func (w *WebDAV) Type() string     { return "webdav" }
func (w *WebDAV) BasePath() string { return w.basePath }

func (w *WebDAV) buildURL(remotePath string) string {
	cleaned := cleanRemotePath(remotePath)
	segs := strings.Split(strings.TrimPrefix(cleaned, "/"), "/")
	encoded := make([]string, 0, len(segs))
	for _, s := range segs {
		if s != "" {
			encoded = append(encoded, url.PathEscape(s))
		}
	}
	if len(encoded) == 0 {
		return w.endpoint + "/"
	}
	return w.endpoint + "/" + strings.Join(encoded, "/")
}

func (w *WebDAV) newReq(ctx context.Context, method, remotePath string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, w.buildURL(remotePath), body)
	if err != nil {
		return nil, err
	}
	if w.username != "" || w.password != "" {
		req.SetBasicAuth(w.username, w.password)
	}
	return req, nil
}

func (w *WebDAV) Test(ctx context.Context) error {
	return w.MkdirAll(ctx, w.basePath)
}

func (w *WebDAV) MkdirAll(ctx context.Context, remoteDir string) error {
	target := cleanRemotePath(remoteDir)
	if target == "/" {
		return nil
	}
	parts := strings.Split(strings.Trim(target, "/"), "/")
	cur := ""
	client := &http.Client{Transport: w.client.Transport, Timeout: 20 * time.Second}
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		cur += "/" + seg
		req, err := w.newReq(ctx, "MKCOL", cur+"/", nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		// 201 Created, 405 Method Not Allowed (already exists), 301/302/409
		if resp.StatusCode >= 400 && resp.StatusCode != http.StatusMethodNotAllowed {
			// Double check via PROPFIND Depth: 0
			checkReq, _ := w.newReq(ctx, "PROPFIND", cur+"/", nil)
			checkReq.Header.Set("Depth", "0")
			if checkResp, cErr := client.Do(checkReq); cErr == nil {
				_ = checkResp.Body.Close()
				if checkResp.StatusCode < 300 {
					continue
				}
			}
			return fmt.Errorf("webdav MKCOL %s failed with status %d", cur, resp.StatusCode)
		}
	}
	return nil
}

func (w *WebDAV) UploadFile(ctx context.Context, localPath, remotePath string, opts UploadOptions) error {
	fullRemote := cleanRemotePath(remotePath)
	if err := w.MkdirAll(ctx, path.Dir(fullRemote)); err != nil {
		return err
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	retries := opts.MaxRetries
	if retries <= 0 {
		retries = 3
	}
	return withRetry(ctx, retries, func(_ int) error {
		f, err := os.Open(localPath)
		if err != nil {
			return err
		}
		defer f.Close()

		reader := newThrottledReader(ctx, f, info.Size(), opts.RateLimitKB, opts.OnProgress)
		req, err := w.newReq(ctx, http.MethodPut, fullRemote, reader)
		if err != nil {
			return err
		}
		req.ContentLength = info.Size()
		resp, err := w.client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return fmt.Errorf("webdav PUT failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
		}
		return nil
	})
}

func (w *WebDAV) WriteBytes(ctx context.Context, remotePath string, data []byte) error {
	fullRemote := cleanRemotePath(remotePath)
	if err := w.MkdirAll(ctx, path.Dir(fullRemote)); err != nil {
		return err
	}
	req, err := w.newReq(ctx, http.MethodPut, fullRemote, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(data))
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webdav write failed (%d)", resp.StatusCode)
	}
	return nil
}

func (w *WebDAV) DownloadFile(ctx context.Context, remotePath, localPath string, onProgress func(done, total int64)) error {
	req, err := w.newReq(ctx, http.MethodGet, remotePath, nil)
	if err != nil {
		return err
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webdav GET failed (%d)", resp.StatusCode)
	}
	out, err := os.Create(localPath)
	if err != nil {
		return err
	}
	defer out.Close()
	reader := newThrottledReader(ctx, resp.Body, resp.ContentLength, 0, onProgress)
	_, err = io.Copy(out, reader)
	return err
}

func (w *WebDAV) ReadBytes(ctx context.Context, remotePath string, maxBytes int64) ([]byte, error) {
	req, err := w.newReq(ctx, http.MethodGet, remotePath, nil)
	if err != nil {
		return nil, err
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("webdav GET failed (%d)", resp.StatusCode)
	}
	if maxBytes > 0 {
		return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	}
	return io.ReadAll(resp.Body)
}

type davMultistatus struct {
	Responses []struct {
		Href     string `xml:"href"`
		Propstat []struct {
			Prop struct {
				DisplayName   string `xml:"displayname"`
				ContentLength int64  `xml:"getcontentlength"`
				LastModified  string `xml:"getlastmodified"`
				ResourceType  struct {
					Collection *struct{} `xml:"collection"`
				} `xml:"resourcetype"`
			} `xml:"prop"`
		} `xml:"propstat"`
	} `xml:"response"`
}

func (w *WebDAV) List(ctx context.Context, remoteDir string) ([]RemoteEntry, error) {
	target := cleanRemotePath(remoteDir)
	req, err := w.newReq(ctx, "PROPFIND", target+"/", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Depth", "1")
	client := &http.Client{Transport: w.client.Transport, Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("webdav PROPFIND failed (%d)", resp.StatusCode)
	}

	var ms davMultistatus
	if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
		return nil, err
	}

	endpointURL, _ := url.Parse(w.endpoint)
	prefixPath := ""
	if endpointURL != nil {
		prefixPath = strings.TrimRight(endpointURL.Path, "/")
	}

	entries := make([]RemoteEntry, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		hrefPath := r.Href
		if parsed, err := url.Parse(r.Href); err == nil {
			hrefPath = parsed.Path
		}
		decoded, err := url.PathUnescape(hrefPath)
		if err == nil {
			hrefPath = decoded
		}
		if prefixPath != "" && strings.HasPrefix(hrefPath, prefixPath) {
			hrefPath = strings.TrimPrefix(hrefPath, prefixPath)
		}
		cleanedHref := cleanRemotePath(hrefPath)
		if cleanedHref == target {
			continue // skip self
		}
		var isDir bool
		var size int64
		var modTime time.Time
		if len(r.Propstat) > 0 {
			prop := r.Propstat[0].Prop
			isDir = prop.ResourceType.Collection != nil || strings.HasSuffix(r.Href, "/")
			size = prop.ContentLength
			if prop.LastModified != "" {
				if t, err := time.Parse(time.RFC1123, prop.LastModified); err == nil {
					modTime = t
				} else if t, err := time.Parse(time.RFC1123Z, prop.LastModified); err == nil {
					modTime = t
				}
			}
		}
		entries = append(entries, RemoteEntry{
			Name:     path.Base(cleanedHref),
			Path:     cleanedHref,
			IsDir:    isDir,
			Size:     size,
			Modified: modTime,
		})
	}
	return entries, nil
}

func (w *WebDAV) Delete(ctx context.Context, remotePath string) error {
	req, err := w.newReq(ctx, http.MethodDelete, remotePath, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Transport: w.client.Transport, Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("webdav DELETE failed (%d)", resp.StatusCode)
	}
	return nil
}
