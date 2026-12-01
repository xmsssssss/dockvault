package engine

import (
	"context"
	"sync"
	"time"

	"dockvault/internal/models"

	"github.com/robfig/cron/v3"
)

// Scheduler manages cron triggers for all enabled backup projects and self-backup.
type Scheduler struct {
	mgr  *Manager
	mu   sync.Mutex
	cron *cron.Cron
}

func NewScheduler(mgr *Manager) *Scheduler {
	return &Scheduler{mgr: mgr}
}

func (s *Scheduler) Start() {
	s.Reload()
}

func (s *Scheduler) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cron != nil {
		s.cron.Stop()
	}
}

// Reload rebuilds all cron jobs from the current database state.
func (s *Scheduler) Reload() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cron != nil {
		s.cron.Stop()
	}
	c := cron.New(cron.WithParser(cron.NewParser(
		cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor,
	)))

	var projects []models.Project
	s.mgr.DB.Where("enabled = ?", true).Find(&projects)
	for _, p := range projects {
		proj := p
		if proj.CronExpr == "" {
			continue
		}
		entryID, err := c.AddFunc(proj.CronExpr, func() {
			_, _ = s.mgr.RunProjectBackup(context.Background(), proj.ID, "cron")
		})
		if err == nil {
			entry := c.Entry(entryID)
			next := entry.Next
			if !next.IsZero() {
				_ = s.mgr.DB.Model(&models.Project{}).Where("id = ?", proj.ID).Update("next_run_at", next).Error
			}
		}
	}

	settings := s.mgr.GetSettings()
	if settings.SelfBackupEnabled && settings.SelfBackupCron != "" && settings.SelfBackupStorageID > 0 {
		_, _ = c.AddFunc(settings.SelfBackupCron, func() {
			_, _ = s.mgr.RunSelfBackup(context.Background(), "cron")
		})
	}

	c.Start()
	s.cron = c

	// Update NextRunAt after Start() computes schedules
	for _, entry := range c.Entries() {
		_ = entry
	}
	go s.refreshNextRunTimes()
}

func (s *Scheduler) refreshNextRunTimes() {
	time.Sleep(100 * time.Millisecond)
	s.mu.Lock()
	c := s.cron
	s.mu.Unlock()
	if c == nil {
		return
	}
	var projects []models.Project
	s.mgr.DB.Where("enabled = ?", true).Find(&projects)
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	now := time.Now()
	for _, p := range projects {
		if sched, err := parser.Parse(p.CronExpr); err == nil {
			next := sched.Next(now)
			_ = s.mgr.DB.Model(&models.Project{}).Where("id = ?", p.ID).Update("next_run_at", next).Error
		}
	}
}
