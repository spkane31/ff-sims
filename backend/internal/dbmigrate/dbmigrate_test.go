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

// 036 replaces the status table 035 created for projection captures. Its rows
// must survive both directions, and its empty strings must become NULL.
func TestRun_CloudMigrations_ConvertProjectionStatusRows(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	scopedDSN := testutil.NewPGSchema(t, dsn, "status_upgrade_test")
	run := func(command string, args ...string) {
		t.Helper()
		if err := dbmigrate.Run(scopedDSN, migrations.FS, command, args); err != nil {
			t.Fatalf("migrate %s %v: %v", command, args, err)
		}
	}
	run("up-to", "35")
	db := testutil.OpenGORM(t, scopedDSN)
	for _, seed := range []string{
		`INSERT INTO sleeper_projection_captures
			(id, capture_key, season, target_week, captured_at, source, trigger, week_phase, row_count, company_counts, missing_companies)
		VALUES (7, 'run:1', '2026', 13, '2026-12-06T17:00:00Z', 'sleeper', 'pregame', 'pregame', 2, '{}', '[]')`,
		`INSERT INTO sleeper_player_status_observations
			(capture_id, sleeper_player_id, observed_at, source, nfl_team, injury_status, news_updated_at)
		VALUES (7, 'out', '2026-12-06T17:00:00Z', 'sleeper', 'PHI', 'Out', '2026-12-06T16:00:00.123Z'),
		       (7, 'none', '2026-12-06T17:00:00Z', 'sleeper', '', '', NULL)`,
	} {
		if err := db.Exec(seed).Error; err != nil {
			t.Fatalf("seed 035 rows: %v", err)
		}
	}

	check := func(when, query string) {
		t.Helper()
		var n int64
		if err := db.Raw(query).Scan(&n).Error; err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if n != 2 {
			t.Errorf("%s: %d of 2 rows converted correctly", when, n)
		}
	}
	const upgraded = `SELECT count(*) FROM sleeper_player_status_observations o
		JOIN sleeper_status_captures c ON c.capture_id = o.capture_id
		JOIN sleeper_projection_captures p ON p.capture_key = o.capture_id
		WHERE c.observation_count = 2 AND o.observed_week = 13 AND o.applicability = 'unknown'
			AND o.source = 'sleeper_projections' AND o.injury_start_date IS NULL
			AND ((o.sleeper_player_id = 'out' AND o.nfl_team = 'PHI' AND o.injury_status = 'Out'
					AND to_timestamp(o.news_updated_ms / 1000.0) = '2026-12-06T16:00:00.123Z')
				OR (o.sleeper_player_id = 'none' AND o.nfl_team IS NULL AND o.injury_status IS NULL AND o.news_updated_ms IS NULL))`
	run("up")
	check("after up", upgraded)
	run("down-to", "35")
	check("after down", `SELECT count(*) FROM sleeper_player_status_observations
		WHERE capture_id = 7 AND source = 'sleeper'
			AND ((sleeper_player_id = 'out' AND injury_status = 'Out' AND news_updated_at = '2026-12-06T16:00:00.123Z')
				OR (sleeper_player_id = 'none' AND injury_status = '' AND news_updated_at IS NULL))`)
	run("up")
	check("after second up", upgraded)
}
