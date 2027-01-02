package monitor

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	defaultQuietHoursTimezone = "Asia/Shanghai"
	defaultQuietHoursStart    = "01:30"
	defaultQuietHoursEnd      = "07:00"
	defaultQuietHoursInterval = 195 * time.Second
	maxQuietHoursInterval     = 210 * time.Second
	minQuietHoursInterval     = 60 * time.Second
)

func parseClockMinutes(v string) (int, error) {
	parts := strings.Split(strings.TrimSpace(v), ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("quiet_hours time must be HH:MM, got %q", v)
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, fmt.Errorf("quiet_hours time must be HH:MM, got %q", v)
	}
	return h*60 + m, nil
}

func resolveQuietHours(enabled *bool, tz, start, end string, intervalSeconds int) (QuietHoursConfig, error) {
	cfg := QuietHoursConfig{Enabled: true, Interval: defaultQuietHoursInterval}
	if enabled != nil {
		cfg.Enabled = *enabled
	}
	tz = strings.TrimSpace(tz)
	if tz == "" {
		tz = defaultQuietHoursTimezone
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		if tz == defaultQuietHoursTimezone {
			loc = time.FixedZone("CST", 8*3600)
		} else {
			return QuietHoursConfig{}, fmt.Errorf("quiet_hours.timezone invalid: %s", tz)
		}
	}
	cfg.Location = loc
	if strings.TrimSpace(start) == "" {
		start = defaultQuietHoursStart
	}
	if strings.TrimSpace(end) == "" {
		end = defaultQuietHoursEnd
	}
	if cfg.StartMin, err = parseClockMinutes(start); err != nil {
		return QuietHoursConfig{}, fmt.Errorf("quiet_hours.start: %w", err)
	}
	if cfg.EndMin, err = parseClockMinutes(end); err != nil {
		return QuietHoursConfig{}, fmt.Errorf("quiet_hours.end: %w", err)
	}
	if intervalSeconds != 0 {
		cfg.Interval = time.Duration(intervalSeconds) * time.Second
	}
	if cfg.Interval < minQuietHoursInterval || cfg.Interval > maxQuietHoursInterval {
		return QuietHoursConfig{}, fmt.Errorf("quiet_hours.interval_seconds must be between %d and %d", int(minQuietHoursInterval/time.Second), int(maxQuietHoursInterval/time.Second))
	}
	return cfg, nil
}

// Active reports whether t falls inside the quiet-hours window.
func (q QuietHoursConfig) Active(t time.Time) bool {
	if !q.Enabled || q.Location == nil || q.StartMin == q.EndMin {
		return false
	}
	lt := t.In(q.Location)
	m := lt.Hour()*60 + lt.Minute()
	if q.StartMin < q.EndMin {
		return m >= q.StartMin && m < q.EndMin
	}
	return m >= q.StartMin || m < q.EndMin
}
