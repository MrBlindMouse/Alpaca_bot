// Package market classifies Alpaca sessions. Order rules live with the caller.
package market

import "time"

type Session string

const (
	Open     Session = "open"
	Extended Session = "extended"
	Closed   Session = "closed"
	Holiday  Session = "holiday"
)

// Clock is the broker's view of "now" plus today's regular session, if any.
type Clock struct {
	Now          time.Time
	IsOpen       bool
	TradingDay   bool
	SessionOpen  time.Time
	SessionClose time.Time
}

func Location() (*time.Location, error) {
	return time.LoadLocation("America/New_York")
}

// Classify maps a clock onto open, extended (04:00–regular open and regular
// close–20:00 America/New_York), closed, or holiday. Missing tzdata or a
// missing session window fails closed.
func Classify(c Clock) Session {
	if c.IsOpen {
		return Open
	}
	now := c.Now
	if now.IsZero() {
		now = time.Now()
	}
	loc, err := Location()
	if err != nil {
		return Closed
	}
	et := now.In(loc)
	if !c.TradingDay {
		if et.Weekday() == time.Saturday || et.Weekday() == time.Sunday {
			return Closed
		}
		return Holiday
	}
	if c.SessionOpen.IsZero() || c.SessionClose.IsZero() {
		return Closed
	}
	open := c.SessionOpen.In(loc)
	closeAt := c.SessionClose.In(loc)
	pre := time.Date(et.Year(), et.Month(), et.Day(), 4, 0, 0, 0, loc)
	post := time.Date(et.Year(), et.Month(), et.Day(), 20, 0, 0, 0, loc)
	if !et.Before(pre) && et.Before(open) {
		return Extended
	}
	if !et.Before(closeAt) && et.Before(post) {
		return Extended
	}
	return Closed
}
