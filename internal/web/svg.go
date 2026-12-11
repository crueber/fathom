package web

import (
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/i18n"
)

type trajectoryPointPayload struct {
	Label   string   `json:"label"`
	Curr    int64    `json:"curr"`
	Prev    int64    `json:"prev"`
	HasPrev bool     `json:"hasPrev"`
	Delta   string   `json:"delta"`
	DeltaUp bool     `json:"deltaUp"`
	Notes   []string `json:"notes,omitempty"`
}

type trajectoryPayload struct {
	Points []trajectoryPointPayload `json:"points"`
}

type sparkPointPayload struct {
	MinsAgo int    `json:"minsAgo"`
	Val     int64  `json:"val"`
	Label   string `json:"label"`
}

// BuildTrajectorySVG builds the server-side Astral Observatory Traffic Trajectory SVG
// and a matching JSON payload for hover/focus tooltips in app.js.
func BuildTrajectorySVG(
	locale string,
	series domain.PageviewsSeries,
	annotations []domain.Annotation,
	metricMode string,
) (template.HTML, string) {
	return BuildTrajectorySVGInZone(locale, series, annotations, metricMode, time.UTC)
}

// BuildTrajectorySVGInZone builds the Trajectory SVG and aligns annotation timestamps
// with series bucket timestamps evaluated in tzLoc.
func BuildTrajectorySVGInZone(
	locale string,
	series domain.PageviewsSeries,
	annotations []domain.Annotation,
	metricMode string,
	tzLoc *time.Location,
) (template.HTML, string) {
	currSeries := series.Sessions
	var prevSeries []domain.SeriesPoint
	if metricMode == "pageviews" {
		currSeries = series.Pageviews
		if series.Compare != nil {
			prevSeries = series.Compare.Pageviews
		}
	} else if series.Compare != nil {
		prevSeries = series.Compare.Sessions
	}

	if len(currSeries) == 0 {
		return "", `{"points":[]}`
	}

	hasPositive := false
	for _, pt := range currSeries {
		if pt.Y > 0 {
			hasPositive = true
			break
		}
	}
	if !hasPositive {
		for _, pt := range prevSeries {
			if pt.Y > 0 {
				hasPositive = true
				break
			}
		}
	}
	if !hasPositive {
		return "", `{"points":[]}`
	}

	n := len(currSeries)
	prevN := min(n, len(prevSeries))
	hasPrev := prevN > 0
	prevVals := make([]int64, prevN)
	for i := 0; i < prevN; i++ {
		prevVals[i] = prevSeries[i].Y
	}

	var maxVal int64 = 1
	for i, pt := range currSeries {
		if pt.Y > maxVal {
			maxVal = pt.Y
		}
		if i < prevN && prevVals[i] > maxVal {
			maxVal = prevVals[i]
		}
	}
	yMax := float64(maxVal) * 1.12
	if yMax < 4 {
		yMax = 4
	}

	const (
		W    = 620.0
		H    = 250.0
		padT = 18.0
		padE = 16.0
		padB = 30.0
		padS = 48.0
	)
	plotW := W - padS - padE
	plotH := H - padT - padB

	xAt := func(idx int) float64 {
		if n <= 1 {
			return padS + plotW/2
		}
		return padS + (float64(idx)/float64(n-1))*plotW
	}
	yAt := func(v int64) float64 {
		return padT + plotH - (float64(v)/yMax)*plotH
	}

	var currLine strings.Builder
	var prevLine strings.Builder
	currPts := make([][2]float64, n)
	prevPts := make([][2]float64, prevN)
	bucketTimes := make([]time.Time, n)
	labels := make([]string, n)

	for i, pt := range currSeries {
		cx := xAt(i)
		cy := yAt(pt.Y)
		currPts[i] = [2]float64{cx, cy}
		if i == 0 {
			fmt.Fprintf(&currLine, "M%.1f,%.1f", cx, cy)
		} else {
			fmt.Fprintf(&currLine, " L%.1f,%.1f", cx, cy)
		}

		if i < prevN {
			px := cx
			py := yAt(prevVals[i])
			prevPts[i] = [2]float64{px, py}
			if i == 0 {
				fmt.Fprintf(&prevLine, "M%.1f,%.1f", px, py)
			} else {
				fmt.Fprintf(&prevLine, " L%.1f,%.1f", px, py)
			}
		}

		labels[i] = formatSeriesTickLabel(pt.X)
		if ts, ok := parseSeriesTimestamp(pt.X); ok {
			bucketTimes[i] = ts
		}
	}

	var currArea string
	if n == 1 {
		cx := currPts[0][0]
		cy := currPts[0][1]
		currArea = fmt.Sprintf("M%.1f,%.1f L%.1f,%.1f L%.1f,%.1f L%.1f,%.1f Z",
			cx-18, cy, cx+18, cy, cx+18, padT+plotH, cx-18, padT+plotH)
	} else {
		currArea = fmt.Sprintf("%s L%.1f,%.1f L%.1f,%.1f Z",
			currLine.String(), currPts[n-1][0], padT+plotH, currPts[0][0], padT+plotH)
	}

	// Match annotations to bucket indices. Because bucketTimes hold wall-clock times in tzLoc
	// encoded with a UTC suffix, convert annotation and range timestamps into the same frame.
	notesByIdx := make(map[int][]string)
	startWall := wallClockAsUTC(series.StartDate, tzLoc)
	endWall := wallClockAsUTC(series.EndDate, tzLoc)
	for _, ann := range annotations {
		annWall := wallClockAsUTC(ann.EventDate, tzLoc)
		if idx := matchAnnotationBucket(annWall, bucketTimes, startWall, endWall, n); idx >= 0 && idx < n {
			label := ann.Title
			if ann.Description != "" {
				label += " — " + ann.Description
			}
			notesByIdx[idx] = append(notesByIdx[idx], label)
		}
	}

	var totalCurr int64
	for _, pt := range currSeries {
		totalCurr += pt.Y
	}
	metricLabel := i18n.T(locale, "analytics.chart.visitors")
	if metricMode == "pageviews" {
		metricLabel = i18n.T(locale, "analytics.chart.pageviews")
	}
	ariaSummary := fmt.Sprintf("%s — %s: %s", i18n.T(locale, "analytics.chart.title"), metricLabel, formatInt64(totalCurr))

	var b strings.Builder
	b.Grow(4096)
	fmt.Fprintf(&b, `<svg class="chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="%s">`,
		W, H, template.HTMLEscapeString(ariaSummary))
	b.WriteString(`<defs><linearGradient id="astralGoldArea" x1="0" y1="0" x2="0" y2="1">`)
	b.WriteString(`<stop offset="0%" stop-color="var(--gold-strong)" stop-opacity="0.34"/>`)
	b.WriteString(`<stop offset="100%" stop-color="var(--gold-strong)" stop-opacity="0.01"/>`)
	b.WriteString(`</linearGradient></defs>`)

	// Gridlines & Y-axis labels
	for _, ratio := range []float64{0, 0.25, 0.5, 0.75, 1} {
		y := padT + plotH*(1-ratio)
		val := int64(math.Round(yMax * ratio))
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="var(--border)" stroke-dasharray="3 4" stroke-width="1"/>`,
			padS, y, W-padE, y)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="end" fill="var(--text-dim)" font-size="10.5" class="num">%s</text>`,
			padS-8, y+4, formatInt64(val))
	}

	// X-axis tick labels (up to 5 ticks)
	tickIdxs := pickTickIndices(n, 5)
	for _, idx := range tickIdxs {
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="var(--text-dim)" font-size="10.5" class="num">%s</text>`,
			xAt(idx), H-8, template.HTMLEscapeString(labels[idx]))
	}

	// Gold area + lines
	fmt.Fprintf(&b, `<path d="%s" fill="url(#astralGoldArea)"/>`, currArea)
	if hasPrev {
		if prevN == 1 {
			fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="4" fill="var(--teal)" opacity="0.9"/>`, prevPts[0][0], prevPts[0][1])
		} else {
			fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="var(--teal)" stroke-width="2" stroke-dasharray="5 4" opacity="0.88"/>`, prevLine.String())
		}
	}
	if n == 1 {
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="5" fill="var(--gold-strong)"/>`, currPts[0][0], currPts[0][1])
	} else {
		fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="var(--gold-strong)" stroke-width="2.5" stroke-linejoin="round" stroke-linecap="round"/>`, currLine.String())
	}

	// Annotation markers along the timeline
	for idx, notes := range notesByIdx {
		ax := xAt(idx)
		titleText := strings.Join(notes, "; ")
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="var(--indigo)" stroke-width="1.2" stroke-dasharray="2 3" opacity="0.8"/>`,
			ax, padT, ax, padT+plotH)
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="4" fill="var(--indigo)" stroke="var(--surface)" stroke-width="1.5"><title>%s</title></circle>`,
			ax, padT+4, template.HTMLEscapeString(titleText))
	}

	// Hover crosshair + dots
	fmt.Fprintf(&b, `<line id="chartCrosshair" x1="0" y1="%.1f" x2="0" y2="%.1f" stroke="var(--indigo)" stroke-width="1.2" stroke-dasharray="3 3" opacity="0"/>`,
		padT, padT+plotH)
	b.WriteString(`<circle id="chartDotPrev" cx="0" cy="0" r="4" fill="var(--teal)" stroke="var(--surface)" stroke-width="1.5" opacity="0"/>`)
	b.WriteString(`<circle id="chartDotCurr" cx="0" cy="0" r="5" fill="var(--gold-strong)" stroke="var(--surface)" stroke-width="2" opacity="0"/>`)

	// Interactive hit targets + tooltip JSON payload
	payload := trajectoryPayload{
		Points: make([]trajectoryPointPayload, n),
	}
	for i := 0; i < n; i++ {
		cx, cy := currPts[i][0], currPts[i][1]
		pointHasPrev := hasPrev && i < len(prevSeries)
		var px, py float64
		var prevVal int64
		if pointHasPrev {
			px, py = prevPts[i][0], prevPts[i][1]
			prevVal = prevVals[i]
		}
		aria := fmt.Sprintf("%s: %s", labels[i], formatInt64(currSeries[i].Y))
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="14" fill="transparent" class="chart-hit" data-idx="%d" data-cx="%.1f" data-cy="%.1f" data-px="%.1f" data-py="%.1f" aria-label="%s"/>`,
			cx, cy, i, cx, cy, px, py, template.HTMLEscapeString(aria))

		deltaStr := "0.0%"
		deltaUp := true
		if pointHasPrev && prevVal > 0 {
			pct := (float64(currSeries[i].Y-prevVal) / float64(prevVal)) * 100.0
			if math.Abs(pct) < 0.05 {
				deltaStr = "0.0%"
				deltaUp = true
			} else {
				deltaUp = pct >= 0
				sign := ""
				if pct > 0 {
					sign = "+"
				}
				deltaStr = fmt.Sprintf("%s%.1f%%", sign, pct)
			}
		} else if pointHasPrev && currSeries[i].Y > 0 {
			deltaStr = "+100.0%"
		}

		payload.Points[i] = trajectoryPointPayload{
			Label:   labels[i],
			Curr:    currSeries[i].Y,
			Prev:    prevVal,
			HasPrev: pointHasPrev,
			Delta:   deltaStr,
			DeltaUp: deltaUp,
			Notes:   notesByIdx[i],
		}
	}

	b.WriteString(`</svg>`)

	rawJSON, err := json.Marshal(payload)
	if err != nil {
		rawJSON = []byte(`{"points":[]}`)
	}
	return template.HTML(b.String()), string(rawJSON)
}

// BuildRealtimeSparklineSVG renders the 30-minute bar sparkline SVG for the Realtime page.
func BuildRealtimeSparklineSVG(locale string, visitors []domain.SeriesPoint) (template.HTML, string) {
	const numBuckets = 30
	buckets := make([]int64, numBuckets)

	nowMin := time.Now().UTC().Truncate(time.Minute)
	mappedAny := false
	for _, pt := range visitors {
		if ts, ok := parseSeriesTimestamp(pt.X); ok {
			diffMin := int(nowMin.Sub(ts.Truncate(time.Minute)).Minutes())
			if diffMin >= 0 && diffMin < numBuckets {
				idx := numBuckets - 1 - diffMin
				buckets[idx] += pt.Y
				mappedAny = true
			}
		}
	}
	if !mappedAny && len(visitors) > 0 {
		start := 0
		if len(visitors) > numBuckets {
			start = len(visitors) - numBuckets
		}
		slice := visitors[start:]
		offset := numBuckets - len(slice)
		for i, pt := range slice {
			buckets[offset+i] = pt.Y
		}
	}

	var maxV int64 = 1
	for _, v := range buckets {
		if v > maxV {
			maxV = v
		}
	}
	yMax := float64(maxV) * 1.1
	if yMax < 2 {
		yMax = 2
	}

	const (
		W    = 640.0
		H    = 148.0
		padT = 10.0
		padE = 8.0
		padB = 24.0
		padS = 8.0
	)
	plotW := W - padS - padE
	plotH := H - padT - padB
	barStep := plotW / numBuckets
	barW := math.Max(4.0, barStep-4.0)

	var totalVisitors int64
	for _, v := range buckets {
		totalVisitors += v
	}
	ariaSummary := fmt.Sprintf("%s — %s: %s", i18n.T(locale, "realtime.last30m"), i18n.T(locale, "realtime.totals.visitors"), formatInt64(totalVisitors))

	var b strings.Builder
	b.Grow(2048)
	fmt.Fprintf(&b, `<svg class="chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="%s">`,
		W, H, template.HTMLEscapeString(ariaSummary))

	payload := make([]sparkPointPayload, numBuckets)
	for i, v := range buckets {
		h := (float64(v) / yMax) * plotH
		if v > 0 && h < 3 {
			h = 3
		}
		x := padS + float64(i)*barStep + 2
		y := padT + plotH - h
		isLast := i == numBuckets-1
		fill := "var(--teal)"
		opacity := "0.78"
		if isLast {
			fill = "var(--gold-strong)"
			opacity = "1"
		}
		minsAgo := numBuckets - 1 - i
		lbl := fmt.Sprintf("-%dm", minsAgo)
		if minsAgo == 0 {
			lbl = "now"
		}
		aria := fmt.Sprintf("%s: %s", lbl, formatInt64(v))
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="2.5" fill="%s" opacity="%s" class="spark-bar" data-sidx="%d" data-mins="%d" data-val="%s" aria-label="%s"/>`,
			x, y, barW, h, fill, opacity, i, minsAgo, formatInt64(v), template.HTMLEscapeString(aria))
		payload[i] = sparkPointPayload{
			MinsAgo: minsAgo,
			Val:     v,
			Label:   lbl,
		}
	}

	fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" fill="var(--text-dim)" font-size="10.5" class="num">-30m</text>`, padS, H-5)
	fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="var(--text-dim)" font-size="10.5" class="num">-15m</text>`, W/2, H-5)
	fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="end" fill="var(--gold)" font-size="10.5" font-weight="700">now</text>`, W-padE, H-5)
	b.WriteString(`</svg>`)

	rawJSON, err := json.Marshal(payload)
	if err != nil {
		rawJSON = []byte(`[]`)
	}
	return template.HTML(b.String()), string(rawJSON)
}

func parseSeriesTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02T15:04:05Z",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts.UTC(), true
		}
	}
	return time.Time{}, false
}

func formatSeriesTickLabel(raw string) string {
	ts, ok := parseSeriesTimestamp(raw)
	if !ok {
		if len(raw) > 10 {
			return raw[:10]
		}
		return raw
	}
	if strings.Contains(raw, "T") && !strings.HasSuffix(raw, "T00:00:00Z") {
		return ts.Format("01-02 15:04")
	}
	return ts.Format("2006-01-02")
}

func pickTickIndices(n, maxTicks int) []int {
	if n <= 0 {
		return nil
	}
	if n <= maxTicks {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}
	out := make([]int, 0, maxTicks)
	seen := make(map[int]bool, maxTicks)
	for i := 0; i < maxTicks; i++ {
		idx := int(math.Round(float64(i) * float64(n-1) / float64(maxTicks-1)))
		if !seen[idx] {
			seen[idx] = true
			out = append(out, idx)
		}
	}
	return out
}

func wallClockAsUTC(ts time.Time, loc *time.Location) time.Time {
	if ts.IsZero() || loc == nil || loc == time.UTC {
		return ts.UTC()
	}
	z := ts.In(loc)
	return time.Date(z.Year(), z.Month(), z.Day(), z.Hour(), z.Minute(), z.Second(), 0, time.UTC)
}

func matchAnnotationBucket(eventDate time.Time, buckets []time.Time, startAt, endAt time.Time, n int) int {
	if n <= 0 || eventDate.IsZero() {
		return -1
	}
	if !startAt.IsZero() && eventDate.Before(startAt.Add(-24*time.Hour)) {
		return -1
	}
	if !endAt.IsZero() && eventDate.After(endAt.Add(24*time.Hour)) {
		return -1
	}

	bestIdx := -1
	bestDiff := time.Duration(1<<62 - 1)
	for i, bt := range buckets {
		if bt.IsZero() {
			continue
		}
		d := eventDate.Sub(bt)
		if d < 0 {
			d = -d
		}
		if d < bestDiff {
			bestDiff = d
			bestIdx = i
		}
	}
	if bestIdx >= 0 {
		return bestIdx
	}

	if !startAt.IsZero() && endAt.After(startAt) {
		ratio := float64(eventDate.Sub(startAt)) / float64(endAt.Sub(startAt))
		if ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
		return int(math.Round(ratio * float64(n-1)))
	}
	return -1
}

type eventSeriesLegendItem struct {
	Name        string
	Color       string
	SwatchClass string
	Total       int64
}

var eventSeriesPalette = []string{
	"var(--gold-strong)",
	"var(--teal)",
	"var(--indigo)",
	"var(--positive)",
	"var(--warning)",
	"var(--text-dim)",
}

// BuildEventsSeriesSVG builds a stacked multi-series bar chart SVG for custom event counts over time.
func BuildEventsSeriesSVG(locale string, points []domain.EventSeriesPoint) (template.HTML, []eventSeriesLegendItem) {
	if len(points) == 0 {
		return "", nil
	}

	bucketSet := make(map[string]struct{})
	eventTotals := make(map[string]int64)
	countsByBucket := make(map[string]map[string]int64)

	for _, pt := range points {
		tKey := strings.TrimSpace(pt.T)
		if tKey == "" || pt.Y < 0 {
			continue
		}
		evName := strings.TrimSpace(pt.X)
		if evName == "" {
			evName = "(unnamed)"
		}
		bucketSet[tKey] = struct{}{}
		eventTotals[evName] += pt.Y
		if countsByBucket[tKey] == nil {
			countsByBucket[tKey] = make(map[string]int64)
		}
		countsByBucket[tKey][evName] += pt.Y
	}

	if len(bucketSet) == 0 {
		return "", nil
	}

	buckets := make([]string, 0, len(bucketSet))
	for t := range bucketSet {
		buckets = append(buckets, t)
	}
	sort.Slice(buckets, func(i, j int) bool {
		ti, oki := parseSeriesTimestamp(buckets[i])
		tj, okj := parseSeriesTimestamp(buckets[j])
		if oki && okj && !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return buckets[i] < buckets[j]
	})

	eventNames := make([]string, 0, len(eventTotals))
	for name := range eventTotals {
		eventNames = append(eventNames, name)
	}
	sort.Slice(eventNames, func(i, j int) bool {
		if eventTotals[eventNames[i]] != eventTotals[eventNames[j]] {
			return eventTotals[eventNames[i]] > eventTotals[eventNames[j]]
		}
		return eventNames[i] < eventNames[j]
	})

	const maxSeries = 5
	var seriesNames []string
	hasOther := false
	if len(eventNames) > maxSeries {
		seriesNames = append(seriesNames, eventNames[:maxSeries]...)
		hasOther = true
	} else {
		seriesNames = eventNames
	}

	legend := make([]eventSeriesLegendItem, 0, len(seriesNames)+1)
	colorBySeries := make(map[string]string, len(seriesNames)+1)
	for i, name := range seriesNames {
		idx := i % len(eventSeriesPalette)
		col := eventSeriesPalette[idx]
		colorBySeries[name] = col
		legend = append(legend, eventSeriesLegendItem{
			Name:        name,
			Color:       col,
			SwatchClass: fmt.Sprintf("swatch-%d", idx),
			Total:       eventTotals[name],
		})
	}
	if hasOther {
		var otherTotal int64
		for _, name := range eventNames[maxSeries:] {
			otherTotal += eventTotals[name]
		}
		otherIdx := len(eventSeriesPalette) - 1
		otherColor := eventSeriesPalette[otherIdx]
		colorBySeries["__other__"] = otherColor
		legend = append(legend, eventSeriesLegendItem{
			Name:        "Other",
			Color:       otherColor,
			SwatchClass: fmt.Sprintf("swatch-%d", otherIdx),
			Total:       otherTotal,
		})
	}

	n := len(buckets)
	bucketSums := make([]int64, n)
	var maxBucketTotal int64 = 1
	for bi, t := range buckets {
		var sum int64
		for _, c := range countsByBucket[t] {
			sum += c
		}
		bucketSums[bi] = sum
		if sum > maxBucketTotal {
			maxBucketTotal = sum
		}
	}

	yMax := float64(maxBucketTotal) * 1.12
	if yMax < 4 {
		yMax = 4
	}

	const (
		W    = 640.0
		H    = 230.0
		padT = 16.0
		padE = 14.0
		padB = 28.0
		padS = 46.0
	)
	plotW := W - padS - padE
	plotH := H - padT - padB
	barStep := plotW / float64(n)
	barW := math.Min(36.0, math.Max(6.0, barStep*0.66))

	var b strings.Builder
	b.Grow(4096)
	fmt.Fprintf(&b, `<svg class="chart-svg" viewBox="0 0 %.0f %.0f" role="group" aria-label="%s">`,
		W, H, template.HTMLEscapeString(i18n.T(locale, "events.seriesTitle")))

	// Gridlines & Y-axis labels
	for _, ratio := range []float64{0, 0.25, 0.5, 0.75, 1} {
		y := padT + plotH*(1-ratio)
		val := int64(math.Round(yMax * ratio))
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="var(--border)" stroke-dasharray="3 4" stroke-width="1"/>`,
			padS, y, W-padE, y)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="end" fill="var(--text-dim)" font-size="10.5" class="num">%s</text>`,
			padS-8, y+4, formatInt64(val))
	}

	// X-axis tick labels
	labels := make([]string, n)
	for i, t := range buckets {
		labels[i] = formatSeriesTickLabel(t)
	}
	for _, idx := range pickTickIndices(n, 5) {
		cx := padS + (float64(idx)+0.5)*barStep
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="var(--text-dim)" font-size="10.5" class="num">%s</text>`,
			cx, H-8, template.HTMLEscapeString(labels[idx]))
	}

	// Stacked bar segments
	for bi, t := range buckets {
		x := padS + (float64(bi)+0.5)*barStep - barW/2
		yCursor := padT + plotH
		m := countsByBucket[t]

		drawSeg := func(displayName, color string, cnt int64) {
			if cnt <= 0 {
				return
			}
			h := (float64(cnt) / yMax) * plotH
			if h < 2.5 {
				h = 2.5
			}
			y := yCursor - h
			if y < padT {
				h = yCursor - padT
				y = padT
			}
			yCursor = y
			tip := fmt.Sprintf("%s (%s): %s", displayName, labels[bi], formatInt64(cnt))
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="2" fill="%s" class="event-bar-seg" tabindex="0" aria-label="%s"><title>%s</title></rect>`,
				x, y, barW, h, color, template.HTMLEscapeString(tip), template.HTMLEscapeString(tip))
		}

		for _, name := range seriesNames {
			drawSeg(name, colorBySeries[name], m[name])
		}
		if hasOther {
			var otherCnt int64
			for _, name := range eventNames[maxSeries:] {
				otherCnt += m[name]
			}
			drawSeg("Other", colorBySeries["__other__"], otherCnt)
		}
	}

	b.WriteString(`</svg>`)
	return template.HTML(b.String()), legend
}

// BuildWeeklyHeatmapSVG builds a 7x24 Astral Observatory SVG grid (0=Sun..6=Sat x 00..23)
// with localized weekday labels, hover tooltips, and a teal-to-gold intensity heat scale.
func BuildWeeklyHeatmapSVG(locale string, matrix [7][24]int64) template.HTML {
	weekdayKeys := [7]string{
		"weekday.sun",
		"weekday.mon",
		"weekday.tue",
		"weekday.wed",
		"weekday.thu",
		"weekday.fri",
		"weekday.sat",
	}

	var maxVal int64
	for d := 0; d < 7; d++ {
		for h := 0; h < 24; h++ {
			if matrix[d][h] > maxVal {
				maxVal = matrix[d][h]
			}
		}
	}
	if maxVal <= 0 {
		maxVal = 1
	}

	const (
		W    = 760.0
		H    = 238.0
		padT = 28.0
		padE = 14.0
		padB = 10.0
		padS = 54.0
		gap  = 3.0
	)
	plotW := W - padS - padE
	plotH := H - padT - padB
	cellW := (plotW - 23*gap) / 24.0
	cellH := (plotH - 6*gap) / 7.0

	var b strings.Builder
	b.Grow(8192)
	fmt.Fprintf(&b, `<svg class="chart-svg heatmap-svg" viewBox="0 0 %.0f %.0f" role="group" aria-label="%s">`,
		W, H, template.HTMLEscapeString(i18n.T(locale, "sessions.weeklyTitle")))

	// Hour header labels 00..23
	for hr := 0; hr < 24; hr++ {
		cx := padS + float64(hr)*(cellW+gap) + cellW/2
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="var(--text-dim)" font-size="9.5" class="num">%02d</text>`,
			cx, padT-9, hr)
	}

	// Weekday rows (0=Sun..6=Sat)
	for dow := 0; dow < 7; dow++ {
		dayLabel := i18n.T(locale, weekdayKeys[dow])
		ry := padT + float64(dow)*(cellH+gap)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="end" dominant-baseline="central" fill="var(--text-muted)" font-size="11" font-weight="600">%s</text>`,
			padS-10, ry+cellH/2, template.HTMLEscapeString(dayLabel))

		for hr := 0; hr < 24; hr++ {
			cnt := matrix[dow][hr]
			level, fill := heatmapCellStyle(cnt, maxVal)
			rx := padS + float64(hr)*(cellW+gap)
			tip := fmt.Sprintf("%s %02d:00 — %s", dayLabel, hr, formatInt64(cnt))
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="4" fill="%s" stroke="var(--border)" stroke-width="0.6" class="heatmap-cell" data-day="%d" data-hour="%02d" data-count="%d" data-level="%d" tabindex="0" aria-label="%s"><title>%s</title></rect>`,
				rx, ry, cellW, cellH, fill, dow, hr, cnt, level, template.HTMLEscapeString(tip), template.HTMLEscapeString(tip))
		}
	}

	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func heatmapCellStyle(val, maxVal int64) (int, string) {
	if val <= 0 || maxVal <= 0 {
		return 0, "var(--surface-elevated)"
	}
	ratio := math.Pow(float64(val)/float64(maxVal), 0.55)
	switch {
	case ratio < 0.25:
		return 1, "rgba(45, 212, 191, 0.28)"
	case ratio < 0.52:
		return 2, "rgba(45, 212, 191, 0.62)"
	case ratio < 0.78:
		return 3, "rgba(212, 162, 76, 0.64)"
	default:
		return 4, "rgba(212, 162, 76, 0.94)"
	}
}

// BuildFunnelBarsSVG builds a zero-dependency Astral Observatory SVG funnel conversion chart
// showing proportional bars, visitor counts, remaining ratios, drop-offs, and median step times.
func BuildFunnelBarsSVG(locale string, steps []domain.FunnelStepResult, times domain.FunnelTimesResult) template.HTML {
	if len(steps) == 0 {
		return ""
	}

	var maxVisitors int64 = 1
	for _, st := range steps {
		if st.Visitors > maxVisitors {
			maxVisitors = st.Visitors
		}
	}

	const (
		W      = 720.0
		rowH   = 46.0
		padT   = 12.0
		padB   = 10.0
		labelW = 190.0
		statW  = 175.0
		padX   = 12.0
	)
	H := padT + padB + float64(len(steps))*rowH
	barX := labelW + padX
	barMaxW := W - barX - statW - padX

	var b strings.Builder
	b.Grow(2048)
	fmt.Fprintf(&b, `<svg class="chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="%s">`,
		W, H, template.HTMLEscapeString(i18n.T(locale, "funnels.conversion")))

	for i, st := range steps {
		y := padT + float64(i)*rowH
		stepLabel := fmt.Sprintf("%d. %s", i+1, st.Value)
		if runes := []rune(stepLabel); len(runes) > 26 {
			stepLabel = string(runes[:25]) + "…"
		}

		stepTypeLabel := st.Type
		switch st.Type {
		case "path":
			stepTypeLabel = i18n.T(locale, "funnels.typePath")
		case "event":
			stepTypeLabel = i18n.T(locale, "funnels.typeEvent")
		}
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" dominant-baseline="central" fill="var(--text)" font-size="12" font-weight="650">%s</text>`,
			padX, y+rowH/2-5, template.HTMLEscapeString(stepLabel))
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" dominant-baseline="central" fill="var(--text-dim)" font-size="10.5">%s</text>`,
			padX, y+rowH/2+11, template.HTMLEscapeString(stepTypeLabel))

		// Background track
		trackY := y + 10
		trackH := 24.0
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="6" fill="var(--surface-elevated)" stroke="var(--border)" stroke-width="0.8"/>`,
			barX, trackY, barMaxW, trackH)

		// Proportional conversion fill
		ratio := 0.0
		if maxVisitors > 0 && st.Visitors > 0 {
			ratio = float64(st.Visitors) / float64(maxVisitors)
			if ratio > 1 {
				ratio = 1
			}
		}
		fillW := ratio * barMaxW
		if st.Visitors > 0 && fillW < 6 {
			fillW = 6
		}
		fillColor := "var(--gold-strong)"
		if i > 0 {
			fillColor = "var(--teal)"
		}
		if fillW > 0 {
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="6" fill="%s" opacity="0.85"/>`,
				barX, trackY, fillW, trackH, fillColor)
		}

		// Right-side summary metrics
		remPct := st.Remaining * 100.0
		statLine := fmt.Sprintf("%s (%.1f%%)", formatInt64(st.Visitors), remPct)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" dominant-baseline="central" fill="var(--text)" font-size="11.5" font-weight="700" class="num">%s</text>`,
			barX+barMaxW+12, y+rowH/2-5, template.HTMLEscapeString(statLine))

		subParts := make([]string, 0, 2)
		if st.Dropoff != nil {
			subParts = append(subParts, fmt.Sprintf("-%.1f%%", *st.Dropoff*100.0))
		}
		if i < len(times.Steps) && times.Steps[i] != nil {
			subParts = append(subParts, formatDurationShort(*times.Steps[i]))
		}
		if len(subParts) > 0 {
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" dominant-baseline="central" fill="var(--text-dim)" font-size="10.5" class="num">%s</text>`,
				barX+barMaxW+12, y+rowH/2+11, template.HTMLEscapeString(strings.Join(subParts, " · ")))
		}
	}

	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func formatDurationShort(sec int64) string {
	if sec < 0 {
		sec = 0
	}
	if sec >= 3600 {
		return fmt.Sprintf("%dh %dm", sec/3600, (sec%3600)/60)
	}
	if sec >= 60 {
		return fmt.Sprintf("%dm %ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%ds", sec)
}

// BuildWebVitalsRatingHelper classifies a Core Web Vital measurement against Umami v3.5 thresholds.
// Returns the CSS rating badge class (vital-good, vital-warning, vital-poor) and the i18n label key.
func BuildWebVitalsRatingHelper(metric string, val float64) (string, string) {
	var goodMax, poorMax float64
	switch strings.ToLower(strings.TrimSpace(metric)) {
	case "lcp":
		goodMax, poorMax = 2500, 4000
	case "inp":
		goodMax, poorMax = 200, 500
	case "cls":
		goodMax, poorMax = 0.1, 0.25
	case "fcp":
		goodMax, poorMax = 1800, 3000
	case "ttfb":
		goodMax, poorMax = 800, 1800
	default:
		return "vital-neutral", ""
	}
	switch {
	case val <= goodMax:
		return "vital-good", "performance.good"
	case val <= poorMax:
		return "vital-warning", "performance.needsImprovement"
	default:
		return "vital-poor", "performance.poor"
	}
}
