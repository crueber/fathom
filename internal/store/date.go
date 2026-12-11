package store

import (
	"fmt"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/crueber/fathom/internal/domain"
)

// Time unit constants supported by analytics queries.
const (
	UnitMinute = "minute"
	UnitHour   = "hour"
	UnitDay    = "day"
	UnitMonth  = "month"
	UnitYear   = "year"
)

var orderedUnits = []string{UnitMinute, UnitHour, UnitDay, UnitMonth, UnitYear}

// legacyTimezones mirrors Umami's TIMEZONE_LEGACY alias normalization map.
var legacyTimezones = map[string]string{
	"America/Buenos_Aires": "America/Argentina/Buenos_Aires",
	"America/Catamarca":    "America/Argentina/Catamarca",
	"America/Cordoba":      "America/Argentina/Cordoba",
	"America/Jujuy":        "America/Argentina/Jujuy",
	"America/Mendoza":      "America/Argentina/Mendoza",
	"America/Rosario":      "America/Argentina/Cordoba",
	"Asia/Batavia":         "Asia/Jakarta",
	"Asia/Calcutta":        "Asia/Kolkata",
	"Asia/Chongqing":       "Asia/Shanghai",
	"Asia/Harbin":          "Asia/Shanghai",
	"Asia/Katmandu":        "Asia/Kathmandu",
	"Asia/Macao":           "Asia/Macau",
	"Asia/Rangoon":         "Asia/Yangon",
	"Asia/Saigon":          "Asia/Ho_Chi_Minh",
	"Europe/Kiev":          "Europe/Kyiv",
	"Europe/Zaporozhye":    "Europe/Kyiv",
	"Etc/UTC":              "UTC",
	"US/Arizona":           "America/Phoenix",
	"US/Central":           "America/Chicago",
	"US/Eastern":           "America/New_York",
	"US/Mountain":          "America/Denver",
	"US/Pacific":           "America/Los_Angeles",
	"US/Samoa":             "Pacific/Pago_Pago",
}

var allPeriodStart = time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

// ParseTimezone validates and normalizes an IANA timezone name.
// Empty string resolves to UTC. Non-empty invalid or non-IANA names return an error.
func ParseTimezone(tz string) (string, *time.Location, error) {
	if tz == "" {
		return "UTC", time.UTC, nil
	}
	if canonical, ok := legacyTimezones[tz]; ok {
		tz = canonical
	}
	// Go's time.LoadLocation("Local") succeeds for the host zone, which is not a portable IANA name.
	if strings.EqualFold(tz, "local") {
		return "", nil, fmt.Errorf("invalid timezone %q", tz)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return "", nil, fmt.Errorf("invalid timezone %q: %w", tz, err)
	}
	return tz, loc, nil
}

// ValidateTimezone normalizes an IANA timezone name, falling back to "UTC" if empty or invalid.
func ValidateTimezone(tz string) (string, *time.Location) {
	name, loc, err := ParseTimezone(tz)
	if err != nil {
		return "UTC", time.UTC
	}
	return name, loc
}

// ParsePeriod resolves a named Umami period string into UTC [start, end] bounds
// evaluated in loc relative to now.
func ParsePeriod(period string, now time.Time, loc *time.Location) (start, end time.Time, ok bool) {
	if loc == nil {
		loc = time.UTC
	}
	zoned := now.In(loc)

	switch period {
	case "today", "0day":
		return startOfDay(zoned).UTC(), endOfDay(zoned).UTC(), true
	case "24h":
		return now.Add(-24 * time.Hour).UTC(), now.UTC(), true
	case "24hour":
		return startOfHour(zoned).Add(-24 * time.Hour).UTC(), endOfHour(zoned).UTC(), true
	case "7d":
		return zoned.AddDate(0, 0, -7).UTC(), now.UTC(), true
	case "7day":
		return startOfDay(zoned.AddDate(0, 0, -7)).UTC(), endOfDay(zoned).UTC(), true
	case "0week":
		weekStart := startOfWeek(zoned)
		return weekStart.UTC(), endOfDay(weekStart.AddDate(0, 0, 6)).UTC(), true
	case "30d":
		return zoned.AddDate(0, 0, -30).UTC(), now.UTC(), true
	case "30day":
		return startOfDay(zoned.AddDate(0, 0, -30)).UTC(), endOfDay(zoned).UTC(), true
	case "0month":
		return startOfMonth(zoned).UTC(), endOfMonth(zoned).UTC(), true
	case "90d":
		return zoned.AddDate(0, 0, -90).UTC(), now.UTC(), true
	case "90day":
		return startOfDay(zoned.AddDate(0, 0, -90)).UTC(), endOfDay(zoned).UTC(), true
	case "6month":
		return startOfMonth(zoned).AddDate(0, -6, 0).UTC(), endOfMonth(zoned).UTC(), true
	case "0year":
		return startOfYear(zoned).UTC(), endOfYear(zoned).UTC(), true
	case "12month":
		return startOfMonth(zoned).AddDate(0, -12, 0).UTC(), endOfMonth(zoned).UTC(), true
	case "all":
		return allPeriodStart, now.UTC(), true
	default:
		return time.Time{}, time.Time{}, false
	}
}

// MinimumUnit returns the finest allowed bucket unit for the [start, end] range,
// matching Umami's getMinimumUnit thresholds.
func MinimumUnit(start, end time.Time) string {
	diff := end.Sub(start)
	if diff/time.Minute <= 60 {
		return UnitMinute
	}
	if diff/(24*time.Hour) <= 30 {
		return UnitHour
	}
	months := (end.Year()-start.Year())*12 + int(end.Month()-start.Month())
	if months <= 7 {
		return UnitDay
	}
	if months <= 24 {
		return UnitMonth
	}
	return UnitYear
}

// AllowedUnits returns the permitted bucket units for [start, end] from finest to coarsest.
// When the minimum unit is year, month is still permitted, matching Umami's getAllowedUnits.
func AllowedUnits(start, end time.Time) []string {
	minUnit := MinimumUnit(start, end)
	if minUnit == UnitYear {
		minUnit = UnitMonth
	}
	idx := slices.Index(orderedUnits, minUnit)
	if idx < 0 {
		return nil
	}
	out := make([]string, len(orderedUnits)-idx)
	copy(out, orderedUnits[idx:])
	return out
}

// ResolveUnit returns requested if it is permitted for [start, end], otherwise MinimumUnit(start, end).
func ResolveUnit(start, end time.Time, requested string) string {
	if slices.Contains(AllowedUnits(start, end), requested) {
		return requested
	}
	return MinimumUnit(start, end)
}

// ComputeCompareRange computes the comparison [cmpStart, cmpEnd] window for "prev" or "yoy".
// When now is provided and precedes end, the comparison window is clamped to elapsed whole hours.
func ComputeCompareRange(compare string, start, end time.Time, now *time.Time) (cmpStart, cmpEnd time.Time, ok bool) {
	if compare != "prev" && compare != "yoy" {
		return time.Time{}, time.Time{}, false
	}

	// Ranges are inclusive of both endpoints (millisecond-aligned presets end at .999),
	// so the full span is 1ms longer than end - start.
	length := end.Sub(start) + time.Millisecond
	compared := length
	if now != nil && now.Before(end) {
		elapsed := now.Sub(start)
		if elapsed <= 0 {
			compared = 0
		} else {
			compared = (elapsed / time.Hour) * time.Hour
		}
	}

	if compare == "prev" {
		cmpStart = start.Add(-length)
		cmpEnd = cmpStart.Add(compared - time.Millisecond)
		return cmpStart, cmpEnd, true
	}

	cmpStart = start.AddDate(-1, 0, 0)
	cmpEnd = start.Add(compared-time.Millisecond).AddDate(-1, 0, 0)
	return cmpStart, cmpEnd, true
}

func startOfHour(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, t.Location())
}

func endOfHour(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 59, 59, 999*int(time.Millisecond), t.Location())
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func endOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 999*int(time.Millisecond), t.Location())
}

func startOfWeek(t time.Time) time.Time {
	return startOfDay(t.AddDate(0, 0, -int(t.Weekday())))
}

func startOfMonth(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
}

func endOfMonth(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month()+1, 0, 23, 59, 59, 999*int(time.Millisecond), t.Location())
}

func startOfYear(t time.Time) time.Time {
	return time.Date(t.Year(), time.January, 1, 0, 0, 0, 0, t.Location())
}

func endOfYear(t time.Time) time.Time {
	return time.Date(t.Year(), time.December, 31, 23, 59, 59, 999*int(time.Millisecond), t.Location())
}

const maxZeroFillBuckets = 50000

// FormatSeriesBucket formats ts into the canonical UTC-suffixed local wall-clock bucket string
// matching PostgreSQL's to_char(date_trunc(unit, created_at AT TIME ZONE tz), ...).
func FormatSeriesBucket(ts time.Time, unit string, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	z := ts.In(loc)
	var b time.Time
	switch unit {
	case UnitMinute:
		b = time.Date(z.Year(), z.Month(), z.Day(), z.Hour(), z.Minute(), 0, 0, time.UTC)
	case UnitHour:
		b = time.Date(z.Year(), z.Month(), z.Day(), z.Hour(), 0, 0, 0, time.UTC)
	case UnitDay:
		b = time.Date(z.Year(), z.Month(), z.Day(), 0, 0, 0, 0, time.UTC)
	case UnitMonth:
		b = time.Date(z.Year(), z.Month(), 1, 0, 0, 0, 0, time.UTC)
	case UnitYear:
		b = time.Date(z.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
	default:
		b = time.Date(z.Year(), z.Month(), z.Day(), 0, 0, 0, 0, time.UTC)
	}
	return b.Format("2006-01-02T15:04:05Z")
}

// ZeroFillSeries fills missing buckets across [start, end] at unit in tz with zero values.
func ZeroFillSeries(start, end time.Time, unit, tz string, pts []domain.SeriesPoint) []domain.SeriesPoint {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		if pts == nil {
			return []domain.SeriesPoint{}
		}
		return pts
	}
	_, loc := ValidateTimezone(tz)

	startZ := start.In(loc)
	endZ := end.In(loc)

	var cur, endBucket time.Time
	var step func(time.Time) time.Time

	switch unit {
	case UnitMinute:
		cur = time.Date(startZ.Year(), startZ.Month(), startZ.Day(), startZ.Hour(), startZ.Minute(), 0, 0, loc)
		endBucket = time.Date(endZ.Year(), endZ.Month(), endZ.Day(), endZ.Hour(), endZ.Minute(), 0, 0, loc)
		step = func(t time.Time) time.Time { return t.Add(time.Minute) }
	case UnitHour:
		cur = time.Date(startZ.Year(), startZ.Month(), startZ.Day(), startZ.Hour(), 0, 0, 0, loc)
		endBucket = time.Date(endZ.Year(), endZ.Month(), endZ.Day(), endZ.Hour(), 0, 0, 0, loc)
		step = func(t time.Time) time.Time { return t.Add(time.Hour) }
	case UnitDay:
		cur = startOfDay(startZ)
		endBucket = startOfDay(endZ)
		step = func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
	case UnitMonth:
		cur = startOfMonth(startZ)
		endBucket = startOfMonth(endZ)
		step = func(t time.Time) time.Time { return t.AddDate(0, 1, 0) }
	case UnitYear:
		cur = startOfYear(startZ)
		endBucket = startOfYear(endZ)
		step = func(t time.Time) time.Time { return t.AddDate(1, 0, 0) }
	default:
		if pts == nil {
			return []domain.SeriesPoint{}
		}
		return pts
	}

	counts := make(map[string]int64, len(pts))
	for _, pt := range pts {
		counts[pt.X] += pt.Y
	}

	out := make([]domain.SeriesPoint, 0, len(pts))
	seen := make(map[string]bool)
	for i := 0; !cur.After(endBucket) && i < maxZeroFillBuckets; i++ {
		key := FormatSeriesBucket(cur, unit, loc)
		if !seen[key] {
			seen[key] = true
			out = append(out, domain.SeriesPoint{
				X: key,
				Y: counts[key],
			})
		}
		cur = step(cur)
	}
	return out
}
