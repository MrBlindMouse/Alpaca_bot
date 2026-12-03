package rebalance

import (
	"math"
	"sort"
)

const (
	KindInitial = "rebalance_initial"
	KindBuy     = "rebalance_buy"
	KindSell    = "rebalance_sell"
	KindForce   = "rebalance_force"

	GateBelow   = "below_margin"
	GateTrack   = "tracking_peak_diff"
	GateRetrace = "retrace"
)

// Input is one symbol on one tick. Peak is the prior extreme difference
// (market value minus target, divided by target). Force ignores the gates.
type Input struct {
	Qty         float64
	MV          float64
	Target      float64
	Margin      float64
	MinNotional float64
	Peak        float64
	Force       bool
}

// Decision is either an order or a gate that blocked one.
// Peak is what the caller should store for the next tick.
type Decision struct {
	Kind     string
	Side     string
	Gate     string
	Notional float64
	Diff     float64
	Peak     float64
}

// Decide applies the hysteresis gates.
//
// difference = (mv - target) / target.
// Inside ±margin the peak resets (below_margin) and nothing trades.
// Outside, the peak follows the extreme. A trade fires only after diff
// has retraced toward zero by at least |peak|×margin while still
// outside the band; if retrace would occur inside the band there is no
// trade. Order notional must clear the broker floor. Zero quantity is an
// initial buy of the target, with no peak to track yet.
func Decide(in Input) Decision {
	d := Decision{Peak: in.Peak}
	if in.Target <= 0 || in.Margin <= 0 {
		return d
	}
	d.Diff = (in.MV - in.Target) / in.Target
	if in.Force {
		d.Notional = math.Abs(in.MV - in.Target)
		if d.Notional < in.MinNotional {
			return d
		}
		d.Kind = KindForce
		d.Peak = 0
		if in.MV < in.Target {
			d.Side = "buy"
		} else {
			d.Side = "sell"
		}
		return d
	}
	if math.Abs(in.Qty) < 1e-8 {
		notional := in.Target - in.MV
		if notional < in.MinNotional {
			return d
		}
		d.Kind = KindInitial
		d.Side = "buy"
		d.Notional = notional
		d.Peak = 0
		return d
	}
	if math.Abs(d.Diff) < in.Margin {
		d.Gate = GateBelow
		d.Peak = 0
		return d
	}
	peak := in.Peak
	if peak == 0 || peak*d.Diff < 0 || math.Abs(d.Diff) > math.Abs(peak) {
		peak = d.Diff
	}
	d.Peak = peak
	need := math.Abs(peak) * in.Margin
	if math.Abs(peak)-math.Abs(d.Diff) < need-1e-9 {
		d.Gate = GateTrack
		return d
	}
	d.Notional = math.Abs(in.MV - in.Target)
	if d.Notional < in.MinNotional {
		d.Gate = GateTrack
		return d
	}
	d.Gate = GateRetrace
	d.Peak = 0
	if d.Diff > 0 {
		d.Kind = KindSell
		d.Side = "sell"
	} else {
		d.Kind = KindBuy
		d.Side = "buy"
	}
	return d
}

// LimitPrice is the extended-hours limit: 0.5% through the reference
// (buy higher, sell lower) so a resting order can fill, then rounded to
// the Alpaca tick (2 decimals at or above $1, otherwise 4).
func LimitPrice(side string, px float64) float64 {
	const through = 0.005
	if side == "buy" {
		return roundPx(px * (1 + through))
	}
	return roundPx(px * (1 - through))
}

func roundPx(p float64) float64 {
	if p >= 1 {
		return math.Round(p*100) / 100
	}
	return math.Round(p*10000) / 10000
}

// Dropped lists symbols that were active and are not in pool[:nNew].
// Names still in the pool keep file order. Names that left the pool come
// after those, sorted, so a removed line is still sold deterministically.
func Dropped(pool []string, wasActive map[string]bool, nNew int) []string {
	active := map[string]bool{}
	if nNew < 0 {
		nNew = 0
	}
	for i := 0; i < nNew && i < len(pool); i++ {
		active[pool[i]] = true
	}
	var drops []string
	seen := map[string]bool{}
	for _, s := range pool {
		if wasActive[s] && !active[s] {
			drops = append(drops, s)
			seen[s] = true
		}
	}
	var gone []string
	for s, on := range wasActive {
		if on && !active[s] && !seen[s] {
			gone = append(gone, s)
		}
	}
	sort.Strings(gone)
	return append(drops, gone...)
}

// OrderByPool sorts symbols by their index in pool. Unknowns sort last, by name.
func OrderByPool(pool, symbols []string) []string {
	idx := make(map[string]int, len(pool))
	for i, s := range pool {
		idx[s] = i
	}
	out := append([]string(nil), symbols...)
	sort.SliceStable(out, func(i, j int) bool {
		ai, aok := idx[out[i]]
		bi, bok := idx[out[j]]
		if aok && bok && ai != bi {
			return ai < bi
		}
		if aok != bok {
			return aok
		}
		return out[i] < out[j]
	})
	return out
}
