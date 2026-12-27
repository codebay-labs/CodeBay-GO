// Package cron implements a lightweight, zero-dependency scheduled task engine
// for codebayd that delivers recurring prompts into channels (and automatically
// syncs to Feishu via the channel hub).
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule computes the next execution time after a reference instant.
type Schedule interface {
	Next(after time.Time) time.Time
}

type intervalSchedule struct {
	every time.Duration
}

func (s intervalSchedule) Next(after time.Time) time.Time {
	return after.Add(s.every).Truncate(time.Second)
}

type fieldSet struct {
	bits uint64
}

func (f *fieldSet) set(v int)     { f.bits |= 1 << uint(v) }
func (f fieldSet) has(v int) bool { return (f.bits & (1 << uint(v))) != 0 }
func (f fieldSet) empty() bool    { return f.bits == 0 }

type specSchedule struct {
	minute fieldSet // 0..59
	hour   fieldSet // 0..23
	dom    fieldSet // 1..31
	month  fieldSet // 1..12
	dow    fieldSet // 0..6 (0=Sunday)
	domAny bool
	dowAny bool
}

// Parse parses a standard 5-field cron expression ("min hour dom month dow")
// or a shortcut macro (@hourly, @daily, @midnight, @weekly, @monthly, @every <dur>).
func Parse(expr string) (Schedule, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, fmt.Errorf("cron: empty schedule expression")
	}
	if strings.HasPrefix(expr, "@") {
		if strings.HasPrefix(expr, "@every ") {
			d, err := time.ParseDuration(strings.TrimSpace(strings.TrimPrefix(expr, "@every ")))
			if err != nil {
				return nil, fmt.Errorf("cron: invalid @every duration: %w", err)
			}
			if d < time.Minute {
				return nil, fmt.Errorf("cron: @every interval must be at least 1m")
			}
			return intervalSchedule{every: d}, nil
		}
		switch strings.ToLower(expr) {
		case "@hourly":
			expr = "0 * * * *"
		case "@daily", "@midnight":
			expr = "0 0 * * *"
		case "@weekly":
			expr = "0 0 * * 0"
		case "@monthly":
			expr = "0 0 1 * *"
		default:
			return nil, fmt.Errorf("cron: unsupported macro %q", expr)
		}
	}

	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron: expected 5 fields, got %d (%q)", len(fields), expr)
	}
	var s specSchedule
	var err error
	if s.minute, _, err = parseField(fields[0], 0, 59, nil); err != nil {
		return nil, fmt.Errorf("cron: minute: %w", err)
	}
	if s.hour, _, err = parseField(fields[1], 0, 23, nil); err != nil {
		return nil, fmt.Errorf("cron: hour: %w", err)
	}
	if s.dom, s.domAny, err = parseField(fields[2], 1, 31, nil); err != nil {
		return nil, fmt.Errorf("cron: day-of-month: %w", err)
	}
	if s.month, _, err = parseField(fields[3], 1, 12, monthNames); err != nil {
		return nil, fmt.Errorf("cron: month: %w", err)
	}
	if s.dow, s.dowAny, err = parseField(fields[4], 0, 7, dowNames); err != nil {
		return nil, fmt.Errorf("cron: day-of-week: %w", err)
	}
	// Normalize Sunday=7 to 0.
	if s.dow.has(7) {
		s.dow.set(0)
	}
	return s, nil
}

var monthNames = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}

var dowNames = map[string]int{
	"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
}

func parseField(raw string, minVal, maxVal int, names map[string]int) (fieldSet, bool, error) {
	var set fieldSet
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return set, false, fmt.Errorf("empty field")
	}
	isWild := raw == "*"
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return set, false, fmt.Errorf("empty list item in %q", raw)
		}
		step := 1
		if base, stepStr, ok := strings.Cut(part, "/"); ok {
			n, err := strconv.Atoi(stepStr)
			if err != nil || n <= 0 {
				return set, false, fmt.Errorf("invalid step %q", stepStr)
			}
			step = n
			part = base
		}
		var lo, hi int
		if part == "*" {
			lo, hi = minVal, maxVal
		} else if a, b, ok := strings.Cut(part, "-"); ok {
			var err error
			if lo, err = parseAtom(a, minVal, maxVal, names); err != nil {
				return set, false, err
			}
			if hi, err = parseAtom(b, minVal, maxVal, names); err != nil {
				return set, false, err
			}
			if lo > hi {
				return set, false, fmt.Errorf("range %d-%d out of order", lo, hi)
			}
		} else {
			v, err := parseAtom(part, minVal, maxVal, names)
			if err != nil {
				return set, false, err
			}
			lo = v
			if step == 1 {
				hi = v
			} else {
				hi = maxVal
			}
		}
		for v := lo; v <= hi; v += step {
			set.set(v)
		}
	}
	if set.empty() {
		return set, false, fmt.Errorf("no values matched in %q", raw)
	}
	return set, isWild, nil
}

func parseAtom(s string, minVal, maxVal int, names map[string]int) (int, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if names != nil {
		if v, ok := names[s]; ok {
			return v, nil
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q", s)
	}
	if v < minVal || v > maxVal {
		return 0, fmt.Errorf("value %d out of range [%d,%d]", v, minVal, maxVal)
	}
	return v, nil
}

// Next returns the next activation time strictly after t, searching up to 5 years ahead.
func (s specSchedule) Next(after time.Time) time.Time {
	t := after.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for !t.After(limit) {
		if !s.month.has(int(t.Month())) {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !s.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !s.hour.has(t.Hour()) {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
			continue
		}
		if !s.minute.has(t.Minute()) {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}

func (s specSchedule) dayMatches(t time.Time) bool {
	domOK := s.dom.has(t.Day())
	dowOK := s.dow.has(int(t.Weekday()))
	if s.domAny && s.dowAny {
		return true
	}
	if s.domAny {
		return dowOK
	}
	if s.dowAny {
		return domOK
	}
	// Standard Vixie cron semantics: when both dom and dow are restricted,
	// either match triggers the job.
	return domOK || dowOK
}
