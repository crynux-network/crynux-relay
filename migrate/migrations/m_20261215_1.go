package migrations

import (
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

func M20261215_1(db *gorm.DB) *gormigrate.Gormigrate {
	options := *gormigrate.DefaultOptions
	options.UseTransaction = true
	baseline := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	return gormigrate.New(db, &options, []*gormigrate.Migration{{
		ID: "M20261215_1",
		Migrate: func(tx *gorm.DB) error {
			return tx.Model(&modelFileForM20261215{}).Where("first_seen_at IS NULL").UpdateColumn("first_seen_at", baseline).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Model(&modelFileForM20261215{}).Where("first_seen_at = ?", baseline).UpdateColumn("first_seen_at", nil).Error
		},
	}})
}
