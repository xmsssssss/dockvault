package api

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"

	"dockvault/internal/docker"

	"github.com/gin-gonic/gin"
)

type discoveredContainerResp struct {
	docker.DiscoveredContainer
	UnmappedMounts []string `json:"unmapped_mounts"`
}

func pathAccessibleInContainer(hostPath string) bool {
	if hostPath == "" {
		return true
	}
	if _, err := os.Stat(hostPath); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join("/host", hostPath)); err == nil {
		return true
	}
	return false
}

func (s *Server) DockerResources(c *gin.Context) {
	ctx := c.Request.Context()
	if err := s.Mgr.Docker.Ping(ctx); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"docker_ok":  false,
			"error":      err.Error(),
			"containers": []any{},
			"volumes":    []any{},
		})
		return
	}
	containers, volumes, err := s.Mgr.Docker.DiscoverResources(ctx)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"docker_ok":  false,
			"error":      err.Error(),
			"containers": []any{},
			"volumes":    []any{},
		})
		return
	}
	enriched := make([]discoveredContainerResp, 0, len(containers))
	for _, ctr := range containers {
		var unmapped []string
		for _, m := range ctr.Mounts {
			if m.Type == "tmpfs" || m.Source == "" {
				continue
			}
			if !pathAccessibleInContainer(m.Source) {
				unmapped = append(unmapped, m.Source)
			}
		}
		enriched = append(enriched, discoveredContainerResp{
			DiscoveredContainer: ctr,
			UnmappedMounts:      unmapped,
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"docker_ok":  true,
		"containers": enriched,
		"volumes":    volumes,
	})
}

func (s *Server) DockerSnapshot(c *gin.Context) {
	id := c.Param("id")
	snap, err := s.Mgr.Docker.CaptureSnapshot(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	composeYAML := docker.GenerateComposeYAML([]docker.ContainerSnapshot{*snap})
	c.JSON(http.StatusOK, gin.H{
		"snapshot":     snap,
		"compose_yaml": composeYAML,
	})
}

// BrowseLocalFS lists directories visible to DockVault (for picking host_path / mount sources).
func (s *Server) BrowseLocalFS(c *gin.Context) {
	target := c.Query("path")
	if target == "" {
		if _, err := os.Stat("/host"); err == nil {
			target = "/host"
		} else {
			target = "/"
		}
	}
	target = filepath.Clean(target)
	entries, err := os.ReadDir(target)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	type fsEntry struct {
		Name  string `json:"name"`
		Path  string `json:"path"`
		IsDir bool   `json:"is_dir"`
	}
	var out []fsEntry
	for _, e := range entries {
		out = append(out, fsEntry{
			Name:  e.Name(),
			Path:  filepath.Join(target, e.Name()),
			IsDir: e.IsDir(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return out[i].Name < out[j].Name
	})
	var quickRoots []string
	for _, candidate := range []string{"/host", "/host/opt/docker", "/host/var/lib/docker/volumes", s.Mgr.Cfg.DataDir} {
		if _, err := os.Stat(candidate); err == nil {
			quickRoots = append(quickRoots, candidate)
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"path":        target,
		"parent":      filepath.Dir(target),
		"quick_roots": quickRoots,
		"entries":     out,
	})
}
