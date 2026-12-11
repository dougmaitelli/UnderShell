package main

import (
	"os"
	"path/filepath"
	"testing"

	"sshrpg/src/config"
)

func TestConfiguredDatabaseURLNeverCreatesSQLite(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("DATABASE_PATH", "fallback.db")
	for _, value := range []string{"typo.db", "", "postgres:///game?host=" + filepath.Join(dir, "missing.sock")} {
		t.Setenv("DATABASE_URL", value)
		db, err := openDatabase(config.Load())
		if err == nil {
			_ = db.Close()
			t.Fatal("invalid or unavailable DATABASE_URL started a database")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("unexpected database files: %v (read error: %v)", entries, err)
	}
}
