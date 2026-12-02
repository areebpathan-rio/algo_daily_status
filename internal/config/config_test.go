package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSTAT01_ConfigValidationFailsFast(t *testing.T) {
	t.Setenv("GOOGLE_CLIENT_ID", "")
	t.Setenv("GOOGLE_CLIENT_SECRET", "sec")
	t.Setenv("GOOGLE_CHAT_SPACE_ID", "spaces/AAQANHyHZ4w")
	if _, err := Load(""); err == nil {
		t.Fatal("expected error when GOOGLE_CLIENT_ID is empty")
	}

	t.Setenv("GOOGLE_CLIENT_ID", "cid")
	t.Setenv("GOOGLE_CLIENT_SECRET", "")
	if _, err := Load(""); err == nil {
		t.Fatal("expected error when GOOGLE_CLIENT_SECRET is empty")
	}

	t.Setenv("GOOGLE_CLIENT_SECRET", "sec")
	t.Setenv("GOOGLE_CHAT_SPACE_ID", "invalid-space")
	if _, err := Load(""); err == nil {
		t.Fatal("expected error when GOOGLE_CHAT_SPACE_ID lacks 'spaces/' prefix")
	}

	t.Setenv("GOOGLE_CHAT_SPACE_ID", "spaces/AAQANHyHZ4w")
	t.Setenv("POLL_INTERVAL_SECONDS", "2")
	if _, err := Load(""); err == nil {
		t.Fatal("expected error when POLL_INTERVAL_SECONDS is below 5")
	}

	t.Setenv("POLL_INTERVAL_SECONDS", "15")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("unexpected error with valid config: %v", err)
	}
	if cfg.SpaceID != "spaces/AAQANHyHZ4w" {
		t.Fatalf("got space %q, want spaces/AAQANHyHZ4w", cfg.SpaceID)
	}
}

func TestPORT01_PORT02_PortableJSONConfigRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")

	cfg := Default(tmp)
	cfg.Name = "Areeb"
	cfg.EmailID = "areeb@example.com"
	cfg.ClientID = "cid"
	cfg.ClientSecret = "csec"
	cfg.SpaceID = "spaces/AAQANHyHZ4w"
	cfg.MorningTime = "09:45"
	cfg.NoonTime = "13:15"
	cfg.EODTime = "18:45"
	cfg.SnoozeMinutes = 5
	cfg.FallbackMinutes = 7
	cfg.DefaultPriority = "H"
	cfg.GrammarCheck = false
	cfg.RephraseCheck = true
	cfg.AskNextDaySchedule = false
	cfg.BackgroundRun = false

	if err := SaveJSON(cfgPath, cfg); err != nil {
		t.Fatalf("SaveJSON failed: %v", err)
	}

	loaded, err := LoadJSON(cfgPath, tmp)
	if err != nil {
		t.Fatalf("LoadJSON failed: %v", err)
	}
	if loaded.Name != "Areeb" || loaded.DefaultPriority != "H" || loaded.SnoozeMinutes != 5 || loaded.BackgroundRun {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}
	if loaded.LogLocation != filepath.Join(tmp, "logs") {
		t.Fatalf("expected portable log location %q, got %q", filepath.Join(tmp, "logs"), loaded.LogLocation)
	}

	loaded.DefaultPriority = "X"
	if err := loaded.Validate(true); err == nil {
		t.Fatal("expected error for invalid priority X")
	}
}

func TestMigrateLegacyHistory(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "IFB_Daily_Status_History.md")
	target := filepath.Join(dir, defaultHistoryFile)
	if err := os.WriteFile(legacy, []byte("# IFB Daily Status History\n"), 0644); err != nil {
		t.Fatal(err)
	}

	moved, err := MigrateLegacyHistory(target)
	if err != nil || !moved {
		t.Fatalf("expected legacy file to be moved, moved=%v err=%v", moved, err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("expected %s to exist: %v", target, err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("expected legacy file to be gone, stat err=%v", err)
	}

	// Second call: target exists, nothing to do.
	if moved, err := MigrateLegacyHistory(target); err != nil || moved {
		t.Fatalf("expected no-op, moved=%v err=%v", moved, err)
	}

	// Custom history file names are never touched.
	if err := os.WriteFile(legacy, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if moved, _ := MigrateLegacyHistory(filepath.Join(dir, "custom.md")); moved {
		t.Fatal("expected custom history path to be left alone")
	}
}
