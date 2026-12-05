package sentinel

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule represents either a 5-field cron expression or an @every interval.
type Schedule struct {
	Raw      string
	Interval time.Duration

	minutes [60]bool
	hours   [24]bool
	dom     [32]bool // 1..31
	months  [13]bool // 1..12
	dow     [7]bool  // 0..6 (Sunday=0)
	domWild bool
	dowWild bool
}

// ParseSchedule parses standard 5-field cron expressions ("0 */4 * * *")
// as well as convenience shortcuts (@every 2h, @hourly, @daily, @morning, @weekly).
func ParseSchedule(expr string) (Schedule, error) {
	raw := strings.TrimSpace(expr)
	if raw == "" {
		return Schedule{}, fmt.Errorf("empty schedule")
	}

	lower := strings.ToLower(raw)
	switch {
	case lower == "@hourly":
		raw = "0 * * * *"
	case lower == "@daily" || lower == "@midnight":
		raw = "0 0 * * *"
	case lower == "@morning":
		raw = "0 8 * * *"
	case lower == "@weekly":
		raw = "0 0 * * 0"
	case strings.HasPrefix(lower, "@every "):
		durStr := strings.TrimSpace(raw[len("@every "):])
		d, err := time.ParseDuration(durStr)
		if err != nil {
			return Schedule{}, fmt.Errorf("invalid @every duration %q: %w", durStr, err)
		}
		if d < time.Minute {
			return Schedule{}, fmt.Errorf("@every duration must be at least 1m, got %s", d)
		}
		return Schedule{Raw: expr, Interval: d}, nil
	}

	fields := strings.Fields(raw)
	if len(fields) != 5 {
		return Schedule{}, fmt.Errorf("expected 5 cron fields (min hour dom month dow), got %d", len(fields))
	}

	s := Schedule{
		Raw:     expr,
		domWild: fields[2] == "*",
		dowWild: fields[4] == "*",
	}
	if err := parseCronField(fields[0], 0, 59, s.minutes[:], false); err != nil {
		return Schedule{}, fmt.Errorf("minute field: %w", err)
	}
	if err := parseCronField(fields[1], 0, 23, s.hours[:], false); err != nil {
		return Schedule{}, fmt.Errorf("hour field: %w", err)
	}
	if err := parseCronField(fields[2], 1, 31, s.dom[:], false); err != nil {
		return Schedule{}, fmt.Errorf("day-of-month field: %w", err)
	}
	if err := parseCronField(fields[3], 1, 12, s.months[:], false); err != nil {
		return Schedule{}, fmt.Errorf("month field: %w", err)
	}
	if err := parseCronField(fields[4], 0, 7, s.dow[:], true); err != nil {
		return Schedule{}, fmt.Errorf("day-of-week field: %w", err)
	}
	return s, nil
}

// Matches reports whether a given timestamp satisfies a 5-field cron schedule.
func (s Schedule) Matches(t time.Time) bool {
	if s.Interval > 0 {
		return true
	}
	if !s.minutes[t.Minute()] || !s.hours[t.Hour()] || !s.months[int(t.Month())] {
		return false
	}
	domMatch := s.dom[t.Day()]
	dowMatch := s.dow[int(t.Weekday())]
	// Standard Vixie cron semantics: if both dom and dow are restricted, match either.
	if !s.domWild && !s.dowWild {
		return domMatch || dowMatch
	}
	return domMatch && dowMatch
}

// IsDue reports whether a job should execute at `now` given its `lastRun` timestamp.
func (s Schedule) IsDue(now, lastRun time.Time) bool {
	if s.Interval > 0 {
		if lastRun.IsZero() {
			return true
		}
		return now.Sub(lastRun) >= s.Interval
	}
	if !s.Matches(now) {
		return false
	}
	if lastRun.IsZero() {
		return true
	}
	return !lastRun.Truncate(time.Minute).Equal(now.Truncate(time.Minute))
}

// Next returns the next time strictly after `after` when the schedule will fire.
func (s Schedule) Next(after time.Time) time.Time {
	if s.Interval > 0 {
		return after.Add(s.Interval)
	}
	t := after.Truncate(time.Minute).Add(time.Minute)
	limit := t.Add(366 * 24 * time.Hour)
	for t.Before(limit) {
		if !s.months[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		domMatch := s.dom[t.Day()]
		dowMatch := s.dow[int(t.Weekday())]
		dayOK := domMatch && dowMatch
		if !s.domWild && !s.dowWild {
			dayOK = domMatch || dowMatch
		}
		if !dayOK {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !s.hours[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
			continue
		}
		if s.minutes[t.Minute()] {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

func parseCronField(field string, minVal, maxVal int, target []bool, wrapSevenToZero bool) error {
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return fmt.Errorf("empty list entry in %q", field)
		}
		step := 1
		rangeExpr := part
		if base, stepStr, hasStep := strings.Cut(part, "/"); hasStep {
			n, err := strconv.Atoi(stepStr)
			if err != nil || n <= 0 {
				return fmt.Errorf("invalid step %q", stepStr)
			}
			step = n
			rangeExpr = base
		}

		start, end := minVal, maxVal
		if wrapSevenToZero && rangeExpr == "*" {
			end = 6
		}
		if rangeExpr != "*" {
			if aStr, bStr, isRange := strings.Cut(rangeExpr, "-"); isRange {
				a, err := strconv.Atoi(aStr)
				if err != nil {
					return fmt.Errorf("invalid range start %q", aStr)
				}
				b, err := strconv.Atoi(bStr)
				if err != nil {
					return fmt.Errorf("invalid range end %q", bStr)
				}
				if a < minVal || b > maxVal || a > b {
					return fmt.Errorf("range %d-%d out of bounds [%d..%d]", a, b, minVal, maxVal)
				}
				start, end = a, b
			} else {
				v, err := strconv.Atoi(rangeExpr)
				if err != nil {
					return fmt.Errorf("invalid value %q", rangeExpr)
				}
				if v < minVal || v > maxVal {
					return fmt.Errorf("value %d out of bounds [%d..%d]", v, minVal, maxVal)
				}
				start = v
				if strings.Contains(part, "/") {
					end = maxVal
					if wrapSevenToZero {
						end = 6
					}
				} else {
					end = v
				}
			}
		}

		for v := start; v <= end; v += step {
			idx := v
			if wrapSevenToZero && idx == 7 {
				idx = 0
			}
			if idx >= 0 && idx < len(target) {
				target[idx] = true
			}
		}
	}
	return nil
}
