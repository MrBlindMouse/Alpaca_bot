package config

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	Version      string
	Key          string
	Secret       string
	Margin       float64
	TickersFile  string
	MinNotional  float64
	Beta         float64
	ShrinkPolicy string
	DryRun       bool
	LogFile      string
	LogLevel     slog.Level
	StateFile    string
	TradesFile   string
	OrdersFile   string
	BalancesFile string
	WebhookURL   string
	CircuitMax   int
	SlippageMax  float64
	Tick         time.Duration
}

func Load() (Config, error) {
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		return Config{}, err
	}
	var c Config
	c.Version = strings.ToUpper(getenv("VERSION", "PAPER"))
	if c.Version != "PAPER" && c.Version != "LIVE" {
		return Config{}, fmt.Errorf("VERSION must be PAPER or LIVE")
	}
	if c.Version == "PAPER" {
		c.Key = strings.TrimSpace(os.Getenv("PAPER_KEY"))
		c.Secret = strings.TrimSpace(os.Getenv("PAPER_SECRET"))
		if c.Key == "" || c.Secret == "" {
			return Config{}, fmt.Errorf("PAPER_KEY and PAPER_SECRET are required when VERSION=PAPER")
		}
	} else {
		c.Key = strings.TrimSpace(os.Getenv("API_KEY"))
		c.Secret = strings.TrimSpace(os.Getenv("API_SECRET"))
		if c.Key == "" || c.Secret == "" {
			return Config{}, fmt.Errorf("API_KEY and API_SECRET are required when VERSION=LIVE")
		}
	}
	var err error
	if c.Margin, err = parseFloat("MARGIN", 0.10); err != nil {
		return Config{}, err
	}
	if c.Margin <= 0 || c.Margin >= 1 {
		return Config{}, fmt.Errorf("MARGIN must be between 0 and 1")
	}
	if c.MinNotional, err = parseFloat("ALPACA_MIN_NOTIONAL", 1); err != nil {
		return Config{}, err
	}
	if c.MinNotional <= 0 {
		return Config{}, fmt.Errorf("ALPACA_MIN_NOTIONAL must be positive")
	}
	if c.Beta, err = parseFloat("SLICE_SAFETY_BUFFER", 1.1); err != nil {
		return Config{}, err
	}
	if c.Beta < 1 {
		return Config{}, fmt.Errorf("SLICE_SAFETY_BUFFER must be >= 1")
	}
	c.ShrinkPolicy = strings.ToLower(getenv("SHRINK_POLICY", "liquidate"))
	if c.ShrinkPolicy != "liquidate" {
		return Config{}, fmt.Errorf("SHRINK_POLICY %q is not supported", c.ShrinkPolicy)
	}
	c.TickersFile = getenv("TICKERS_FILE", dataFile(c.Version, "tickers.txt"))
	c.LogFile = getenv("LOG_FILE", dataFile(c.Version, "bot.log"))
	c.StateFile = getenv("STATE_FILE", dataFile(c.Version, "trading_state.json"))
	c.TradesFile = getenv("TRADES_FILE", dataFile(c.Version, "trades.jsonl"))
	c.OrdersFile = getenv("ORDERS_FILE", dataFile(c.Version, "orders.jsonl"))
	c.BalancesFile = getenv("BALANCES_FILE", dataFile(c.Version, "balances.jsonl"))
	c.WebhookURL = strings.TrimSpace(os.Getenv("WEBHOOK_URL"))
	if c.DryRun, err = parseBool("DRY_RUN", false); err != nil {
		return Config{}, err
	}
	secs, err := parseFloat("TICK_SECONDS", 60)
	if err != nil {
		return Config{}, err
	}
	if secs < 1 {
		return Config{}, fmt.Errorf("TICK_SECONDS must be >= 1")
	}
	c.Tick = time.Duration(secs * float64(time.Second))
	if c.CircuitMax, err = parseInt("CIRCUIT_MAX_FAILURES", 5); err != nil {
		return Config{}, err
	}
	if c.CircuitMax < 0 {
		return Config{}, fmt.Errorf("CIRCUIT_MAX_FAILURES must be >= 0")
	}
	pct, err := parseFloat("SLIPPAGE_MAX_PCT", 0)
	if err != nil {
		return Config{}, err
	}
	if pct < 0 {
		return Config{}, fmt.Errorf("SLIPPAGE_MAX_PCT must be >= 0")
	}
	c.SlippageMax = pct / 100
	c.LogLevel, err = parseLevel(getenv("LOG_LEVEL", "INFO"))
	if err != nil {
		return Config{}, err
	}
	return c, nil
}

// dataFile is the default path for runtime data: ./data/paper/... or ./data/live/...
func dataFile(version, name string) string {
	return filepath.Join("data", strings.ToLower(version), name)
}

func getenv(k, def string) string {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	return v
}

func parseFloat(k string, def float64) (float64, error) {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", k, err)
	}
	return n, nil
}

func parseInt(k string, def int) (int, error) {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", k, err)
	}
	return n, nil
}

func parseBool(k string, def bool) (bool, error) {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s: %w", k, err)
	}
	return b, nil
}

func parseLevel(s string) (slog.Level, error) {
	switch strings.ToUpper(s) {
	case "DEBUG":
		return slog.LevelDebug, nil
	case "INFO":
		return slog.LevelInfo, nil
	case "WARN", "WARNING":
		return slog.LevelWarn, nil
	case "ERROR":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("LOG_LEVEL %q", s)
	}
}
