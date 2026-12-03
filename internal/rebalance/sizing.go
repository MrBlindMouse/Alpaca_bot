package rebalance

import "math"

// TMin is the minimum slice notional: (ALPACA_MIN_NOTIONAL / margin) * beta.
func TMin(minNotional, margin, beta float64) float64 {
	if margin <= 0 {
		return 0
	}
	return (minNotional / margin) * beta
}

// NMax is how many slices fit in equity at TMin, before the pool cap.
func NMax(equity, tMin, margin float64) int {
	denom := tMin * (1 + margin/2)
	if denom <= 0 || equity <= 0 {
		return 0
	}
	n := int(math.Floor(equity/denom + 1e-9))
	if n < 0 {
		return 0
	}
	return n
}

// NActive is min(pool, max(0, NMax)).
func NActive(equity float64, pool int, margin, beta, minNotional float64) int {
	if pool <= 0 {
		return 0
	}
	n := NMax(equity, TMin(minNotional, margin, beta), margin)
	if n > pool {
		return pool
	}
	return n
}

// BaseBalance is equity / (n * (1 + margin/2)).
func BaseBalance(equity float64, n int, margin float64) float64 {
	if n <= 0 {
		return 0
	}
	return equity / (float64(n) * (1 + margin/2))
}
