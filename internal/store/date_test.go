package store

import (
	"slices"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
)

func TestParseTimezoneAndValidateTimezone(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		input     string
		wantName  string
		wantValid bool
	}{
		{name: "empty defaults to UTC", input: "", wantName: "UTC", wantValid: true},
		{name: "UTC", input: "UTC", wantName: "UTC", wantValid: true},
		{name: "valid IANA", input: "America/New_York", wantName: "America/New_York", wantValid: true},
		{name: "legacy Asia/Calcutta", input: "Asia/Calcutta", wantName: "Asia/Kolkata", wantValid: true},
		{name: "legacy Etc/UTC", input: "Etc/UTC", wantName: "UTC", wantValid: true},
		{name: "legacy US/Pacific", input: "US/Pacific", wantName: "America/Los_Angeles", wantValid: true},
		{name: "legacy Europe/Kiev", input: "Europe/Kiev", wantName: "Europe/Kyiv", wantValid: true},
		{name: "legacy America/Buenos_Aires", input: "America/Buenos_Aires", wantName: "America/Argentina/Buenos_Aires", wantValid: true},
		{name: "invalid zone", input: "Not/AZone", wantName: "UTC", wantValid: false},
		{name: "Local rejected as non-IANA", input: "Local", wantName: "UTC", wantValid: false},
		{name: "whitespace rejected", input: " America/New_York ", wantName: "UTC", wantValid: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			gotName, gotLoc, err := ParseTimezone(tc.input)
			if tc.wantValid {
				if err != nil {
					t.Fatalf("ParseTimezone(%q) unexpected error: %v", tc.input, err)
				}
				if gotName != tc.wantName || gotLoc == nil {
					t.Fatalf("ParseTimezone(%q) = (%q, %v), want (%q, non-nil)", tc.input, gotName, gotLoc, tc.wantName)
				}
			} else if err == nil {
				t.Fatalf("ParseTimezone(%q) expected error, got (%q, %v)", tc.input, gotName, gotLoc)
			}

			valName, valLoc := ValidateTimezone(tc.input)
			if valName != tc.wantName || valLoc == nil {
				t.Fatalf("ValidateTimezone(%q) = (%q, %v), want (%q, non-nil)", tc.input, valName, valLoc, tc.wantName)
			}
		})
	}
}

func TestParsePeriod(t *testing.T) {
	t.Parallel()

	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatalf("load LA: %v", err)
	}

	// 2026-07-24 is a Friday. In America/Los_Angeles (PDT = UTC-7), 19:00 UTC is 12:00 PDT.
	now := time.Date(2026, 7, 24, 19, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		period    string
		now       time.Time
		loc       *time.Location
		wantStart time.Time
		wantEnd   time.Time
		wantOK    bool
	}{
		{
			name:      "today in America/Los_Angeles",
			period:    "today",
			now:       now,
			loc:       la,
			wantStart: time.Date(2026, 7, 24, 7, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 7, 25, 6, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:      "0day matches today",
			period:    "0day",
			now:       now,
			loc:       la,
			wantStart: time.Date(2026, 7, 24, 7, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 7, 25, 6, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:      "24h rolling",
			period:    "24h",
			now:       now,
			loc:       time.UTC,
			wantStart: time.Date(2026, 7, 23, 19, 0, 0, 0, time.UTC),
			wantEnd:   now,
			wantOK:    true,
		},
		{
			name:      "24hour hour-aligned",
			period:    "24hour",
			now:       time.Date(2026, 7, 24, 19, 15, 30, 0, time.UTC),
			loc:       time.UTC,
			wantStart: time.Date(2026, 7, 23, 19, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 7, 24, 19, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:      "7d rolling",
			period:    "7d",
			now:       now,
			loc:       time.UTC,
			wantStart: time.Date(2026, 7, 17, 19, 0, 0, 0, time.UTC),
			wantEnd:   now,
			wantOK:    true,
		},
		{
			name:      "7day calendar in LA",
			period:    "7day",
			now:       now,
			loc:       la,
			wantStart: time.Date(2026, 7, 17, 7, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 7, 25, 6, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:      "0week Sunday through Saturday in LA",
			period:    "0week",
			now:       now, // Friday 2026-07-24 -> Sun 2026-07-19 .. Sat 2026-07-25
			loc:       la,
			wantStart: time.Date(2026, 7, 19, 7, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 7, 26, 6, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:      "30d rolling",
			period:    "30d",
			now:       now,
			loc:       time.UTC,
			wantStart: time.Date(2026, 6, 24, 19, 0, 0, 0, time.UTC),
			wantEnd:   now,
			wantOK:    true,
		},
		{
			name:      "30day calendar",
			period:    "30day",
			now:       now,
			loc:       time.UTC,
			wantStart: time.Date(2026, 6, 24, 0, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 7, 24, 23, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:      "0month in LA",
			period:    "0month",
			now:       now,
			loc:       la,
			wantStart: time.Date(2026, 7, 1, 7, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 8, 1, 6, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:      "90d rolling",
			period:    "90d",
			now:       now,
			loc:       time.UTC,
			wantStart: time.Date(2026, 4, 25, 19, 0, 0, 0, time.UTC),
			wantEnd:   now,
			wantOK:    true,
		},
		{
			name:      "90day calendar",
			period:    "90day",
			now:       now,
			loc:       time.UTC,
			wantStart: time.Date(2026, 4, 25, 0, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 7, 24, 23, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:      "6month calendar",
			period:    "6month",
			now:       now,
			loc:       time.UTC,
			wantStart: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 7, 31, 23, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:      "0year calendar in LA",
			period:    "0year",
			now:       now,
			loc:       la, // Jan 1 PST (UTC-8), Dec 31 PST (UTC-8)
			wantStart: time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2027, 1, 1, 7, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:      "12month calendar",
			period:    "12month",
			now:       now,
			loc:       time.UTC,
			wantStart: time.Date(2025, 7, 1, 0, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 7, 31, 23, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:      "all period",
			period:    "all",
			now:       now,
			loc:       la,
			wantStart: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
			wantEnd:   now,
			wantOK:    true,
		},
		{
			name:      "nil location defaults to UTC",
			period:    "0day",
			now:       now,
			loc:       nil,
			wantStart: time.Date(2026, 7, 24, 0, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 7, 24, 23, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantOK:    true,
		},
		{
			name:   "unknown period",
			period: "7days",
			now:    now,
			loc:    time.UTC,
			wantOK: false,
		},
		{
			name:   "empty period",
			period: "",
			now:    now,
			loc:    time.UTC,
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			gotStart, gotEnd, ok := ParsePeriod(tc.period, tc.now, tc.loc)
			if ok != tc.wantOK {
				t.Fatalf("ParsePeriod(%q) ok = %v, want %v", tc.period, ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if !gotStart.Equal(tc.wantStart) || !gotEnd.Equal(tc.wantEnd) {
				t.Fatalf("ParsePeriod(%q) = [%s, %s], want [%s, %s]",
					tc.period, gotStart.Format(time.RFC3339Nano), gotEnd.Format(time.RFC3339Nano),
					tc.wantStart.Format(time.RFC3339Nano), tc.wantEnd.Format(time.RFC3339Nano))
			}
		})
	}
}

func TestMinimumAndResolveUnit(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		start       time.Time
		end         time.Time
		wantMin     string
		wantAllowed []string
	}{
		{
			name:        "30 minutes",
			start:       base,
			end:         base.Add(30 * time.Minute),
			wantMin:     UnitMinute,
			wantAllowed: []string{UnitMinute, UnitHour, UnitDay, UnitMonth, UnitYear},
		},
		{
			name:        "60 minutes boundary",
			start:       base,
			end:         base.Add(60 * time.Minute),
			wantMin:     UnitMinute,
			wantAllowed: []string{UnitMinute, UnitHour, UnitDay, UnitMonth, UnitYear},
		},
		{
			name:        "61 minutes transitions to hour",
			start:       base,
			end:         base.Add(61 * time.Minute),
			wantMin:     UnitHour,
			wantAllowed: []string{UnitHour, UnitDay, UnitMonth, UnitYear},
		},
		{
			name:        "14 days",
			start:       base,
			end:         base.AddDate(0, 0, 14),
			wantMin:     UnitHour,
			wantAllowed: []string{UnitHour, UnitDay, UnitMonth, UnitYear},
		},
		{
			name:        "30day preset boundary stays hour",
			start:       time.Date(2026, 6, 24, 0, 0, 0, 0, time.UTC),
			end:         time.Date(2026, 7, 24, 23, 59, 59, 999*int(time.Millisecond), time.UTC),
			wantMin:     UnitHour,
			wantAllowed: []string{UnitHour, UnitDay, UnitMonth, UnitYear},
		},
		{
			name:        "31 days transitions to day",
			start:       base,
			end:         base.AddDate(0, 0, 31),
			wantMin:     UnitDay,
			wantAllowed: []string{UnitDay, UnitMonth, UnitYear},
		},
		{
			name:        "7 calendar months stays day",
			start:       base,
			end:         time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
			wantMin:     UnitDay,
			wantAllowed: []string{UnitDay, UnitMonth, UnitYear},
		},
		{
			name:        "8 calendar months transitions to month",
			start:       base,
			end:         time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
			wantMin:     UnitMonth,
			wantAllowed: []string{UnitMonth, UnitYear},
		},
		{
			name:        "24 calendar months stays month",
			start:       base,
			end:         time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC),
			wantMin:     UnitMonth,
			wantAllowed: []string{UnitMonth, UnitYear},
		},
		{
			name:        "beyond 24 calendar months has min year but allows month",
			start:       base,
			end:         time.Date(2029, 1, 1, 0, 0, 0, 0, time.UTC),
			wantMin:     UnitYear,
			wantAllowed: []string{UnitMonth, UnitYear},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			gotMin := MinimumUnit(tc.start, tc.end)
			if gotMin != tc.wantMin {
				t.Fatalf("MinimumUnit = %q, want %q", gotMin, tc.wantMin)
			}

			gotAllowed := AllowedUnits(tc.start, tc.end)
			if !slices.Equal(gotAllowed, tc.wantAllowed) {
				t.Fatalf("AllowedUnits = %v, want %v", gotAllowed, tc.wantAllowed)
			}
		})
	}

	// ResolveUnit behaviors
	dayStart := base
	dayEnd := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC) // min=day, allowed=[day month year]
	if got := ResolveUnit(dayStart, dayEnd, UnitMonth); got != UnitMonth {
		t.Fatalf("ResolveUnit allowed coarser unit = %q, want %q", got, UnitMonth)
	}
	if got := ResolveUnit(dayStart, dayEnd, UnitHour); got != UnitDay {
		t.Fatalf("ResolveUnit finer than allowed = %q, want %q", got, UnitDay)
	}
	if got := ResolveUnit(dayStart, dayEnd, "week"); got != UnitDay {
		t.Fatalf("ResolveUnit invalid unit = %q, want %q", got, UnitDay)
	}
	if got := ResolveUnit(dayStart, dayEnd, ""); got != UnitDay {
		t.Fatalf("ResolveUnit empty unit = %q, want %q", got, UnitDay)
	}

	// Year minimum still permits month
	yearEnd := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := ResolveUnit(dayStart, yearEnd, UnitMonth); got != UnitMonth {
		t.Fatalf("ResolveUnit multi-year with month = %q, want %q", got, UnitMonth)
	}
	if got := ResolveUnit(dayStart, yearEnd, UnitDay); got != UnitYear {
		t.Fatalf("ResolveUnit multi-year with disallowed day = %q, want %q", got, UnitYear)
	}
}

func TestComputeCompareRange(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 7, 7, 23, 59, 59, 999*int(time.Millisecond), time.UTC)

	t.Run("prev full range", func(t *testing.T) {
		t.Parallel()
		cmpStart, cmpEnd, ok := ComputeCompareRange("prev", start, end, nil)
		if !ok {
			t.Fatal("expected ok=true")
		}
		wantStart := time.Date(2026, 6, 24, 0, 0, 0, 0, time.UTC)
		wantEnd := time.Date(2026, 6, 30, 23, 59, 59, 999*int(time.Millisecond), time.UTC)
		if !cmpStart.Equal(wantStart) || !cmpEnd.Equal(wantEnd) {
			t.Fatalf("got [%s, %s], want [%s, %s]", cmpStart, cmpEnd, wantStart, wantEnd)
		}
	})

	t.Run("yoy full range", func(t *testing.T) {
		t.Parallel()
		cmpStart, cmpEnd, ok := ComputeCompareRange("yoy", start, end, nil)
		if !ok {
			t.Fatal("expected ok=true")
		}
		wantStart := time.Date(2025, 7, 1, 0, 0, 0, 0, time.UTC)
		wantEnd := time.Date(2025, 7, 7, 23, 59, 59, 999*int(time.Millisecond), time.UTC)
		if !cmpStart.Equal(wantStart) || !cmpEnd.Equal(wantEnd) {
			t.Fatalf("got [%s, %s], want [%s, %s]", cmpStart, cmpEnd, wantStart, wantEnd)
		}
	})

	t.Run("prev partial in-progress presets clamp to elapsed whole hours", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 7, 24, 19, 7, 0, 0, time.UTC)
		for _, period := range []string{"24hour", "0day", "7day", "30day", "0week", "0month", "6month", "0year"} {
			pStart, pEnd, pOK := ParsePeriod(period, now, time.UTC)
			if !pOK {
				t.Fatalf("ParsePeriod(%q) failed", period)
			}
			fullStart, _, _ := ComputeCompareRange("prev", pStart, pEnd, nil)
			elStart, elEnd, ok := ComputeCompareRange("prev", pStart, pEnd, &now)
			if !ok {
				t.Fatalf("ComputeCompareRange(%q) failed", period)
			}
			if !elStart.Equal(fullStart) {
				t.Fatalf("%s: elStart = %s, want %s", period, elStart, fullStart)
			}
			wantSpan := (now.Sub(pStart) / time.Hour) * time.Hour
			gotSpan := elEnd.Sub(elStart) + time.Millisecond
			if gotSpan != wantSpan {
				t.Fatalf("%s: span = %v, want %v", period, gotSpan, wantSpan)
			}
		}
	})

	t.Run("yoy partial in-progress stops at same whole hour last year", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 7, 24, 19, 7, 0, 0, time.UTC)
		mStart, mEnd, _ := ParsePeriod("0month", now, time.UTC)
		cmpStart, cmpEnd, ok := ComputeCompareRange("yoy", mStart, mEnd, &now)
		if !ok {
			t.Fatal("expected ok=true")
		}
		wantStart := time.Date(2025, 7, 1, 0, 0, 0, 0, time.UTC)
		wantEnd := time.Date(2025, 7, 24, 18, 59, 59, 999*int(time.Millisecond), time.UTC)
		if !cmpStart.Equal(wantStart) || !cmpEnd.Equal(wantEnd) {
			t.Fatalf("got [%s, %s], want [%s, %s]", cmpStart, cmpEnd, wantStart, wantEnd)
		}
	})

	t.Run("range already ended is compared in full even with now", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 7, 24, 19, 7, 0, 0, time.UTC)
		fullStart, fullEnd, _ := ComputeCompareRange("prev", start, end, nil)
		gotStart, gotEnd, ok := ComputeCompareRange("prev", start, end, &now)
		if !ok || !gotStart.Equal(fullStart) || !gotEnd.Equal(fullEnd) {
			t.Fatalf("got [%s, %s] ok=%v, want [%s, %s]", gotStart, gotEnd, ok, fullStart, fullEnd)
		}
	})

	t.Run("future range yields empty window", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 7, 24, 19, 7, 0, 0, time.UTC)
		fStart := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
		fEnd := time.Date(2026, 8, 8, 0, 0, 0, 0, time.UTC)
		cmpStart, cmpEnd, ok := ComputeCompareRange("prev", fStart, fEnd, &now)
		if !ok {
			t.Fatal("expected ok=true")
		}
		if !cmpEnd.Before(cmpStart) {
			t.Fatalf("expected cmpEnd < cmpStart for future range, got [%s, %s]", cmpStart, cmpEnd)
		}
	})

	t.Run("unknown compare mode returns ok=false", func(t *testing.T) {
		t.Parallel()
		for _, mode := range []string{"", "unknown", "next"} {
			if _, _, ok := ComputeCompareRange(mode, start, end, nil); ok {
				t.Fatalf("expected ok=false for mode %q", mode)
			}
		}
	})
}

func TestZeroFillSeries(t *testing.T) {
	t.Parallel()

	t.Run("fills multi-day gap in timezone", func(t *testing.T) {
		t.Parallel()
		loc, err := time.LoadLocation("America/New_York")
		if err != nil {
			t.Fatal(err)
		}
		start := time.Date(2026, 5, 1, 0, 0, 0, 0, loc).UTC()
		end := time.Date(2026, 5, 5, 23, 59, 59, 999*int(time.Millisecond), loc).UTC()
		sparse := []domain.SeriesPoint{
			{X: "2026-05-01T00:00:00Z", Y: 4},
			{X: "2026-05-04T00:00:00Z", Y: 7},
		}
		got := ZeroFillSeries(start, end, UnitDay, "America/New_York", sparse)
		if len(got) != 5 {
			t.Fatalf("len = %d, want 5: %+v", len(got), got)
		}
		want := []domain.SeriesPoint{
			{X: "2026-05-01T00:00:00Z", Y: 4},
			{X: "2026-05-02T00:00:00Z", Y: 0},
			{X: "2026-05-03T00:00:00Z", Y: 0},
			{X: "2026-05-04T00:00:00Z", Y: 7},
			{X: "2026-05-05T00:00:00Z", Y: 0},
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("handles DST spring-forward and fall-back without duplicate/skipped days", func(t *testing.T) {
		t.Parallel()
		loc, err := time.LoadLocation("America/New_York")
		if err != nil {
			t.Fatal(err)
		}
		start := time.Date(2026, 3, 7, 0, 0, 0, 0, loc).UTC()
		end := time.Date(2026, 3, 9, 23, 59, 59, 0, loc).UTC()
		got := ZeroFillSeries(start, end, UnitDay, "America/New_York", nil)
		if len(got) != 3 {
			t.Fatalf("spring-forward len = %d, want 3: %+v", len(got), got)
		}

		// Fall-back hour stepping deduplicates repeated local 01:00 wall-clock bucket.
		fbStart := time.Date(2026, 11, 1, 0, 0, 0, 0, loc).UTC()
		fbEnd := time.Date(2026, 11, 1, 3, 0, 0, 0, loc).UTC()
		fbGot := ZeroFillSeries(fbStart, fbEnd, UnitHour, "America/New_York", nil)
		if len(fbGot) != 4 {
			t.Fatalf("fall-back hour len = %d, want 4: %+v", len(fbGot), fbGot)
		}
	})
}
