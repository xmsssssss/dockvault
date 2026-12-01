package api

import (
	"net/http"
	"strconv"
	"time"

	"dockvault/internal/models"

	"github.com/gin-gonic/gin"
)

type ProjectStat struct {
	ProjectID           uint       `json:"project_id"`
	ProjectName         string     `json:"project_name"`
	Enabled             bool       `json:"enabled"`
	OrchestrationMode   string     `json:"orchestration_mode"`
	RetentionCount      int        `json:"retention_count"`
	TotalRuns           int64      `json:"total_runs"`
	SuccessCount        int64      `json:"success_count"`
	FailedCount         int64      `json:"failed_count"`
	SkippedCount        int64      `json:"skipped_count"`
	SuccessRate         float64    `json:"success_rate"`
	AvgDurationMs       int64      `json:"avg_duration_ms"`
	TotalOriginalBytes  int64      `json:"total_original_bytes"`
	TotalArchiveBytes   int64      `json:"total_archive_bytes"`
	ActiveRemoteBytes   int64      `json:"active_remote_bytes"`
	ActiveBackupCount   int64      `json:"active_backup_count"`
	CompressionSavingPct float64   `json:"compression_saving_pct"`
	LastStatus          string     `json:"last_status"`
	LastRunAt           *time.Time `json:"last_run_at"`
	NextRunAt           *time.Time `json:"next_run_at"`
}

type DailyTrend struct {
	Date          string `json:"date"`
	OriginalBytes int64  `json:"original_bytes"`
	ArchiveBytes  int64  `json:"archive_bytes"`
	SuccessCount  int    `json:"success_count"`
	FailedCount   int    `json:"failed_count"`
}

func (s *Server) DashboardOverview(c *gin.Context) {
	settings := s.Mgr.GetSettings()
	dockerOK := s.Mgr.Docker.Ping(c.Request.Context()) == nil

	var projects []models.Project
	s.Mgr.DB.Order("id ASC").Find(&projects)

	var allRecords []models.BackupRecord
	s.Mgr.DB.Where("project_id > 0").Find(&allRecords)

	projectFilterID, _ := strconv.Atoi(c.Query("project_id"))

	// Build per-project stats
	statsMap := make(map[uint]*ProjectStat, len(projects))
	for _, p := range projects {
		statsMap[p.ID] = &ProjectStat{
			ProjectID:         p.ID,
			ProjectName:       p.Name,
			Enabled:           p.Enabled,
			OrchestrationMode: p.OrchestrationMode,
			RetentionCount:    p.RetentionCount,
			LastStatus:        p.LastStatus,
			LastRunAt:         p.LastRunAt,
			NextRunAt:         p.NextRunAt,
		}
	}

	var totalBackups, success24h, failed24h int64
	var totalRemoteActiveBytes, totalOriginalBytes, totalArchiveBytes int64
	cutoff24h := time.Now().Add(-24 * time.Hour)

	// Prepare 30-day trend buckets
	now := time.Now()
	trendMap := make(map[string]*DailyTrend, 30)
	trendDates := make([]string, 0, 30)
	for i := 29; i >= 0; i-- {
		d := now.AddDate(0, 0, -i).Format("2006-01-02")
		trendDates = append(trendDates, d)
		trendMap[d] = &DailyTrend{Date: d}
	}

	durSums := map[uint]int64{}
	durCounts := map[uint]int64{}

	for _, r := range allRecords {
		totalBackups++
		if r.StartedAt.After(cutoff24h) {
			if r.Status == "success" {
				success24h++
			} else if r.Status == "failed" {
				failed24h++
			}
		}

		ps, ok := statsMap[r.ProjectID]
		if ok {
			ps.TotalRuns++
			switch r.Status {
			case "success":
				ps.SuccessCount++
				ps.TotalOriginalBytes += r.OriginalSize
				ps.TotalArchiveBytes += r.ArchiveSize
				if !r.Pruned {
					ps.ActiveRemoteBytes += r.ArchiveSize
					ps.ActiveBackupCount++
					totalRemoteActiveBytes += r.ArchiveSize
				}
				durSums[r.ProjectID] += r.DurationMs
				durCounts[r.ProjectID]++
				totalOriginalBytes += r.OriginalSize
				totalArchiveBytes += r.ArchiveSize
			case "failed":
				ps.FailedCount++
			case "skipped":
				ps.SkippedCount++
			}
		}

		if projectFilterID == 0 || int(r.ProjectID) == projectFilterID {
			day := r.StartedAt.Format("2006-01-02")
			if tb, exists := trendMap[day]; exists {
				if r.Status == "success" {
					tb.SuccessCount++
					tb.OriginalBytes += r.OriginalSize
					tb.ArchiveBytes += r.ArchiveSize
				} else if r.Status == "failed" {
					tb.FailedCount++
				}
			}
		}
	}

	projectStats := make([]*ProjectStat, 0, len(projects))
	enabledCount := 0
	for _, p := range projects {
		if p.Enabled {
			enabledCount++
		}
		ps := statsMap[p.ID]
		finished := ps.SuccessCount + ps.FailedCount
		if finished > 0 {
			ps.SuccessRate = float64(ps.SuccessCount) * 100 / float64(finished)
		}
		if durCounts[p.ID] > 0 {
			ps.AvgDurationMs = durSums[p.ID] / durCounts[p.ID]
		}
		if ps.TotalOriginalBytes > 0 {
			ps.CompressionSavingPct = (1 - float64(ps.TotalArchiveBytes)/float64(ps.TotalOriginalBytes)) * 100
		}
		projectStats = append(projectStats, ps)
	}

	trends := make([]DailyTrend, 0, 30)
	for _, d := range trendDates {
		trends = append(trends, *trendMap[d])
	}

	var storageCount int64
	s.Mgr.DB.Model(&models.StorageTarget{}).Count(&storageCount)

	var recentRecords []models.BackupRecord
	s.Mgr.DB.Order("started_at DESC").Limit(12).Find(&recentRecords)

	c.JSON(http.StatusOK, gin.H{
		"summary": gin.H{
			"server_id":                settings.ServerID,
			"docker_ok":                dockerOK,
			"free_disk_mb":             s.Mgr.FreeTempDiskMB(),
			"project_count":            len(projects),
			"enabled_project_count":    enabledCount,
			"storage_count":            storageCount,
			"total_backups":            totalBackups,
			"success_24h":              success24h,
			"failed_24h":               failed24h,
			"active_remote_bytes":      totalRemoteActiveBytes,
			"total_original_bytes":     totalOriginalBytes,
			"total_archive_bytes":      totalArchiveBytes,
		},
		"project_stats":  projectStats,
		"trends":         trends,
		"recent_records": recentRecords,
	})
}
