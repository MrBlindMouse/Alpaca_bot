package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const Version = 2

type Ticker struct {
	Symbol     string  `json:"symbol"`
	Active     bool    `json:"active"`
	Difference float64 `json:"difference"`
	PeakDiff   float64 `json:"peak_diff"`
}

type Quarantine struct {
	Symbol string `json:"symbol"`
	Reason string `json:"reason"`
}

type LimitOrder struct {
	ID            string    `json:"id"`
	Symbol        string    `json:"symbol"`
	Side          string    `json:"side"`
	Intent        string    `json:"intent"`
	LimitPrice    float64   `json:"limit_price,omitempty"`
	Qty           float64   `json:"qty,omitempty"`
	Placed        time.Time `json:"placed"`
	FilledQty     float64   `json:"filled_qty"`
	DecisionPrice float64   `json:"decision_price,omitempty"`
}

type AssetCheck struct {
	OK      bool      `json:"ok"`
	Reason  string    `json:"reason,omitempty"`
	Checked time.Time `json:"checked"`
}

type State struct {
	Version         int                   `json:"version"`
	Tickers         []Ticker              `json:"tickers"`
	NActive         int                   `json:"n_active"`
	LastEquity      float64               `json:"last_equity"`
	Margin          float64               `json:"margin"`
	MarginOverride  bool                  `json:"margin_override"`
	Quarantine      []Quarantine          `json:"quarantine"`
	LimitOrders     []LimitOrder          `json:"limit_orders"`
	PendingShrink   []string              `json:"pending_shrink"`
	CircuitOpen     bool                  `json:"circuit_open"`
	CircuitFailures int                   `json:"circuit_failures"`
	LastBalance     time.Time             `json:"last_balance"`
	Assets          map[string]AssetCheck `json:"assets"`
}

func Load(path string) (State, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return State{Version: Version, Assets: map[string]AssetCheck{}}, nil
	}
	if err != nil {
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return State{}, err
	}
	if st.Version > Version {
		return State{}, errVersion(st.Version)
	}
	if st.Assets == nil {
		st.Assets = map[string]AssetCheck{}
	}
	st.Version = Version
	return st, nil
}

type errVersion int

func (e errVersion) Error() string {
	return fmt.Sprintf("trading state version %d is newer than this binary", int(e))
}

func Save(path string, st State) error {
	st.Version = Version
	if st.Assets == nil {
		st.Assets = map[string]AssetCheck{}
	}
	if st.Tickers == nil {
		st.Tickers = []Ticker{}
	}
	if st.Quarantine == nil {
		st.Quarantine = []Quarantine{}
	}
	if st.LimitOrders == nil {
		st.LimitOrders = []LimitOrder{}
	}
	if st.PendingShrink == nil {
		st.PendingShrink = []string{}
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return atomicWrite(path, b)
}

func atomicWrite(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}
