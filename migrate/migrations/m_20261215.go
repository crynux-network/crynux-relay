package migrations

import (
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type modelFileForM20261215 struct {
	FirstSeenAt *time.Time `gorm:"column:first_seen_at;type:datetime(3)"`
}

func (modelFileForM20261215) TableName() string { return "model_files" }

func M20261215(db *gorm.DB) *gormigrate.Gormigrate {
	return gormigrate.New(db, gormigrate.DefaultOptions, []*gormigrate.Migration{{
		ID: "M20261215",
		Migrate: func(tx *gorm.DB) error {
			return tx.Migrator().AddColumn(&modelFileForM20261215{}, "FirstSeenAt")
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropColumn(&modelFileForM20261215{}, "FirstSeenAt")
		},
	}})
}
