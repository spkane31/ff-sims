package dbmigrate_test

import (
	"os"
	"testing"

	"backend/internal/dbmigrate"
	"backend/internal/testutil"
	"backend/migrations"
	archivemigrations "backend/migrations/archive"
)

func tableExists(t *testing.T, scopedDSN, table string) bool {
	t.Helper()
	db := testutil.OpenGORM(t, scopedDSN)
	var exists bool
	if err := db.Raw(
		"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name = ?)", table,
	).Scan(&exists).Error; err != nil {
		t.Fatalf("check table %s exists: %v", table, err)
	}
	return exists
}

func indexExists(t *testing.T, scopedDSN, index string) bool {
	t.Helper()
	db := testutil.OpenGORM(t, scopedDSN)
	var exists bool
	if err := db.Raw(
		"SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = ?)", index,
	).Scan(&exists).Error; err != nil {
		t.Fatalf("check index %s exists: %v", index, err)
	}
	return exists
}

func TestRun_ArchiveMigrations_CreatesSyncStateTable(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	scopedDSN := testutil.NewPGSchema(t, dsn, "archive_migrate_test")

	if err := dbmigrate.Run(scopedDSN, archivemigrations.FS, "up", nil); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	if !tableExists(t, scopedDSN, "archive_sync_state") {
		t.Error("expected archive_sync_state table to exist after migrate up")
	}

	// Idempotent: re-running up against an up-to-date schema is a no-op, not
	// an error — this is what makes it safe for cmd/worker to call on every
	// startup.
	if err := dbmigrate.Run(scopedDSN, archivemigrations.FS, "up", nil); err != nil {
		t.Fatalf("migrate up (second run): %v", err)
	}
}

func TestRun_ArchiveMigrations_CreatesReplicaTables(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	scopedDSN := testutil.NewPGSchema(t, dsn, "archive_replica_migrate_test")

	if err := dbmigrate.Run(scopedDSN, archivemigrations.FS, "up", nil); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	for _, table := range []string{"sleeper_leagues", "sleeper_transactions", "sleeper_drafts", "sleeper_draft_picks"} {
		if !tableExists(t, scopedDSN, table) {
			t.Errorf("expected archive table %s to exist after migrate up", table)
		}
	}
}

func TestRun_CloudMigrations_ApplyCleanlyAndCreateScavengerIndexes(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	scopedDSN := testutil.NewPGSchema(t, dsn, "cloud_migrate_test")

	if err := dbmigrate.Run(scopedDSN, migrations.FS, "up", nil); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	for _, idx := range []string{
		"idx_sleeper_transactions_created_at", "idx_sleeper_drafts_last_fetched_at", "idx_sleeper_drafts_created_at",
		"idx_sleeper_transactions_created_at_sleeper", "idx_sleeper_drafts_season",
		"idx_sleeper_leagues_txn_claimable_stale",
	} {
		if !indexExists(t, scopedDSN, idx) {
			t.Errorf("expected index %s to exist after migrate up", idx)
		}
	}
}

// Migration 035 was pushed in two versions. Goose tracks versions, not
// contents, so "up" must produce the same schema whichever was recorded.
func TestRun_CloudMigrations_UpgradeEitherProjectionSchema(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	for name, recorded := range map[string]string{
		"first version": `
			DROP TABLE IF EXISTS nfl_team_byes;
			ALTER TABLE sleeper_projection_capture_games DROP COLUMN IF EXISTS team_a, DROP COLUMN IF EXISTS team_b;`,
		"second version": `
			CREATE TABLE IF NOT EXISTS nfl_team_byes (
				season TEXT NOT NULL, week INT NOT NULL, team TEXT NOT NULL, source TEXT NOT NULL,
				updated_at TIMESTAMPTZ NOT NULL DEFAULT now(), PRIMARY KEY (season, week, team));
			ALTER TABLE sleeper_projection_capture_games
				ADD COLUMN IF NOT EXISTS team_a TEXT NOT NULL DEFAULT '',
				ADD COLUMN IF NOT EXISTS team_b TEXT NOT NULL DEFAULT '';`,
	} {
		t.Run(name, func(t *testing.T) {
			scopedDSN := testutil.NewPGSchema(t, dsn, "projection_upgrade_test")
			if err := dbmigrate.Run(scopedDSN, migrations.FS, "up-to", []string{"35"}); err != nil {
				t.Fatalf("migrate up-to 35: %v", err)
			}
			db := testutil.OpenGORM(t, scopedDSN)
			if err := db.Exec(recorded).Error; err != nil {
				t.Fatalf("set recorded schema: %v", err)
			}
			if err := dbmigrate.Run(scopedDSN, migrations.FS, "up", nil); err != nil {
				t.Fatalf("migrate up: %v", err)
			}
			var columns int64
			if err := db.Raw(`SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND (
					(table_name = 'nfl_team_byes' AND column_name = 'team') OR
					(table_name = 'sleeper_projection_capture_games' AND column_name IN ('team_a', 'team_b')))`).
				Scan(&columns).Error; err != nil {
				t.Fatalf("check schema: %v", err)
			}
			if columns != 3 {
				t.Errorf("found %d of the 3 expected columns", columns)
			}
		})
	}
}
