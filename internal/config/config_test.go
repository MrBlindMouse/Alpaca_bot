package config

import (
	"testing"
)

func TestLoadPaperFromEnv(t *testing.T) {
	t.Setenv("VERSION", "PAPER")
	t.Setenv("PAPER_KEY", "unit-test-key")
	t.Setenv("PAPER_SECRET", "unit-test-secret")
	t.Setenv("API_KEY", "live-key")
	t.Setenv("API_SECRET", "live-secret")
	t.Setenv("MARGIN", "0.2")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Version != "PAPER" || cfg.Margin != 0.2 {
		t.Fatalf("version %s margin %v", cfg.Version, cfg.Margin)
	}
	if cfg.Key != "unit-test-key" || cfg.Secret != "unit-test-secret" {
		t.Fatal("paper mode did not use PAPER_KEY / PAPER_SECRET")
	}
	if cfg.Key == "live-key" {
		t.Fatal("paper mode used the live key")
	}
	if cfg.ShrinkPolicy != "liquidate" || cfg.Beta != 1.1 || cfg.MinNotional != 1 {
		t.Fatalf("defaults %+v", cfg)
	}
	if cfg.StateFile != "data/paper/trading_state.json" || cfg.TickersFile != "data/paper/tickers.txt" {
		t.Fatalf("paper paths state=%q tickers=%q", cfg.StateFile, cfg.TickersFile)
	}
}

func TestDataPathsPerVersion(t *testing.T) {
	t.Setenv("PAPER_KEY", "k")
	t.Setenv("PAPER_SECRET", "s")
	t.Setenv("API_KEY", "lk")
	t.Setenv("API_SECRET", "ls")

	t.Setenv("VERSION", "PAPER")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LogFile != "data/paper/bot.log" {
		t.Fatalf("paper log %q", cfg.LogFile)
	}

	t.Setenv("VERSION", "LIVE")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StateFile != "data/live/trading_state.json" {
		t.Fatalf("live state %q", cfg.StateFile)
	}
}

func TestLoadRejectsBadShrink(t *testing.T) {
	t.Setenv("VERSION", "PAPER")
	t.Setenv("PAPER_KEY", "k")
	t.Setenv("PAPER_SECRET", "s")
	t.Setenv("SHRINK_POLICY", "hold")
	if _, err := Load(); err == nil {
		t.Fatal("expected error")
	}
}
