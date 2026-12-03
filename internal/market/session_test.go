package market

import (
	"testing"
	"time"
)

func mustNY(t *testing.T) *time.Location {
	loc, err := Location()
	if err != nil {
		if t != nil {
			t.Fatal(err)
		}
		panic(err)
	}
	return loc
}

func at(t *testing.T, y int, m time.Month, d, hh, mm int) time.Time {
	t.Helper()
	return time.Date(y, m, d, hh, mm, 0, 0, mustNY(t))
}

func TestClassify(t *testing.T) {
	open := at(t, 2026, 12, 2, 9, 30)
	closeAt := at(t, 2026, 12, 2, 16, 0)
	early := at(t, 2026, 12, 2, 13, 0)
	day := Clock{TradingDay: true, SessionOpen: open, SessionClose: closeAt}

	cases := []struct {
		name string
		c    Clock
		want Session
	}{
		{name: "flag open", c: Clock{IsOpen: true, Now: at(t, 2026, 12, 2, 12, 0)}, want: Open},
		{name: "premarket", c: func() Clock { c := day; c.Now = at(t, 2026, 12, 2, 8, 0); return c }(), want: Extended},
		{name: "at 4", c: func() Clock { c := day; c.Now = at(t, 2026, 12, 2, 4, 0); return c }(), want: Extended},
		{name: "before 4", c: func() Clock { c := day; c.Now = at(t, 2026, 12, 2, 3, 59); return c }(), want: Closed},
		{name: "noon but flag closed", c: func() Clock { c := day; c.Now = at(t, 2026, 12, 2, 12, 0); return c }(), want: Closed},
		{name: "after close", c: func() Clock { c := day; c.Now = at(t, 2026, 12, 2, 17, 0); return c }(), want: Extended},
		{name: "at 20", c: func() Clock { c := day; c.Now = at(t, 2026, 12, 2, 20, 0); return c }(), want: Closed},
		{name: "early close afternoon", c: Clock{Now: at(t, 2026, 12, 2, 14, 0), TradingDay: true, SessionOpen: open, SessionClose: early}, want: Extended},
		{name: "saturday", c: Clock{Now: at(t, 2026, 12, 5, 12, 0)}, want: Closed},
		{name: "wednesday holiday", c: Clock{Now: at(t, 2026, 12, 2, 12, 0)}, want: Holiday},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.c); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}
