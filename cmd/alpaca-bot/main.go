package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"alpaca-bot/internal/alpaca"
	"alpaca-bot/internal/bot"
	"alpaca-bot/internal/config"
	"alpaca-bot/internal/market"
	"alpaca-bot/internal/tui"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "alpaca-bot: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		usage()
		if len(args) == 0 {
			return errors.New("missing command")
		}
		return nil
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dry := fs.Bool("dry-run", false, "log orders without submitting them")
	once := fs.Bool("once", false, "run a single tick, then exit")
	force := fs.Bool("force", false, "one tick: trade each active name to its target (skips gaps under the broker minimum)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if *dry {
		cfg.DryRun = true
	}
	if _, err := market.Location(); err != nil {
		return fmt.Errorf("America/New_York timezone: %w", err)
	}
	switch args[0] {
	case "run":
		return start(cfg, true, *once || *force, *force)
	case "tui":
		if *once || *force {
			return errors.New("--once and --force apply to run")
		}
		return start(cfg, false, false, false)
	default:
		usage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func start(cfg config.Config, console, once, force bool) error {
	logger, closeLog, err := openLogger(cfg.LogFile, console, cfg.LogLevel)
	if err != nil {
		return err
	}
	defer closeLog()
	if cfg.Version == "LIVE" && !cfg.DryRun {
		fmt.Fprintln(os.Stderr, "alpaca-bot: LIVE — orders go to the real account")
	}
	logger.Info("start", "version", cfg.Version, "dry_run", cfg.DryRun, "tickers", cfg.TickersFile)
	loop, err := bot.New(cfg, alpaca.New(cfg.Version, cfg.Key, cfg.Secret), logger)
	if err != nil {
		return err
	}
	defer loop.Close()
	if force {
		loop.ForceBook()
		logger.Info("force-balance armed")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if console {
		return loop.Run(ctx, once)
	}
	return tui.Run(ctx, loop)
}

func openLogger(path string, console bool, level slog.Level) (*slog.Logger, func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, nil, err
	}
	var w io.Writer = f
	if console {
		w = io.MultiWriter(f, os.Stderr)
	}
	log := slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level}))
	return log, func() { _ = f.Close() }, nil
}

func usage() {
	fmt.Fprint(os.Stderr, `alpaca-bot is an equal-dollar rebalancer.

Usage:
  alpaca-bot run [--dry-run] [--once] [--force]
  alpaca-bot tui [--dry-run]

run   headless loop
tui   keyboard UI (dashboard, positions, trades, logs, settings, calc)
--dry-run  record orders in the journal and do not submit them
--once     single tick, then exit
--force    one tick that trades each active name to its target; gaps under the broker minimum are skipped. Requires an open session.
`)
}
