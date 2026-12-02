package activities

import (
	"fmt"

	"gorm.io/gorm"
)

// Legacy dependent tables can insert a player_id without taking an FK lock.
// Take the same short, non-blocking writer locks as the one-time cleanup,
// and only during the dedicated repair transaction.
func repairIdentitySplits(db *gorm.DB, batch []identityCandidate, result *PlayerIdentitySyncResult) error {
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`LOCK TABLE players, box_scores, transactions, draft_selections, team_players
			IN SHARE ROW EXCLUSIVE MODE NOWAIT`).Error; err != nil {
			return err
		}
		if err := tx.Exec(`LOCK TABLE sleeper_players, reviewed_player_identities IN SHARE MODE NOWAIT`).Error; err != nil {
			return err
		}

		var unexpected bool
		if err := tx.Raw(hasUnknownIdentityReferences).Scan(&unexpected).Error; err != nil {
			return err
		}
		if unexpected {
			for _, candidate := range batch {
				result.reportIdentityConflict(candidate, "schema contains unchecked player references")
			}
			return nil
		}

		ids := make([]string, 0, len(batch))
		for _, candidate := range batch {
			ids = append(ids, candidate.SleeperID)
		}
		var candidates []identityCandidate
		if err := tx.Table("sleeper_player_identity_candidates").Select(identityCandidateColumns).
			Where("sleeper_id IN ?", ids).Order("sleeper_id").Find(&candidates).Error; err != nil {
			return err
		}
		result.Deferred += len(batch) - len(candidates)
		players, err := loadIdentityPlayers(tx, candidates)
		if err != nil {
			return err
		}
		for _, candidate := range candidates {
			if conflict := players.conflict(candidate); conflict != "" {
				result.reportIdentityConflict(candidate, conflict)
				continue
			}
			espn := players.byESPN[candidate.ESPNID]
			sleeper := players.bySleeper[candidate.SleeperID]
			if espn.ID == 0 || sleeper.ID == 0 || espn.ID == sleeper.ID {
				result.Deferred++
				continue
			}
			if candidate.ESPNID >= 0 && !candidate.Reviewed &&
				(espn.NameKey == "" || espn.NameKey != sleeper.NameKey || espn.NameKey != candidate.NameKey) {
				result.reportIdentityConflict(candidate, "names disagree")
				continue
			}
			if sleeper.PositionKey != "" && espn.PositionKey != "" && sleeper.PositionKey != espn.PositionKey {
				result.reportIdentityConflict(candidate, "stored ESPN and Sleeper positions disagree")
				continue
			}

			var referenced bool
			if err := tx.Raw(`SELECT EXISTS (
				SELECT 1 FROM box_scores WHERE player_id = ?
				UNION ALL SELECT 1 FROM transactions WHERE player_id = ?
				UNION ALL SELECT 1 FROM draft_selections WHERE player_id = ?
				UNION ALL SELECT 1 FROM team_players WHERE player_id = ?
			)`, sleeper.ID, sleeper.ID, sleeper.ID, sleeper.ID).Scan(&referenced).Error; err != nil {
				return err
			}
			if referenced {
				result.reportIdentityConflict(candidate, "Sleeper-only duplicate is referenced")
				continue
			}

			if err := tx.Exec("DELETE FROM players WHERE id = ?", sleeper.ID).Error; err != nil {
				return err
			}
			if err := tx.Exec("UPDATE players SET sleeper_id = ?, updated_at = now() WHERE id = ?",
				candidate.SleeperID, espn.ID).Error; err != nil {
				return err
			}
			result.Merged++
		}
		return nil
	})
	if isIdentitySQLState(err, "55P03") {
		result.Deferred += len(batch)
		return nil
	}
	return err
}

const hasUnknownIdentityReferences = `
	SELECT EXISTS (
		SELECT 1
		FROM information_schema.columns c
		JOIN information_schema.tables t USING (table_schema, table_name)
		WHERE t.table_type = 'BASE TABLE' AND c.column_name ~ 'player_id$'
		  AND c.data_type IN ('bigint', 'integer', 'smallint')
		  AND c.table_schema NOT IN ('pg_catalog', 'information_schema')
		  AND c.table_schema !~ '^pg_(temp|toast)'
		  AND NOT (c.table_schema = current_schema()
		           AND c.table_name IN ('box_scores', 'transactions', 'draft_selections', 'team_players'))
		UNION ALL
		SELECT 1 FROM pg_constraint
		WHERE contype = 'f' AND confrelid = 'players'::regclass
		  AND conrelid NOT IN ('box_scores'::regclass, 'transactions'::regclass,
		                       'draft_selections'::regclass, 'team_players'::regclass)
	)`

func reportUnmappedIdentityCandidates(db *gorm.DB, result *PlayerIdentitySyncResult) error {
	var candidates []struct {
		SleeperID string
		ESPNID    int64
		Matches   int
	}
	// Names and positions generate review suggestions only. Leave players
	// without an ESPN counterpart out of the daily review output.
	err := db.Raw(`
		WITH unmapped AS (
		    SELECT c.sleeper_id, player_identity_name_key(c.full_name) AS name_key,
		           player_identity_position_key(c.position) AS position_key
		    FROM sleeper_player_identity_candidates c
		    JOIN players s USING (sleeper_id)
		    WHERE c.espn_id = 0 AND c.conflict = '' AND c.nfl_team <> ''
		      AND s.espn_id = 0 AND s.deleted_at IS NULL
		), espn_only AS (
		    SELECT espn_id, player_identity_name_key(name) AS name_key,
		           player_identity_position_key(position) AS position_key
		    FROM players
		    WHERE espn_id <> 0 AND sleeper_id = '' AND deleted_at IS NULL
		)
		SELECT u.sleeper_id, min(e.espn_id) AS espn_id, count(*) AS matches
		FROM unmapped u
		JOIN espn_only e USING (name_key, position_key)
		WHERE u.name_key <> '' AND u.position_key <> ''
		GROUP BY u.sleeper_id ORDER BY u.sleeper_id
	`).Scan(&candidates).Error
	for _, match := range candidates {
		reason := "review: a name and position match needs a verified ID pair"
		if match.Matches > 1 {
			reason = fmt.Sprintf("review: %d ESPN rows have the same name and position", match.Matches)
		}
		result.reportIdentityConflict(identityCandidate{SleeperID: match.SleeperID, ESPNID: match.ESPNID}, reason)
	}
	return err
}
