package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type inferenceTaskErrorMessageForM20261129 struct {
	ErrorMessage string `gorm:"column:error_message;type:text;null"`
}

func (inferenceTaskErrorMessageForM20261129) TableName() string {
	return "inference_tasks"
}

// M20261129 adds protocol error_message on inference_tasks for ReportTaskError.
func M20261129(db *gorm.DB) *gormigrate.Gormigrate {
	return gormigrate.New(db, gormigrate.DefaultOptions, []*gormigrate.Migration{{
		ID: "M20261129",
		Migrate: func(tx *gorm.DB) error {
			return tx.Migrator().AddColumn(&inferenceTaskErrorMessageForM20261129{}, "ErrorMessage")
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropColumn(&inferenceTaskErrorMessageForM20261129{}, "ErrorMessage")
		},
	}})
}
