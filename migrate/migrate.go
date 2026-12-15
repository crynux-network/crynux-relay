package migrate

import (
	"crynux_relay/migrate/migrations"

	"github.com/go-gormigrate/gormigrate/v2"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

var migrationScripts []*gormigrate.Gormigrate

func Migrate() error {
	for _, migrationScript := range migrationScripts {
		if err := migrationScript.Migrate(); err != nil {
			log.Errorf("Migrate: %v", err)
			return err
		}
	}

	return nil
}

func Rollback() error {
	lastMigration := migrationScripts[len(migrationScripts)-1]

	if err := lastMigration.RollbackLast(); err != nil {
		log.Errorf("Migrate: %v", err)
		return err
	}

	return nil
}

func InitMigration(db *gorm.DB) {
	db.Set("gorm:table_options", "CHARSET=utf8mb4")

	// Add new migrations here
	migrationScripts = append(migrationScripts, migrations.M20230810(db))
	migrationScripts = append(migrationScripts, migrations.M20230824(db))
	migrationScripts = append(migrationScripts, migrations.M20240115(db))
	migrationScripts = append(migrationScripts, migrations.M20240518(db))
	migrationScripts = append(migrationScripts, migrations.M20240522(db))
	migrationScripts = append(migrationScripts, migrations.M20240530(db))
	migrationScripts = append(migrationScripts, migrations.M20240613(db))
	migrationScripts = append(migrationScripts, migrations.M20240717(db))
	migrationScripts = append(migrationScripts, migrations.M20240924(db))
	migrationScripts = append(migrationScripts, migrations.M20240925(db))
	migrationScripts = append(migrationScripts, migrations.M20240925_1(db))
	migrationScripts = append(migrationScripts, migrations.M20240925_2(db))
	migrationScripts = append(migrationScripts, migrations.M20240925_3(db))
	migrationScripts = append(migrationScripts, migrations.M20240927(db))
	migrationScripts = append(migrationScripts, migrations.M20240929(db))
	migrationScripts = append(migrationScripts, migrations.M20241009(db))
	migrationScripts = append(migrationScripts, migrations.M20241011(db))
	migrationScripts = append(migrationScripts, migrations.M20241012(db))
	migrationScripts = append(migrationScripts, migrations.M20241015(db))
	migrationScripts = append(migrationScripts, migrations.M20241204(db))
	migrationScripts = append(migrationScripts, migrations.M20250313(db))
	migrationScripts = append(migrationScripts, migrations.M20250402(db))
	migrationScripts = append(migrationScripts, migrations.M20250417(db))
	migrationScripts = append(migrationScripts, migrations.M20250422(db))
	migrationScripts = append(migrationScripts, migrations.M20250422_1(db))
	migrationScripts = append(migrationScripts, migrations.M20250427(db))
	migrationScripts = append(migrationScripts, migrations.M20250428(db))
	migrationScripts = append(migrationScripts, migrations.M20250715(db))
	migrationScripts = append(migrationScripts, migrations.M20250725(db))
	migrationScripts = append(migrationScripts, migrations.M20250728(db))
	migrationScripts = append(migrationScripts, migrations.M20250821(db))
	migrationScripts = append(migrationScripts, migrations.M20250826(db))
	migrationScripts = append(migrationScripts, migrations.M20250902(db))
	migrationScripts = append(migrationScripts, migrations.M20250904(db))
	migrationScripts = append(migrationScripts, migrations.M20250905(db))
	migrationScripts = append(migrationScripts, migrations.M20250906(db))
	migrationScripts = append(migrationScripts, migrations.M20250925(db))
	migrationScripts = append(migrationScripts, migrations.M20251001(db))
	migrationScripts = append(migrationScripts, migrations.M20251014(db))
	migrationScripts = append(migrationScripts, migrations.M20251019(db))
	migrationScripts = append(migrationScripts, migrations.M20251023(db))
	migrationScripts = append(migrationScripts, migrations.M20260210(db))
	migrationScripts = append(migrationScripts, migrations.M20260303(db))
	migrationScripts = append(migrationScripts, migrations.M20260311(db))
	migrationScripts = append(migrationScripts, migrations.M20260324(db))
	migrationScripts = append(migrationScripts, migrations.M20260326(db))
	migrationScripts = append(migrationScripts, migrations.M20260411(db))
	migrationScripts = append(migrationScripts, migrations.M20260411_1(db))
	migrationScripts = append(migrationScripts, migrations.M20260411_2(db))
	migrationScripts = append(migrationScripts, migrations.M20260429(db))
	migrationScripts = append(migrationScripts, migrations.M20260526(db))
	migrationScripts = append(migrationScripts, migrations.M20260527(db))
	migrationScripts = append(migrationScripts, migrations.M20260527_1(db))
	migrationScripts = append(migrationScripts, migrations.M20260601(db))
	migrationScripts = append(migrationScripts, migrations.M20260604(db))
	migrationScripts = append(migrationScripts, migrations.M20260605(db))
	migrationScripts = append(migrationScripts, migrations.M20260606(db))
	migrationScripts = append(migrationScripts, migrations.M20260607(db))
	migrationScripts = append(migrationScripts, migrations.M20260611(db))
	migrationScripts = append(migrationScripts, migrations.M20260612(db))
	migrationScripts = append(migrationScripts, migrations.M20260619(db))
	migrationScripts = append(migrationScripts, migrations.M20260622(db))
	migrationScripts = append(migrationScripts, migrations.M20260625(db))
	migrationScripts = append(migrationScripts, migrations.M20260627(db))
	migrationScripts = append(migrationScripts, migrations.M20260701(db))
	migrationScripts = append(migrationScripts, migrations.M20260702(db))
	migrationScripts = append(migrationScripts, migrations.M20260703(db))
	migrationScripts = append(migrationScripts, migrations.M20260704(db))
	migrationScripts = append(migrationScripts, migrations.M20260705(db))
	migrationScripts = append(migrationScripts, migrations.M20260708(db))
	migrationScripts = append(migrationScripts, migrations.M20260709(db))
	migrationScripts = append(migrationScripts, migrations.M20260709_1(db))
	migrationScripts = append(migrationScripts, migrations.M20260709_2(db))
	migrationScripts = append(migrationScripts, migrations.M20260712(db))
	migrationScripts = append(migrationScripts, migrations.M20260713(db))
	migrationScripts = append(migrationScripts, migrations.M20260713_1(db))
	migrationScripts = append(migrationScripts, migrations.M20260714(db))
	migrationScripts = append(migrationScripts, migrations.M20260714_1(db))
	migrationScripts = append(migrationScripts, migrations.M20260716(db))
	migrationScripts = append(migrationScripts, migrations.M20260717(db))
	migrationScripts = append(migrationScripts, migrations.M20260722(db))
	migrationScripts = append(migrationScripts, migrations.M20260722_1(db))
	migrationScripts = append(migrationScripts, migrations.M20260722_2(db))
	migrationScripts = append(migrationScripts, migrations.M20260724(db))
	migrationScripts = append(migrationScripts, migrations.M20260726(db))
	migrationScripts = append(migrationScripts, migrations.M20260803(db))
	migrationScripts = append(migrationScripts, migrations.M20260805(db))
	migrationScripts = append(migrationScripts, migrations.M20260806(db))
	migrationScripts = append(migrationScripts, migrations.M20260808(db))
	migrationScripts = append(migrationScripts, migrations.M20260809(db))
	migrationScripts = append(migrationScripts, migrations.M20260812(db))
	migrationScripts = append(migrationScripts, migrations.M20260817(db))
	migrationScripts = append(migrationScripts, migrations.M20260819(db))
	migrationScripts = append(migrationScripts, migrations.M20260826(db))
	migrationScripts = append(migrationScripts, migrations.M20260828(db))
	migrationScripts = append(migrationScripts, migrations.M20261009(db))
	migrationScripts = append(migrationScripts, migrations.M20261013(db))
	migrationScripts = append(migrationScripts, migrations.M20261014(db))
	migrationScripts = append(migrationScripts, migrations.M20261016(db))
	migrationScripts = append(migrationScripts, migrations.M20261021(db))
	migrationScripts = append(migrationScripts, migrations.M20261022(db))
	migrationScripts = append(migrationScripts, migrations.M20261023(db))
	migrationScripts = append(migrationScripts, migrations.M20261025(db))
	migrationScripts = append(migrationScripts, migrations.M20261118(db))
	migrationScripts = append(migrationScripts, migrations.M20261125(db))
	migrationScripts = append(migrationScripts, migrations.M20261129(db))
	migrationScripts = append(migrationScripts, migrations.M20261215(db))
	migrationScripts = append(migrationScripts, migrations.M20261215_1(db))
}
