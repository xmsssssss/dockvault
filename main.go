package main

import (
	"log"
	"os"
	"os/signal"
	"syscall"

	"dockvault/internal/api"
	"dockvault/internal/config"
	"dockvault/internal/crypto"
	"dockvault/internal/db"
	"dockvault/internal/docker"
	"dockvault/internal/engine"
	"dockvault/internal/models"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}

	database, err := db.Open(cfg.DataDir)
	if err != nil {
		log.Fatalf("failed to open sqlite db: %v", err)
	}

	// Optional initial admin creation from environment variables
	if cfg.AdminUser != "" && cfg.AdminPass != "" {
		var cnt int64
		database.Model(&models.User{}).Count(&cnt)
		if cnt == 0 {
			hash, err := crypto.HashPassword(cfg.AdminPass)
			if err == nil {
				_ = database.Create(&models.User{
					Username:     cfg.AdminUser,
					PasswordHash: hash,
				}).Error
				log.Printf("initialized admin user %q from environment", cfg.AdminUser)
			}
		}
	}

	dockerClient := docker.NewClient(cfg.DockerHost)
	mgr := engine.NewManager(cfg, database, dockerClient)
	mgr.Scheduler.Start()
	defer mgr.Scheduler.Stop()

	router := api.NewRouter(mgr)

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		log.Println("shutting down scheduler...")
		mgr.Scheduler.Stop()
		os.Exit(0)
	}()

	addr := ":" + cfg.Port
	log.Printf("DockVault server listening on %s (data=%s, temp=%s)", addr, cfg.DataDir, cfg.TempDir)
	if err := router.Run(addr); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
