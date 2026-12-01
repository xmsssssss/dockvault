package docker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// PutContainerArchive uploads a tar stream into a container's destination path via Docker Engine API.
func (c *Client) PutContainerArchive(ctx context.Context, container, destPath string, tarReader io.Reader) error {
	q := url.Values{}
	q.Set("path", destPath)
	q.Set("noOverwriteDirNonDir", "false")

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.host+"/"+apiVersion+"/containers/"+url.PathEscape(container)+"/archive?"+q.Encode(), tarReader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("docker PutContainerArchive failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

// ResolveHostPathForContainerPath checks if DockVault itself is running in a container and maps an internal path
// (such as /app/tmp) back to its host bind-mount source path so helper containers can mount it.
func (c *Client) ResolveHostPathForContainerPath(ctx context.Context, localPath string) (string, bool) {
	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		return "", false
	}
	ins, err := c.InspectContainer(ctx, hostname)
	if err != nil {
		return "", false
	}
	cleaned := filepath.ToSlash(filepath.Clean(localPath))
	for _, m := range ins.Mounts {
		dst := filepath.ToSlash(filepath.Clean(m.Destination))
		if cleaned == dst {
			return m.Source, true
		}
		if strings.HasPrefix(cleaned, dst+"/") {
			rel := strings.TrimPrefix(cleaned, dst)
			return filepath.ToSlash(filepath.Clean(m.Source)) + rel, true
		}
	}
	return "", false
}

// RestoreMountViaHelper restores a prepared tar archive from stagingHostDir into a Docker volume or host bind path
// using an ephemeral Alpine container with --numeric-owner preservation.
func (c *Client) RestoreMountViaHelper(ctx context.Context, helperImage, targetSource, stagingHostDir, tarFilename string, cleanTarget bool) (string, error) {
	binds := []string{
		targetSource + ":/restore_target",
		stagingHostDir + ":/staging:ro",
	}
	var scriptParts []string
	scriptParts = append(scriptParts, "set -e")
	if cleanTarget {
		scriptParts = append(scriptParts, "find /restore_target -mindepth 1 -maxdepth 1 -exec rm -rf {} +")
	}
	scriptParts = append(scriptParts, fmt.Sprintf("tar --numeric-owner -xf /staging/%s -C /restore_target", shellQuote(tarFilename)))
	script := strings.Join(scriptParts, "; ")

	return c.RunHelperContainer(ctx, helperImage, binds, []string{"sh", "-c", script})
}
