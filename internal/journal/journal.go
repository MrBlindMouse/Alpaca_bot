package journal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Trade struct {
	TS       time.Time `json:"ts"`
	Symbol   string    `json:"symbol"`
	Side     string    `json:"side"`
	Qty      float64   `json:"qty"`
	Price    float64   `json:"price"`
	Notional float64   `json:"notional"`
	Intent   string    `json:"intent"`
	OrderID  string    `json:"order_id,omitempty"`
}

type Order struct {
	TS         time.Time `json:"ts"`
	Symbol     string    `json:"symbol"`
	Side       string    `json:"side,omitempty"`
	Intent     string    `json:"intent"`
	Status     string    `json:"status"`
	Notional   float64   `json:"notional,omitempty"`
	LimitPrice float64   `json:"limit_price,omitempty"`
	Qty        float64   `json:"qty,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	OrderID    string    `json:"order_id,omitempty"`
	DryRun     bool      `json:"dry_run,omitempty"`
}

type Balance struct {
	TS       time.Time `json:"ts"`
	Equity   float64   `json:"equity"`
	Cash     float64   `json:"cash"`
	Tradable float64   `json:"tradable"`
	NActive  int       `json:"n_active"`
}

type Writer struct {
	mu       sync.Mutex
	trades   *os.File
	orders   *os.File
	balances *os.File
}

func Open(trades, orders, balances string) (*Writer, error) {
	tf, err := openAppend(trades)
	if err != nil {
		return nil, err
	}
	of, err := openAppend(orders)
	if err != nil {
		_ = tf.Close()
		return nil, err
	}
	bf, err := openAppend(balances)
	if err != nil {
		_ = tf.Close()
		_ = of.Close()
		return nil, err
	}
	return &Writer{trades: tf, orders: of, balances: bf}, nil
}

func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	e1 := w.trades.Close()
	e2 := w.orders.Close()
	e3 := w.balances.Close()
	if e1 != nil {
		return e1
	}
	if e2 != nil {
		return e2
	}
	return e3
}

func (w *Writer) Trade(rec Trade) error { return w.append(w.trades, rec) }
func (w *Writer) Order(rec Order) error { return w.append(w.orders, rec) }
func (w *Writer) Balance(rec Balance) error {
	return w.append(w.balances, rec)
}

func (w *Writer) append(f *os.File, rec any) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err = f.Write(b)
	return err
}

func openAppend(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
}

// Tail returns the last maxLines of path.
// ponytail: reads at most the last 256KB; switch to a reverse scan if logs get huge.
func Tail(path string, maxLines int) ([]string, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const capBytes = 256 * 1024
	start := int64(0)
	if info.Size() > capBytes {
		start = info.Size() - capBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if start > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	text := strings.TrimRight(string(b), "\n")
	if text == "" {
		return nil, nil
	}
	lines := strings.Split(text, "\n")
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return lines, nil
}
