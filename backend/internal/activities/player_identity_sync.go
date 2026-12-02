package activities

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"go.temporal.io/sdk/activity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"backend/internal/models"
)

const (
	playerIdentitySyncBatchSize     = 500
	playerIdentityHeartbeatInterval = 25
	playerIdentityMergeBatchSize    = 10
)

type identityCandidate struct {
	SleeperID   string
	ESPNID      int64
	FullName    string
	Position    string
	NFLTeam     string `gorm:"column:nfl_team"`
	NameKey     string
	PositionKey string
	Reviewed    bool
	Conflict    string
}

const identityCandidateColumns = "*, player_identity_name_key(full_name) AS name_key, " +
	"player_identity_position_key(position) AS position_key"

type identityPlayer struct {
	ID          uint
	ESPNID      int64
	SleeperID   string
	DeletedAt   gorm.DeletedAt
	NameKey     string
	PositionKey string
}

type identityPlayers struct {
	byESPN    map[int64]identityPlayer
	bySleeper map[string]identityPlayer
}

func loadIdentityPlayers(db *gorm.DB, candidates []identityCandidate) (identityPlayers, error) {
	espnIDs := make([]int64, 0, len(candidates))
	sleeperIDs := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.ESPNID != 0 {
			espnIDs = append(espnIDs, candidate.ESPNID)
		}
		sleeperIDs = append(sleeperIDs, candidate.SleeperID)
	}
	var rows []identityPlayer
	// Include soft-deleted rows. They can still occupy the unique indexes.
	err := db.Table("players").
		Select("id, espn_id, sleeper_id, deleted_at, player_identity_name_key(name) AS name_key, "+
			"player_identity_position_key(position) AS position_key").
		Where("espn_id IN ? OR sleeper_id IN ?", espnIDs, sleeperIDs).Find(&rows).Error
	players := identityPlayers{
		byESPN:    make(map[int64]identityPlayer),
		bySleeper: make(map[string]identityPlayer),
	}
	for _, row := range rows {
		if row.ESPNID != 0 {
			players.byESPN[row.ESPNID] = row
		}
		if row.SleeperID != "" {
			players.bySleeper[row.SleeperID] = row
		}
	}
	return players, err
}

func (p identityPlayers) conflict(candidate identityCandidate) string {
	espn := p.byESPN[candidate.ESPNID]
	sleeper := p.bySleeper[candidate.SleeperID]
	switch {
	case candidate.Conflict != "":
		return candidate.Conflict
	case sleeper.DeletedAt.Valid || espn.DeletedAt.Valid:
		return "one of the rows is soft-deleted"
	case espn.SleeperID != "" && espn.SleeperID != candidate.SleeperID:
		return fmt.Sprintf("players.id=%d already linked to a different sleeper_id=%q", espn.ID, espn.SleeperID)
	case sleeper.ESPNID != 0 && candidate.ESPNID != 0 && sleeper.ESPNID != candidate.ESPNID:
		return fmt.Sprintf("players.id=%d already linked to a different espn_id=%d", sleeper.ID, sleeper.ESPNID)
	case espn.ID != 0 && espn.ID != sleeper.ID &&
		espn.PositionKey != "" && candidate.PositionKey != "" && espn.PositionKey != candidate.PositionKey:
		return "ESPN and Sleeper positions disagree"
	default:
		return ""
	}
}

// SyncPlayerIdentities reconciles the current Sleeper catalog with players using
// the same reviewed and provider mappings as the ESPN worker. It keeps existing
// internal IDs for single-row links, and isolates guarded split-row repairs
// from the regular batches.
func (a *PlayerSyncActivities) SyncPlayerIdentities(ctx context.Context) (PlayerIdentitySyncResult, error) {
	var result PlayerIdentitySyncResult
	var splits []identityCandidate
	db := a.DB.WithContext(ctx)
	lastID := ""
	for {
		var batch []identityCandidate
		if err := db.Table("sleeper_player_identity_candidates").Select(identityCandidateColumns).
			Where("sleeper_id > ?", lastID).Order("sleeper_id").Limit(playerIdentitySyncBatchSize).
			Find(&batch).Error; err != nil {
			return result, fmt.Errorf("fetch player identities after %q: %w", lastID, err)
		}
		if len(batch) == 0 {
			break
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			players, err := loadIdentityPlayers(tx, batch)
			if err != nil {
				return err
			}
			for i, candidate := range batch {
				if (i+1)%playerIdentityHeartbeatInterval == 0 {
					activity.RecordHeartbeat(ctx, result.Scanned+i+1)
				}
				if conflict := players.conflict(candidate); conflict != "" {
					result.reportIdentityConflict(candidate, conflict)
					continue
				}

				espn := players.byESPN[candidate.ESPNID]
				sleeper := players.bySleeper[candidate.SleeperID]
				switch {
				case sleeper.ID != 0 && sleeper.ID == espn.ID:
					// Both IDs are already attached to the same player.
				case sleeper.ID != 0 && candidate.ESPNID == 0:
					// Keep a Sleeper-only row or a previously established link.
				case sleeper.ID != 0 && espn.ID != 0:
					splits = append(splits, candidate)
				case sleeper.ID != 0:
					if err := updatePlayerIdentity(tx, sleeper.ID, candidate, true, &result); err != nil {
						return err
					}
				case espn.ID != 0:
					if err := updatePlayerIdentity(tx, espn.ID, candidate, false, &result); err != nil {
						return err
					}
				default:
					created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.Player{
						ESPNID: candidate.ESPNID, SleeperID: candidate.SleeperID,
						Name: candidate.FullName, Position: candidate.Position, Team: candidate.NFLTeam,
					})
					if created.Error != nil {
						return created.Error
					}
					if created.RowsAffected == 0 {
						result.Deferred++
					} else {
						result.Created++
					}
				}
			}
			return nil
		})
		if err != nil {
			return result, fmt.Errorf("reconcile player identities after %q: %w", lastID, err)
		}
		result.Scanned += len(batch)
		activity.RecordHeartbeat(ctx, result.Scanned)
		lastID = batch[len(batch)-1].SleeperID
		if len(batch) < playerIdentitySyncBatchSize {
			break
		}
	}

	for start := 0; start < len(splits); start += playerIdentityMergeBatchSize {
		end := min(start+playerIdentityMergeBatchSize, len(splits))
		if err := repairIdentitySplits(db, splits[start:end], &result); err != nil {
			return result, fmt.Errorf("repair player identity splits: %w", err)
		}
		activity.RecordHeartbeat(ctx, result.Scanned)
	}
	if err := reportUnmappedIdentityCandidates(db, &result); err != nil {
		return result, fmt.Errorf("find player identities for review: %w", err)
	}
	return result, nil
}

func updatePlayerIdentity(db *gorm.DB, id uint, candidate identityCandidate, promote bool, result *PlayerIdentitySyncResult) error {
	var updated int64
	// A concurrent insert can take the missing ID between lookup and update.
	// Roll back to the nested transaction's savepoint and revisit on the next run.
	err := db.Transaction(func(tx *gorm.DB) error {
		query := tx.Model(&models.Player{}).Where("id = ?", id)
		var write *gorm.DB
		if promote {
			write = query.Where("sleeper_id = ? AND espn_id = 0", candidate.SleeperID).
				Update("espn_id", candidate.ESPNID)
		} else {
			write = query.Where("espn_id = ? AND sleeper_id = ''", candidate.ESPNID).
				Update("sleeper_id", candidate.SleeperID)
		}
		updated = write.RowsAffected
		return write.Error
	})
	switch {
	case IsUniqueViolation(err), err == nil && updated == 0:
		result.Deferred++
	case err != nil:
		return err
	case promote:
		result.Promoted++
	default:
		result.Linked++
	}
	return nil
}

func (r *PlayerIdentitySyncResult) reportIdentityConflict(candidate identityCandidate, reason string) {
	r.Conflicts++
	r.ConflictDetails = append(r.ConflictDetails, fmt.Sprintf(
		"sleeper_player_id=%s espn_id=%d: %s", candidate.SleeperID, candidate.ESPNID, reason))
}

// IsUniqueViolation reports PostgreSQL's unique_violation SQLSTATE.
func IsUniqueViolation(err error) bool {
	return isIdentitySQLState(err, "23505")
}

func isIdentitySQLState(err error, state string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == state
}
