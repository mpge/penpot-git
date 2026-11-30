package panel

import (
	"fmt"
	"strings"
	"time"
)

// Schedule is either a daily time or an interval. The zero value never runs.
type Schedule struct {
	every time.Duration
	daily bool
	hour  int
	min   int
}

// ParseSchedule reads "off", a time such as "03:00", or an interval such as "6h".
func ParseSchedule(s string) (Schedule, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "off" {
		return Schedule{}, nil
	}
	if t, err := time.Parse("15:04", s); err == nil {
		return Schedule{daily: true, hour: t.Hour(), min: t.Minute()}, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return Schedule{}, fmt.Errorf("schedule %q is not off, a time like 03:00 or an interval like 6h", s)
	}
	if d < 5*time.Minute {
		return Schedule{}, fmt.Errorf("schedule %q is shorter than 5 minutes", s)
	}
	return Schedule{every: d}, nil
}

// Next returns the first run after now, or the zero time.
func (s Schedule) Next(now time.Time) time.Time {
	switch {
	case s.daily:
		next := time.Date(now.Year(), now.Month(), now.Day(), s.hour, s.min, 0, 0, now.Location())
		if !next.After(now) {
			next = time.Date(now.Year(), now.Month(), now.Day()+1, s.hour, s.min, 0, 0, now.Location())
		}
		return next
	case s.every > 0:
		return now.Add(s.every)
	}
	return time.Time{}
}
