package migrations

import (
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type inferenceTaskTableForM20261129 struct {
	ID uint `gorm:"primaryKey"`
}

func (inferenceTaskTableForM20261129) TableName() string {
	return "inference_tasks"
}

func TestM20261129AddsErrorMessageColumn(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if err := db.Migrator().CreateTable(&inferenceTaskTableForM20261129{}); err != nil {
		t.Fatalf("create inference_tasks table: %v", err)
	}

	migration := M20261129(db)
	if err := migration.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !db.Migrator().HasColumn(&inferenceTaskErrorMessageForM20261129{}, "ErrorMessage") {
		t.Fatal("expected inference_tasks.error_message column to exist")
	}

	if err := migration.RollbackLast(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if db.Migrator().HasColumn(&inferenceTaskErrorMessageForM20261129{}, "ErrorMessage") {
		t.Fatal("expected inference_tasks.error_message column to be dropped")
	}
}
