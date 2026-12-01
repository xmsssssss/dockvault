package storage

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestOpenListAPIMock(t *testing.T) {
	var mu sync.Mutex
	files := map[string][]byte{}
	dirs := map[string]bool{"/": true}
	srvURL := "http://openlist.mock"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]string{"token": "tok-123"},
			})
		case "/api/fs/mkdir":
			var body struct{ Path string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			dirs[body.Path] = true
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200})
		case "/api/fs/list":
			var body struct{ Path string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			ok := dirs[body.Path]
			var content []map[string]any
			if ok {
				for p, data := range files {
					content = append(content, map[string]any{
						"name":   filepath.Base(p),
						"size":   len(data),
						"is_dir": false,
					})
				}
			}
			mu.Unlock()
			if !ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "message": "not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]any{"content": content},
			})
		case "/api/fs/put":
			if r.Header.Get("Authorization") != "tok-123" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 401, "message": "unauthorized"})
				return
			}
			fp, _ := url.PathUnescape(r.Header.Get("File-Path"))
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			files[fp] = b
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200})
		case "/api/fs/get":
			var body struct{ Path string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"data": map[string]string{"raw_url": srvURL + "/dl?p=" + url.QueryEscape(body.Path)},
			})
		case "/dl":
			p := r.URL.Query().Get("p")
			mu.Lock()
			b, ok := files[p]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(b)
		case "/api/fs/remove":
			var body struct {
				Dir   string   `json:"dir"`
				Names []string `json:"names"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			for _, n := range body.Names {
				delete(files, body.Dir+"/"+n)
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200})
		}
	})

	prov := NewOpenListAPI(srvURL, "admin", "pass", "", "/backups", false)
	prov.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Result(), nil
	})
	ctx := context.Background()
	if err := prov.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}

	tmp := t.TempDir()
	localFile := filepath.Join(tmp, "sample.tar.zst")
	_ = os.WriteFile(localFile, []byte("archive-bytes"), 0o644)

	remoteFile := "/backups/node1/proj/sample.tar.zst"
	if err := prov.UploadFile(ctx, localFile, remoteFile, UploadOptions{MaxRetries: 2}); err != nil {
		t.Fatalf("UploadFile: %v", err)
	}

	gotBytes, err := prov.ReadBytes(ctx, remoteFile, 1024)
	if err != nil || string(gotBytes) != "archive-bytes" {
		t.Fatalf("ReadBytes mismatch: %q err=%v", string(gotBytes), err)
	}

	if err := prov.Delete(ctx, remoteFile); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := files[remoteFile]; ok {
		t.Fatal("expected remote file to be deleted")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
