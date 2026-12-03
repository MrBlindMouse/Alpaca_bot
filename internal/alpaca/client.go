package alpaca

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"alpaca-bot/internal/broker"
	"alpaca-bot/internal/market"
)

type Client struct {
	base   string
	data   string
	key    string
	secret string
	http   *http.Client

	mu       sync.Mutex
	calDay   string
	calOK    bool
	cal      *calDTO
	orderSeq atomic.Uint64
}

func New(version, key, secret string) *Client {
	base := "https://api.alpaca.markets"
	if strings.EqualFold(version, "PAPER") {
		base = "https://paper-api.alpaca.markets"
	}
	return newClient(base, "https://data.alpaca.markets", key, secret, &http.Client{
		Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	})
}

func newClient(base, data, key, secret string, hc *http.Client) *Client {
	return &Client{base: strings.TrimRight(base, "/"), data: strings.TrimRight(data, "/"), key: key, secret: secret, http: hc}
}

var _ broker.Broker = (*Client)(nil)

func (c *Client) Account(ctx context.Context) (broker.Account, error) {
	var dto struct {
		Equity flex `json:"equity"`
		Cash   flex `json:"cash"`
	}
	if err := c.do(ctx, http.MethodGet, c.base+"/v2/account", nil, &dto); err != nil {
		return broker.Account{}, err
	}
	return broker.Account{Equity: float64(dto.Equity), Cash: float64(dto.Cash)}, nil
}

func (c *Client) Positions(ctx context.Context) ([]broker.Position, error) {
	var dtos []struct {
		Symbol string `json:"symbol"`
		Qty    flex   `json:"qty"`
		MV     flex   `json:"market_value"`
	}
	if err := c.do(ctx, http.MethodGet, c.base+"/v2/positions", nil, &dtos); err != nil {
		return nil, err
	}
	out := make([]broker.Position, 0, len(dtos))
	for _, d := range dtos {
		out = append(out, broker.Position{Symbol: d.Symbol, Qty: float64(d.Qty), MarketValue: float64(d.MV)})
	}
	return out, nil
}

func (c *Client) Asset(ctx context.Context, symbol string) (bool, string, error) {
	var a struct {
		Class        string `json:"class"`
		Status       string `json:"status"`
		Tradable     bool   `json:"tradable"`
		Fractionable bool   `json:"fractionable"`
	}
	err := c.do(ctx, http.MethodGet, c.base+"/v2/assets/"+url.PathEscape(symbol), nil, &a)
	if err != nil {
		var he *broker.HTTPError
		if errors.As(err, &he) && he.Status == http.StatusNotFound {
			return false, "unknown", nil
		}
		return false, "", err
	}
	switch {
	case a.Class != "us_equity":
		return false, "not us equity", nil
	case a.Status != "active":
		return false, "inactive", nil
	case !a.Tradable:
		return false, "not tradable", nil
	case !a.Fractionable:
		return false, "not fractionable", nil
	default:
		return true, "", nil
	}
}

func (c *Client) Snapshots(ctx context.Context, symbols []string) (map[string]float64, error) {
	out := make(map[string]float64, len(symbols))
	for i := 0; i < len(symbols); i += 50 {
		j := i + 50
		if j > len(symbols) {
			j = len(symbols)
		}
		part, err := c.snapshots(ctx, symbols[i:j])
		if err != nil {
			return nil, err
		}
		for k, v := range part {
			out[k] = v
		}
	}
	return out, nil
}

func (c *Client) snapshots(ctx context.Context, symbols []string) (map[string]float64, error) {
	q := url.Values{}
	q.Set("symbols", strings.Join(symbols, ","))
	q.Set("feed", "iex")
	body, err := c.doRaw(ctx, http.MethodGet, c.data+"/v2/stocks/snapshots?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	snaps, err := parseSnaps(body)
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(snaps))
	for sym, s := range snaps {
		out[sym] = s.price()
	}
	return out, nil
}

type snapDTO struct {
	MinuteBar   bar `json:"minuteBar"`
	LatestTrade struct {
		P flex `json:"p"`
	} `json:"latestTrade"`
}

type bar struct {
	VW flex `json:"vw"`
	C  flex `json:"c"`
}

func (s snapDTO) price() float64 {
	if s.MinuteBar.VW > 0 {
		return float64(s.MinuteBar.VW)
	}
	if s.MinuteBar.C > 0 {
		return float64(s.MinuteBar.C)
	}
	if s.LatestTrade.P > 0 {
		return float64(s.LatestTrade.P)
	}
	return 0
}

func parseSnaps(body []byte) (map[string]snapDTO, error) {
	var wrap struct {
		Snapshots map[string]snapDTO `json:"snapshots"`
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		return nil, err
	}
	if len(wrap.Snapshots) > 0 {
		return wrap.Snapshots, nil
	}
	var direct map[string]snapDTO
	if err := json.Unmarshal(body, &direct); err != nil {
		return nil, err
	}
	delete(direct, "snapshots")
	return direct, nil
}

func (c *Client) Clock(ctx context.Context) (market.Clock, error) {
	var dto struct {
		Timestamp time.Time `json:"timestamp"`
		IsOpen    bool      `json:"is_open"`
	}
	if err := c.do(ctx, http.MethodGet, c.base+"/v2/clock", nil, &dto); err != nil {
		return market.Clock{}, err
	}
	loc, err := market.Location()
	if err != nil {
		return market.Clock{}, err
	}
	now := dto.Timestamp
	if now.IsZero() {
		now = time.Now()
	}
	day := now.In(loc).Format("2006-01-02")
	cal, err := c.calendar(ctx, day)
	if err != nil {
		return market.Clock{}, err
	}
	clk := market.Clock{Now: now, IsOpen: dto.IsOpen, TradingDay: cal != nil}
	if cal != nil {
		openAt, err1 := time.ParseInLocation("2006-01-02 15:04", cal.Date+" "+cal.Open, loc)
		closeAt, err2 := time.ParseInLocation("2006-01-02 15:04", cal.Date+" "+cal.Close, loc)
		if err1 != nil || err2 != nil {
			return market.Clock{}, fmt.Errorf("calendar session time")
		}
		clk.SessionOpen = openAt
		clk.SessionClose = closeAt
	}
	return clk, nil
}

type calDTO struct {
	Date  string `json:"date"`
	Open  string `json:"open"`
	Close string `json:"close"`
}

func (c *Client) calendar(ctx context.Context, day string) (*calDTO, error) {
	c.mu.Lock()
	if c.calOK && c.calDay == day {
		d := c.cal
		c.mu.Unlock()
		return d, nil
	}
	c.mu.Unlock()
	var days []calDTO
	u := c.base + "/v2/calendar?start=" + day + "&end=" + day
	if err := c.do(ctx, http.MethodGet, u, nil, &days); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calDay = day
	c.calOK = true
	if len(days) == 0 {
		c.cal = nil
	} else {
		d := days[0]
		c.cal = &d
	}
	return c.cal, nil
}

func (c *Client) SubmitMarket(ctx context.Context, req broker.OrderRequest) (broker.Order, error) {
	body := orderBody{
		Symbol:   req.Symbol,
		Side:     string(req.Side),
		Type:     "market",
		TIF:      "day",
		Notional: strconv.FormatFloat(req.Notional, 'f', 2, 64),
		ClientID: c.clientID(req.Symbol),
	}
	return c.submit(ctx, body)
}

func (c *Client) SubmitLimit(ctx context.Context, req broker.OrderRequest) (broker.Order, error) {
	ext := true
	body := orderBody{
		Symbol:   req.Symbol,
		Side:     string(req.Side),
		Type:     "limit",
		TIF:      "day",
		Qty:      fmtQty(req.Qty),
		Limit:    fmtPx(req.LimitPrice),
		Extended: &ext,
		ClientID: c.clientID(req.Symbol),
	}
	return c.submit(ctx, body)
}

func (c *Client) submit(ctx context.Context, body orderBody) (broker.Order, error) {
	var dto orderDTO
	if err := c.do(ctx, http.MethodPost, c.base+"/v2/orders", body, &dto); err != nil {
		return broker.Order{}, err
	}
	return dto.order(), nil
}

func (c *Client) ClosePosition(ctx context.Context, symbol string) (broker.Order, error) {
	var dto orderDTO
	u := c.base + "/v2/positions/" + url.PathEscape(symbol)
	if err := c.do(ctx, http.MethodDelete, u, nil, &dto); err != nil {
		return broker.Order{}, err
	}
	return dto.order(), nil
}

func (c *Client) GetOrder(ctx context.Context, id string) (broker.Order, error) {
	var dto orderDTO
	u := c.base + "/v2/orders/" + url.PathEscape(id)
	if err := c.do(ctx, http.MethodGet, u, nil, &dto); err != nil {
		return broker.Order{}, err
	}
	return dto.order(), nil
}

func (c *Client) Cancel(ctx context.Context, id string) error {
	u := c.base + "/v2/orders/" + url.PathEscape(id)
	return c.do(ctx, http.MethodDelete, u, nil, nil)
}

type orderBody struct {
	Symbol   string `json:"symbol"`
	Side     string `json:"side"`
	Type     string `json:"type"`
	TIF      string `json:"time_in_force"`
	Notional string `json:"notional,omitempty"`
	Qty      string `json:"qty,omitempty"`
	Limit    string `json:"limit_price,omitempty"`
	Extended *bool  `json:"extended_hours,omitempty"`
	ClientID string `json:"client_order_id,omitempty"`
}

type orderDTO struct {
	ID          string    `json:"id"`
	Symbol      string    `json:"symbol"`
	Side        string    `json:"side"`
	Status      string    `json:"status"`
	FilledQty   flex      `json:"filled_qty"`
	FilledAvg   flex      `json:"filled_avg_price"`
	Notional    flex      `json:"notional"`
	LimitPrice  flex      `json:"limit_price"`
	SubmittedAt time.Time `json:"submitted_at"`
}

func (d orderDTO) order() broker.Order {
	return broker.Order{
		ID:          d.ID,
		Symbol:      d.Symbol,
		Side:        broker.Side(d.Side),
		Status:      d.Status,
		FilledQty:   float64(d.FilledQty),
		FilledAvg:   float64(d.FilledAvg),
		Notional:    float64(d.Notional),
		LimitPrice:  float64(d.LimitPrice),
		SubmittedAt: d.SubmittedAt,
	}
}

func (c *Client) clientID(symbol string) string {
	// Alpaca rejects client_order_id longer than 48. Keep the unique tail.
	const max = 48
	tail := fmt.Sprintf("-%d-%d", time.Now().UnixNano(), c.orderSeq.Add(1))
	var b strings.Builder
	b.WriteString("ab-")
	for _, r := range symbol {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			continue
		}
		if b.Len()+utf8.RuneLen(r)+len(tail) > max {
			break
		}
		b.WriteRune(r)
	}
	b.WriteString(tail)
	s := b.String()
	if len(s) > max {
		return s[len(s)-max:]
	}
	return s
}

func fmtPx(p float64) string {
	if p >= 1 {
		return strconv.FormatFloat(p, 'f', 2, 64)
	}
	return strconv.FormatFloat(p, 'f', 4, 64)
}

func fmtQty(q float64) string {
	s := strconv.FormatFloat(q, 'f', 9, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

type flex float64

func (f *flex) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*f = 0
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s == "" {
			*f = 0
			return nil
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return err
		}
		*f = flex(v)
		return nil
	}
	v, err := strconv.ParseFloat(string(b), 64)
	if err != nil {
		return err
	}
	*f = flex(v)
	return nil
}

func (c *Client) do(ctx context.Context, method, u string, in any, out any) error {
	body, err := c.doRaw(ctx, method, u, in)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode %s: %w", u, err)
	}
	return nil
}

func (c *Client) doRaw(ctx context.Context, method, u string, in any) ([]byte, error) {
	var payload []byte
	if in != nil {
		var err error
		payload, err = json.Marshal(in)
		if err != nil {
			return nil, err
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		var rdr io.Reader
		if payload != nil {
			rdr = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, rdr)
		if err != nil {
			return nil, err
		}
		req.Header.Set("APCA-API-KEY-ID", c.key)
		req.Header.Set("APCA-API-SECRET-KEY", c.secret)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "alpaca-bot")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt == 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
			}
			continue
		}
		if resp.StatusCode >= 300 {
			return nil, &broker.HTTPError{Status: resp.StatusCode, Message: apiMessage(b)}
		}
		return b, nil
	}
	return nil, fmt.Errorf("broker request failed")
}

func apiMessage(b []byte) string {
	var m struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &m) == nil && m.Message != "" {
		return m.Message
	}
	s := string(b)
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}
