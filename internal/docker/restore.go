package docker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var containerIDRe = regexp.MustCompile(`/docker/containers/([0-9a-f]{12,64})/`)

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

// InspectSelf returns the ContainerInspect metadata of the currently running DockVault container, if applicable.
func (c *Client) InspectSelf(ctx context.Context) (*ContainerInspect, error) {
	return c.inspectSelfContainer(ctx)
}

func (c *Client) inspectSelfContainer(ctx context.Context) (*ContainerInspect, error) {
	var candidates []string
	if hostname, err := os.Hostname(); err == nil && hostname != "" {
		candidates = append(candidates, hostname)
	}
	if b, err := os.ReadFile("/proc/self/mountinfo"); err == nil {
		if m := containerIDRe.FindStringSubmatch(string(b)); len(m) == 2 {
			candidates = append(candidates, m[1])
		}
	}
	if envName := os.Getenv("DOCKVAULT_CONTAINER_NAME"); envName != "" {
		candidates = append(candidates, envName)
	}
	candidates = append(candidates, "dockvault")

	for _, id := range candidates {
		if ins, err := c.InspectContainer(ctx, id); err == nil {
			return ins, nil
		}
	}
	return nil, fmt.Errorf("unable to inspect current DockVault container")
}

// ResolveHostPathForContainerPath checks if DockVault itself is running in a container and maps an internal path
// (such as /app/tmp) back to its host bind-mount source path so helper containers can mount it.
func (c *Client) ResolveHostPathForContainerPath(ctx context.Context, localPath string) (string, bool) {
	ins, err := c.inspectSelfContainer(ctx)
	if err != nil {
		return "", false
	}
	return matchHostMount(ins.Mounts, localPath)
}

func matchHostMount(mounts []MountPoint, localPath string) (string, bool) {
	cleaned := filepath.ToSlash(filepath.Clean(localPath))
	for _, m := range mounts {
		if m.Source == "" {
			continue
		}
		dst := filepath.ToSlash(filepath.Clean(m.Destination))
		if cleaned == dst {
			return filepath.ToSlash(filepath.Clean(m.Source)), true
		}
		if strings.HasPrefix(cleaned, dst+"/") {
			rel := strings.TrimPrefix(cleaned, dst)
			return filepath.ToSlash(filepath.Clean(m.Source)) + rel, true
		}
	}
	return "", false
}

// ResolveContainerPathForHostPath checks if a host path is already bind-mounted into the running DockVault
// container (e.g. /root/dockvault/data -> /app/data) so it can be read directly without a Helper container.
func (c *Client) ResolveContainerPathForHostPath(ctx context.Context, hostPath string) (string, bool) {
	ins, err := c.inspectSelfContainer(ctx)
	if err != nil {
		return "", false
	}
	return matchContainerPath(ins.Mounts, hostPath)
}

func matchContainerPath(mounts []MountPoint, hostPath string) (string, bool) {
	cleaned := filepath.ToSlash(filepath.Clean(hostPath))
	for _, m := range mounts {
		if m.Source == "" || m.Destination == "" || m.Type == "tmpfs" {
			continue
		}
		src := filepath.ToSlash(filepath.Clean(m.Source))
		dst := filepath.ToSlash(filepath.Clean(m.Destination))
		if cleaned == src {
			return dst, true
		}
		if strings.HasPrefix(cleaned, src+"/") {
			rel := strings.TrimPrefix(cleaned, src)
			return dst + rel, true
		}
	}
	return "", false
}

// StageHostPathViaHelper mounts an unmapped host directory, host file, or Docker volume read-only into an
// ephemeral Alpine container and copies its contents into localStageDir/data for packing.
func (c *Client) StageHostPathViaHelper(ctx context.Context, helperImage, hostOrVolSource, localStageDir string) (string, error) {
	if err := os.MkdirAll(localStageDir, 0o755); err != nil {
		return "", err
	}
	hostStageDir, ok := c.ResolveHostPathForContainerPath(ctx, localStageDir)
	if !ok {
		return "", fmt.Errorf("宿主机路径 %s 未直接挂载到 DockVault，且无法定位临时目录 (%s) 的宿主机映射以启动 Helper 容器", hostOrVolSource, localStageDir)
	}
	cleanSrc := filepath.ToSlash(filepath.Clean(hostOrVolSource))
	cleanStage := filepath.ToSlash(filepath.Clean(hostStageDir))
	if cleanSrc == cleanStage {
		return "", fmt.Errorf("cannot stage directory into itself (%s)", cleanSrc)
	}
	binds := []string{
		hostOrVolSource + ":/src:ro",
		hostStageDir + ":/dst",
	}
	var script string
	if strings.HasPrefix(cleanStage, cleanSrc+"/") {
		// Prevent recursion when the staging directory sits inside the source directory.
		relStage := strings.TrimPrefix(cleanStage, cleanSrc+"/")
		topRel := strings.SplitN(relStage, "/", 2)[0]
		script = fmt.Sprintf(
			"set -e; if [ -d /src ]; then mkdir -p /dst/data && tar -C /src --exclude=%s --exclude=%s -cf - . | tar -C /dst/data -xf -; else cp -a /src /dst/data; fi",
			shellQuote("./"+relStage), shellQuote("./"+topRel+"/helper_stage"),
		)
	} else {
		script = "set -e; if [ -d /src ]; then mkdir -p /dst/data && cp -a /src/. /dst/data/; else cp -a /src /dst/data; fi"
	}
	if out, err := c.RunHelperContainer(ctx, helperImage, binds, []string{"sh", "-c", script}); err != nil {
		return "", fmt.Errorf("helper stage %s: %w (%s)", hostOrVolSource, err, strings.TrimSpace(out))
	}
	return filepath.Join(localStageDir, "data"), nil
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
