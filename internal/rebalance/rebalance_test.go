package rebalance

import (
	"math"
	"testing"
)

func TestDesignExample(t *testing.T) {
	const m, beta, minN = 0.10, 1.1, 1.0
	tMin := TMin(minN, m, beta)
	if math.Abs(tMin-11) > 1e-9 {
		t.Fatalf("tMin %v", tMin)
	}
	if got := NMax(25000, tMin, m); got != 2164 {
		t.Fatalf("NMax 25000 = %d", got)
	}
	if got := NActive(25000, 50, m, beta, minN); got != 50 {
		t.Fatalf("capped = %d", got)
	}
	if got := NActive(200, 50, m, beta, minN); got != 17 {
		t.Fatalf("NActive 200 = %d", got)
	}
	want := 200 / (17 * (1 + m/2))
	if math.Abs(BaseBalance(200, 17, m)-want) > 1e-9 {
		t.Fatalf("base %v", BaseBalance(200, 17, m))
	}
	if NActive(10, 50, m, beta, minN) != 0 {
		t.Fatal("small account should be flat")
	}
}

func TestDecide(t *testing.T) {
	base := Input{Qty: 1, MV: 10, Target: 10, Margin: 0.10, MinNotional: 1}
	inside := base
	inside.MV = 10.5 // diff 0.05
	if g := Decide(inside); g.Kind != "" || g.Gate != GateBelow || g.Peak != 0 {
		t.Fatalf("inside %+v", g)
	}

	ext := base
	ext.MV = 12 // diff 0.20
	got := Decide(ext)
	if got.Kind != "" || got.Gate != GateTrack || math.Abs(got.Peak-0.20) > 1e-9 {
		t.Fatalf("extend %+v", got)
	}

	retrace := base
	retrace.Peak = 0.25
	retrace.MV = 11.4 // diff 0.14, retrace 0.11
	got = Decide(retrace)
	if got.Kind != KindSell || got.Gate != GateRetrace {
		t.Fatalf("retrace %+v", got)
	}

	down := base
	down.Peak = -0.25
	down.MV = 8.6 // diff -0.14
	got = Decide(down)
	if got.Kind != KindBuy || got.Side != "buy" {
		t.Fatalf("buy retrace %+v", got)
	}

	flat := base
	flat.Qty = 0
	flat.MV = 0
	got = Decide(flat)
	if got.Kind != KindInitial || got.Side != "buy" || math.Abs(got.Notional-10) > 1e-9 {
		t.Fatalf("initial %+v", got)
	}

	force := inside
	force.Force = true
	force.MV = 20
	got = Decide(force)
	if got.Kind != KindForce || got.Side != "sell" || math.Abs(got.Notional-10) > 1e-9 {
		t.Fatalf("force %+v", got)
	}

	still := base
	still.Peak = 0.25
	still.MV = 12.275 // diff 0.2275, retrace 0.0225 < 0.25*0.10
	got = Decide(still)
	if got.Kind != "" || got.Gate != GateTrack || math.Abs(got.Peak-0.25) > 1e-9 {
		t.Fatalf("still tracking %+v", got)
	}

	early := base
	early.Peak = 0.25
	early.MV = 12 // diff 0.20, retrace 0.05 >= 0.025
	got = Decide(early)
	if got.Kind != KindSell || got.Gate != GateRetrace {
		t.Fatalf("proportional retrace %+v", got)
	}

	smallPeak := base
	smallPeak.Peak = 0.11
	smallPeak.MV = 10.99 // diff 0.099, inside band before retrace threshold
	got = Decide(smallPeak)
	if got.Gate != GateBelow || got.Peak != 0 {
		t.Fatalf("small peak dies in dead band %+v", got)
	}
}

func TestDroppedAndOrder(t *testing.T) {
	pool := []string{"A", "B", "C", "D"}
	was := map[string]bool{"A": true, "B": true, "C": true, "D": true, "Z": true}
	got := Dropped(pool, was, 2)
	want := []string{"C", "D", "Z"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v", got)
		}
	}
	ordered := OrderByPool(pool, []string{"D", "B", "C"})
	if ordered[0] != "B" || ordered[1] != "C" || ordered[2] != "D" {
		t.Fatalf("order %v", ordered)
	}
}

func TestLimitPrice(t *testing.T) {
	if math.Abs(LimitPrice("buy", 100)-100.50) > 1e-9 {
		t.Fatalf("buy %v", LimitPrice("buy", 100))
	}
	if math.Abs(LimitPrice("sell", 100)-99.50) > 1e-9 {
		t.Fatalf("sell %v", LimitPrice("sell", 100))
	}
}
