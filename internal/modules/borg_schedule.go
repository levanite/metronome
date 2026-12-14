package modules

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// cronSpec is a five-field cron schedule: minute, hour, day-of-month, month,
// day-of-week. Field values use bitsets so matching is constant time.
type cronSpec struct {
	minute uint64
	hour   uint64
	dom    uint64
	month  uint64
	dow    uint64
	// Vixie cron ORs day-of-month and day-of-week when both are restricted.
	domRestricted bool
	dowRestricted bool
}

func parseCron(expr string) (cronSpec, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return cronSpec{}, fmt.Errorf("need 5 fields (minute hour day month weekday)")
	}
	var spec cronSpec
	var err error
	if spec.minute, _, err = cronField(fields[0], 0, 59, false); err != nil {
		return cronSpec{}, fmt.Errorf("minute: %v", err)
	}
	if spec.hour, _, err = cronField(fields[1], 0, 23, false); err != nil {
		return cronSpec{}, fmt.Errorf("hour: %v", err)
	}
	if spec.dom, _, err = cronField(fields[2], 1, 31, false); err != nil {
		return cronSpec{}, fmt.Errorf("day: %v", err)
	}
	if spec.month, _, err = cronField(fields[3], 1, 12, false); err != nil {
		return cronSpec{}, fmt.Errorf("month: %v", err)
	}
	if spec.dow, _, err = cronField(fields[4], 0, 7, true); err != nil {
		return cronSpec{}, fmt.Errorf("weekday: %v", err)
	}
	spec.domRestricted = spec.dom != allBits(1, 31)
	spec.dowRestricted = spec.dow != allBits(0, 6)
	return spec, nil
}

func cronField(field string, min, max int, sunday7 bool) (uint64, bool, error) {
	field = strings.TrimSpace(field)
	if field == "" {
		return 0, false, fmt.Errorf("empty field")
	}
	var bits uint64
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return 0, false, fmt.Errorf("empty list item")
		}
		base, stepText, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return 0, false, fmt.Errorf("invalid step %q", stepText)
			}
			step = n
		}
		start, end := min, max
		switch {
		case base == "*":
		case strings.Contains(base, "-"):
			a, b, _ := strings.Cut(base, "-")
			var err error
			start, err = strconv.Atoi(strings.TrimSpace(a))
			if err != nil {
				return 0, false, fmt.Errorf("invalid range %q", base)
			}
			end, err = strconv.Atoi(strings.TrimSpace(b))
			if err != nil {
				return 0, false, fmt.Errorf("invalid range %q", base)
			}
		default:
			n, err := strconv.Atoi(base)
			if err != nil {
				return 0, false, fmt.Errorf("invalid value %q", base)
			}
			start = n
			end = n
			if hasStep {
				end = max
			}
		}
		if start < min || end > max || start > end {
			return 0, false, fmt.Errorf("out of range %q", part)
		}
		for v := start; v <= end; v += step {
			index := v
			if sunday7 && index == 7 {
				index = 0
			}
			bits |= 1 << uint(index)
		}
	}
	return bits, true, nil
}

func allBits(min, max int) uint64 {
	var bits uint64
	for v := min; v <= max; v++ {
		bits |= 1 << uint(v)
	}
	return bits
}

func hasBit(bits uint64, value int) bool {
	return bits&(1<<uint(value)) != 0
}

func (c cronSpec) matches(t time.Time) bool {
	if !hasBit(c.minute, t.Minute()) || !hasBit(c.hour, t.Hour()) || !hasBit(c.month, int(t.Month())) {
		return false
	}
	domMatch := hasBit(c.dom, t.Day())
	dowMatch := hasBit(c.dow, int(t.Weekday()))
	if c.domRestricted && c.dowRestricted {
		return domMatch || dowMatch
	}
	return domMatch && dowMatch
}

// nextBorgRun finds the next matching minute. Cron schedules repeat within a
// year, so a bounded search is enough to reject impossible dates.
func nextBorgRun(expr string, after time.Time) (time.Time, bool) {
	spec, err := parseCron(expr)
	if err != nil {
		return time.Time{}, false
	}
	t := after.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if spec.matches(t) {
			return t, true
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}, false
}
