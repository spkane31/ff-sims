// Command kickoffs loads NFL kickoffs and byes confirmed from the official
// NFL schedule. Each season/week in the file replaces what is stored for it,
// and pregame projection captures follow the new times within five minutes.
// A week needs all 32 teams to have a confirmed game or a bye before its
// captures can be replay-eligible.
//
//	go run ./cmd/kickoffs -file week13.csv
//
// CSV format (one game or bye per line):
//
//	season,week,away,home,kickoff,status
//	2026,13,DAL,SEA,2026-12-06T16:25:00-05:00,confirmed
//	2026,13,BAL,,,bye
package main

import (
	"flag"
	"log"
	"os"
	"strings"

	_ "github.com/joho/godotenv/autoload"

	"backend/internal/config"
	"backend/internal/database"
	"backend/internal/kickoffs"
)

func main() {
	file := flag.String("file", "", "CSV of kickoffs and byes (season,week,away,home,kickoff,status)")
	source := flag.String("source", "nfl.com", "where the kickoff times were confirmed")
	flag.Parse()
	if *file == "" {
		log.Fatal("-file is required")
	}

	f, err := os.Open(*file)
	if err != nil {
		log.Fatalf("open %s: %v", *file, err)
	}
	defer f.Close()
	schedule, err := kickoffs.ParseCSV(f, *source)
	if err != nil {
		log.Fatalf("parse %s: %v", *file, err)
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	if err := database.Initialize(cfg); err != nil {
		log.Fatalf("db connect: %v", err)
	}
	if err := kickoffs.Replace(database.DB, schedule); err != nil {
		log.Fatalf("load kickoffs: %v", err)
	}
	log.Printf("loaded %d games and %d byes from %s", len(schedule.Kickoffs)/2, len(schedule.Byes), *file)
	for w, teams := range schedule.Unconfirmed() {
		if len(teams) > 0 {
			log.Printf("WARNING: %s week %d is incomplete and cannot produce replay-eligible captures; no confirmed game or bye for %s",
				w.Season, w.Week, strings.Join(teams, ","))
		}
	}
}
