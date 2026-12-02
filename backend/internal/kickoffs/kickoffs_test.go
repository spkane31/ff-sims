package kickoffs_test

import (
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"backend/internal/kickoffs"
	"backend/internal/models"
)

func TestReplace_SwapsCoveredWeeksOnly(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.NFLKickoff{}, &models.NFLTeamBye{}); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	db.Create(&models.NFLKickoff{Season: "2026", Week: 13, Team: "LV", Opponent: "LAC", KickoffAt: old, Verified: true, Source: "x"})
	db.Create(&models.NFLKickoff{Season: "2026", Week: 14, Team: "LV", Opponent: "DEN", KickoffAt: old.AddDate(0, 0, 7), Verified: true, Source: "x"})

	db.Create(&models.NFLTeamBye{Season: "2026", Week: 13, Team: "KC", Source: "x"})

	moved := old.Add(3*time.Hour + 25*time.Minute)
	err = kickoffs.Replace(db, kickoffs.Schedule{Kickoffs: []models.NFLKickoff{
		{Season: "2026", Week: 13, Team: "KC", Opponent: "DEN", KickoffAt: moved, Verified: true, Source: "y"},
		{Season: "2026", Week: 13, Team: "DEN", Opponent: "KC", KickoffAt: moved, Verified: true, Source: "y"},
	}, Byes: []models.NFLTeamBye{{Season: "2026", Week: 13, Team: "LV", Source: "y"}}})
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	var w13, w14 []models.NFLKickoff
	db.Where("week = 13").Order("team").Find(&w13)
	db.Where("week = 14").Find(&w14)
	if len(w13) != 2 || w13[0].Team != "DEN" || w13[1].Team != "KC" {
		t.Errorf("week 13 not replaced: %+v", w13)
	}
	var byes []models.NFLTeamBye
	db.Find(&byes)
	if len(byes) != 1 || byes[0].Team != "LV" {
		t.Errorf("byes not replaced: %+v", byes)
	}
	if len(w14) != 1 {
		t.Errorf("week 14 should be untouched: %+v", w14)
	}
}
