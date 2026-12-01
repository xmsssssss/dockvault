package api

import (
	"net/http"

	"dockvault/internal/docker"

	"github.com/gin-gonic/gin"
)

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
	c.JSON(http.StatusOK, gin.H{
		"docker_ok":  true,
		"containers": containers,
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
