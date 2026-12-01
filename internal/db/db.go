package db

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dockvault/internal/models"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Open initializes the SQLite database in WAL mode and runs schema migrations.
func Open(dataDir string) (*gorm.DB, error) {
	dbPath := filepath.Join(dataDir, "backup.db")
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", filepath.ToSlash(dbPath))
	database, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, err
	}

	if err := database.AutoMigrate(
		&models.User{},
		&models.Setting{},
		&models.StorageTarget{},
		&models.Project{},
		&models.ProjectUnit{},
		&models.BackupRecord{},
		&models.AuditLog{},
	); err != nil {
		return nil, err
	}

	return database, nil
}

// HotBackupSQLite creates a consistent snapshot of the live SQLite database using VACUUM INTO.
func HotBackupSQLite(database *gorm.DB, destPath string) error {
	_ = os.Remove(destPath)
	escaped := strings.ReplaceAll(filepath.ToSlash(destPath), "'", "''")
	return database.Exec(fmt.Sprintf("VACUUM INTO '%s'", escaped)).Error
}
