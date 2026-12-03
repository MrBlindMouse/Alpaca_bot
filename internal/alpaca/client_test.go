package alpaca

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"alpaca-bot/internal/broker"
	"alpaca-bot/internal/market"
)

func TestClientReadsAndOrders(t *testing.T) {
	var last map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("APCA-API-KEY-ID") != "k" || r.Header.Get("APCA-API-SECRET-KEY") != "s" {
			http.Error(w, "nope", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/v2/account":
			_, _ = io.WriteString(w, `{"equity":"25000.5","cash":"1000.25"}`)
		case r.URL.Path == "/v2/positions":
			_, _ = io.WriteString(w, `[{"symbol":"AAPL","qty":"1.5","market_value":"300.00"}]`)
		case r.URL.Path == "/v2/assets/AAPL":
			_, _ = io.WriteString(w, `{"class":"us_equity","status":"active","tradable":true,"fractionable":true}`)
		case r.URL.Path == "/v2/assets/BRK.B":
			_, _ = io.WriteString(w, `{"class":"us_equity","status":"active","tradable":true,"fractionable":false}`)
		case r.URL.Path == "/v2/assets/NOPE":
			http.NotFound(w, r)
		case r.URL.Path == "/v2/stocks/snapshots":
			_, _ = io.WriteString(w, `{"AAPL":{"minuteBar":{"vw":150.25,"c":150},"latestTrade":{"p":151}}}`)
		case r.URL.Path == "/v2/clock":
			_, _ = io.WriteString(w, `{"timestamp":"2026-12-02T15:00:00-05:00","is_open":true}`)
		case r.URL.Path == "/v2/calendar":
			_, _ = io.WriteString(w, `[{"date":"2026-12-02","open":"09:30","close":"16:00"}]`)
		case r.URL.Path == "/v2/orders" && r.Method == http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&last)
			_, _ = io.WriteString(w, `{"id":"oid","symbol":"AAPL","side":"buy","status":"accepted","filled_qty":"0"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := newClient(srv.URL, srv.URL, "k", "s", srv.Client())

	acct, err := c.Account(context.Background())
	if err != nil || acct.Equity != 25000.5 || acct.Cash != 1000.25 {
		t.Fatalf("account %+v %v", acct, err)
	}
	pos, err := c.Positions(context.Background())
	if err != nil || len(pos) != 1 || pos[0].Qty != 1.5 {
		t.Fatalf("positions %+v %v", pos, err)
	}
	ok, reason, err := c.Asset(context.Background(), "AAPL")
	if err != nil || !ok || reason != "" {
		t.Fatalf("asset %v %s %v", ok, reason, err)
	}
	ok, reason, err = c.Asset(context.Background(), "BRK.B")
	if err != nil || ok || reason != "not fractionable" {
		t.Fatalf("brk %v %s %v", ok, reason, err)
	}
	ok, reason, err = c.Asset(context.Background(), "NOPE")
	if err != nil || ok || reason != "unknown" {
		t.Fatalf("missing %v %s %v", ok, reason, err)
	}
	px, err := c.Snapshots(context.Background(), []string{"AAPL"})
	if err != nil || px["AAPL"] != 150.25 {
		t.Fatalf("px %+v %v", px, err)
	}
	clk, err := c.Clock(context.Background())
	if err != nil || !clk.IsOpen || market.Classify(clk) != market.Open {
		t.Fatalf("clock %+v %v", clk, err)
	}
	if _, err := c.SubmitMarket(context.Background(), broker.OrderRequest{Symbol: "AAPL", Side: broker.Buy, Notional: 11.5}); err != nil {
		t.Fatal(err)
	}
	if _, ok := last["extended_hours"]; ok {
		t.Fatalf("market order set extended_hours: %#v", last)
	}
	if last["notional"] != "11.50" || last["type"] != "market" {
		t.Fatalf("market body %#v", last)
	}
	if _, err := c.SubmitLimit(context.Background(), broker.OrderRequest{Symbol: "AAPL", Side: broker.Buy, Qty: 0.1, LimitPrice: 150.5}); err != nil {
		t.Fatal(err)
	}
	if last["extended_hours"] != true || last["type"] != "limit" || last["qty"] == "" {
		t.Fatalf("limit body %#v", last)
	}
}

func TestClientOrderIDFits(t *testing.T) {
	c := newClient("http://example", "http://example", "k", "s", http.DefaultClient)
	id := c.clientID("ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
	if len(id) > 48 {
		t.Fatalf("len %d %q", len(id), id)
	}
	id2 := c.clientID("AAPL")
	if len(id2) > 48 || id2 == id || !strings.HasPrefix(id2, "ab-AAPL-") {
		t.Fatalf("%s %s", id, id2)
	}
}

func TestWrappedSnapshot(t *testing.T) {
	snaps, err := parseSnaps([]byte(`{"snapshots":{"MSFT":{"minuteBar":{"vw":0,"c":20},"latestTrade":{"p":21}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if snaps["MSFT"].price() != 20 {
		t.Fatalf("price %v", snaps["MSFT"].price())
	}
}

func TestAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"no"}`, http.StatusForbidden)
	}))
	defer srv.Close()
	c := newClient(srv.URL, srv.URL, "k", "s", srv.Client())
	_, err := c.Account(context.Background())
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatal(err)
	}
}
