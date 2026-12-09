package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/export"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func (s *Service) requireAnalyticsStore() error {
	if s.analytics == nil {
		return errors.New("analytics store unavailable")
	}
	return nil
}

func (s *Service) resolveSegmentAndCohort(ctx context.Context, f store.AnalyticsFilter, now time.Time, loc *time.Location) (store.AnalyticsFilter, error) {
	if f.SegmentID != nil {
		seg, err := s.store.GetSegment(ctx, f.WebsiteID, *f.SegmentID)
		if err != nil {
			return store.AnalyticsFilter{}, err
		}
		for _, r := range seg.Parameters.Filters {
			f.Predicates = append(f.Predicates, store.FilterPredicate{
				Field:    r.Name,
				Operator: store.FilterOperator(r.Operator),
				Value:    r.Value,
			})
		}
		for _, pf := range seg.Parameters.SessionPropertyFilters {
			f.PropertyFilters = append(f.PropertyFilters, store.PropertyFilterPredicate{
				Scope:    "session",
				Key:      pf.PropertyName,
				DataType: pf.DataType,
				Operator: store.FilterOperator(pf.Operator),
				Value:    pf.Value,
			})
		}
		if seg.Parameters.Match != "" && f.Match == "" {
			f.Match = seg.Parameters.Match
		}
		f.SegmentID = nil
	}

	if f.CohortID != nil {
		coh, err := s.store.GetCohort(ctx, f.WebsiteID, *f.CohortID)
		if err != nil {
			return store.AnalyticsFilter{}, err
		}
		cStart, cEnd, err := resolveCohortWindow(coh.Definition.DateRange, now, loc)
		if err != nil {
			return store.AnalyticsFilter{}, err
		}
		preds := make([]store.FilterPredicate, 0, len(coh.Definition.Filters))
		for _, r := range coh.Definition.Filters {
			preds = append(preds, store.FilterPredicate{
				Field:    r.Name,
				Operator: store.FilterOperator(r.Operator),
				Value:    r.Value,
			})
		}
		f.CohortFilter = &store.ResolvedCohortFilter{
			StartAt:     cStart,
			EndAt:       cEnd,
			Match:       coh.Definition.Match,
			Predicates:  preds,
			ActionType:  coh.Definition.Action.Type,
			ActionValue: coh.Definition.Action.Value,
		}
		f.CohortID = nil
	}

	return f, nil
}

func resolveCohortWindow(dateRange string, now time.Time, loc *time.Location) (time.Time, time.Time, error) {
	if start, end, ok := store.ParsePeriod(dateRange, now, loc); ok {
		return start, end, nil
	}
	if strings.HasPrefix(dateRange, "range:") {
		parts := strings.Split(dateRange, ":")
		if len(parts) == 3 {
			startMS, err1 := strconv.ParseInt(parts[1], 10, 64)
			endMS, err2 := strconv.ParseInt(parts[2], 10, 64)
			if err1 == nil && err2 == nil {
				return time.UnixMilli(startMS).UTC(), time.UnixMilli(endMS).UTC(), nil
			}
		}
	}
	return time.Time{}, time.Time{}, fmt.Errorf("%w: invalid cohort dateRange %q", domain.ErrValidation, dateRange)
}

func (s *Service) prepareAnalyticsFilter(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) (store.AnalyticsFilter, websiteAccess, error) {
	if err := s.requireAnalyticsStore(); err != nil {
		return store.AnalyticsFilter{}, websiteAccess{}, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, f.WebsiteID)
	if err != nil {
		return store.AnalyticsFilter{}, websiteAccess{}, err
	}

	now := s.now()
	if f.StartAt.IsZero() && f.EndAt.IsZero() {
		f.EndAt = now
		f.StartAt = now.Add(-24 * time.Hour)
	} else if f.StartAt.IsZero() {
		f.StartAt = f.EndAt.Add(-24 * time.Hour)
	} else if f.EndAt.IsZero() {
		f.EndAt = now
	}
	if f.EndAt.Before(f.StartAt) {
		return store.AnalyticsFilter{}, websiteAccess{}, fmt.Errorf("%w: endAt must be >= startAt", domain.ErrValidation)
	}

	if access.website.ResetAt != nil && f.StartAt.Before(*access.website.ResetAt) {
		f.StartAt = *access.website.ResetAt
	}

	tz, loc := store.ValidateTimezone(f.Timezone)
	f.Timezone = tz
	f.Unit = store.ResolveUnit(f.StartAt, f.EndAt, f.Unit)

	f, err = s.resolveSegmentAndCohort(ctx, f, now, loc)
	if err != nil {
		return store.AnalyticsFilter{}, websiteAccess{}, err
	}
	return f, access, nil
}

// GetWebsiteStats returns top-line traffic metrics paired with the comparison period.
func (s *Service) GetWebsiteStats(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) (domain.StatsWithComparison, error) {
	f, access, err := s.prepareAnalyticsFilter(ctx, p, f)
	if err != nil {
		return domain.StatsWithComparison{}, err
	}

	compare := f.Compare
	if compare == "" {
		compare = "prev"
	}
	if compare != "prev" && compare != "yoy" {
		return domain.StatsWithComparison{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
	}
	f.Compare = ""

	if f.EndAt.Before(f.StartAt) {
		return domain.StatsWithComparison{}, nil
	}

	current, err := s.analytics.GetWebsiteStats(ctx, f)
	if err != nil {
		return domain.StatsWithComparison{}, err
	}

	now := s.now()
	cmpStart, cmpEnd, ok := store.ComputeCompareRange(compare, f.StartAt, f.EndAt, &now)
	if !ok {
		return domain.StatsWithComparison{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
	}

	var comparison domain.StatsSummary
	if !cmpEnd.Before(cmpStart) {
		if access.website.ResetAt != nil {
			if cmpEnd.Before(*access.website.ResetAt) {
				return domain.StatsWithComparison{StatsSummary: current}, nil
			}
			if cmpStart.Before(*access.website.ResetAt) {
				cmpStart = *access.website.ResetAt
			}
		}
		cmpFilter := f
		cmpFilter.StartAt = cmpStart
		cmpFilter.EndAt = cmpEnd
		comparison, err = s.analytics.GetWebsiteStats(ctx, cmpFilter)
		if err != nil {
			return domain.StatsWithComparison{}, err
		}
	}

	return domain.StatsWithComparison{
		StatsSummary: current,
		Comparison:   comparison,
	}, nil
}

// GetWebsitePageviews returns time-bucketed pageviews and visitor series with optional comparison.
func (s *Service) GetWebsitePageviews(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) (domain.PageviewsSeries, error) {
	f, access, err := s.prepareAnalyticsFilter(ctx, p, f)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}

	if f.Compare != "" && f.Compare != "prev" && f.Compare != "yoy" {
		return domain.PageviewsSeries{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, f.Compare)
	}

	if f.EndAt.Before(f.StartAt) {
		return domain.PageviewsSeries{
			Pageviews: []domain.SeriesPoint{},
			Sessions:  []domain.SeriesPoint{},
			StartDate: f.StartAt,
			EndDate:   f.EndAt,
		}, nil
	}

	compare := f.Compare
	f.Compare = ""

	series, err := s.analytics.GetPageviewsSeries(ctx, f)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}

	if compare == "prev" || compare == "yoy" {
		now := s.now()
		cmpStart, cmpEnd, ok := store.ComputeCompareRange(compare, f.StartAt, f.EndAt, &now)
		if !ok {
			return domain.PageviewsSeries{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
		}
		if cmpEnd.Before(cmpStart) || (access.website.ResetAt != nil && cmpEnd.Before(*access.website.ResetAt)) {
			series.Compare = &domain.PageviewsSeries{
				Pageviews: []domain.SeriesPoint{},
				Sessions:  []domain.SeriesPoint{},
				StartDate: cmpStart,
				EndDate:   cmpEnd,
			}
			return series, nil
		}

		cmpFilter := f
		cmpFilter.StartAt = cmpStart
		cmpFilter.EndAt = cmpEnd
		if access.website.ResetAt != nil && cmpFilter.StartAt.Before(*access.website.ResetAt) {
			cmpFilter.StartAt = *access.website.ResetAt
		}
		cmpSeries, err := s.analytics.GetPageviewsSeries(ctx, cmpFilter)
		if err != nil {
			return domain.PageviewsSeries{}, err
		}
		if access.website.ResetAt != nil && cmpFilter.StartAt.After(cmpStart) {
			cmpSeries.Pageviews = store.ZeroFillSeries(cmpStart, cmpEnd, f.Unit, f.Timezone, cmpSeries.Pageviews)
			cmpSeries.Sessions = store.ZeroFillSeries(cmpStart, cmpEnd, f.Unit, f.Timezone, cmpSeries.Sessions)
		}
		cmpSeries.StartDate = cmpStart
		cmpSeries.EndDate = cmpEnd
		series.Compare = &cmpSeries
	}

	return series, nil
}

// GetWebsiteMetrics returns breakdown counts for metricType.
func (s *Service) GetWebsiteMetrics(ctx context.Context, p domain.Principal, metricType string, f store.AnalyticsFilter) ([]domain.MetricRow, error) {
	if !store.IsValidMetricType(metricType) {
		return nil, fmt.Errorf("%w: unsupported metric type %q", domain.ErrValidation, metricType)
	}
	f, _, err := s.prepareAnalyticsFilter(ctx, p, f)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.MetricRow{}, nil
	}
	return s.analytics.GetMetrics(ctx, metricType, f)
}

// GetWebsiteExpandedMetrics returns full engagement rows for metricType.
func (s *Service) GetWebsiteExpandedMetrics(ctx context.Context, p domain.Principal, metricType string, f store.AnalyticsFilter) ([]domain.ExpandedMetricRow, error) {
	if !store.IsValidMetricType(metricType) {
		return nil, fmt.Errorf("%w: unsupported metric type %q", domain.ErrValidation, metricType)
	}
	f, _, err := s.prepareAnalyticsFilter(ctx, p, f)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.ExpandedMetricRow{}, nil
	}
	return s.analytics.GetExpandedMetrics(ctx, metricType, f)
}

// GetWebsiteValues returns top autocomplete values for a filterable field.
func (s *Service) GetWebsiteValues(ctx context.Context, p domain.Principal, field string, f store.AnalyticsFilter) ([]domain.ValueRow, error) {
	if !store.IsValidValueField(field) {
		return nil, fmt.Errorf("%w: invalid value field %q", domain.ErrValidation, field)
	}
	f, _, err := s.prepareAnalyticsFilter(ctx, p, f)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.ValueRow{}, nil
	}
	return s.analytics.GetValues(ctx, field, f)
}

// GetWebsiteActive returns distinct visitors seen in the last 5 minutes.
func (s *Service) GetWebsiteActive(ctx context.Context, p domain.Principal, websiteID uuid.UUID) (int64, error) {
	if err := s.requireAnalyticsStore(); err != nil {
		return 0, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return 0, err
	}
	since := s.now().Add(-5 * time.Minute)
	if access.website.ResetAt != nil && since.Before(*access.website.ResetAt) {
		since = *access.website.ResetAt
	}
	return s.analytics.GetActiveVisitors(ctx, websiteID, since)
}

// GetWebsiteDateRange returns the earliest and latest recorded event timestamps for websiteID.
func (s *Service) GetWebsiteDateRange(ctx context.Context, p domain.Principal, websiteID uuid.UUID) (domain.DateRange, error) {
	if err := s.requireAnalyticsStore(); err != nil {
		return domain.DateRange{}, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.DateRange{}, err
	}
	dr, err := s.analytics.GetDateRange(ctx, websiteID)
	if err != nil {
		return domain.DateRange{}, err
	}
	if access.website.ResetAt != nil {
		if dr.EndDate != nil && dr.EndDate.Before(*access.website.ResetAt) {
			return domain.DateRange{}, nil
		}
		if dr.StartDate != nil && dr.StartDate.Before(*access.website.ResetAt) {
			t := *access.website.ResetAt
			dr.StartDate = &t
		}
	}
	return dr, nil
}

// GetWebsiteRealtime returns live 30-minute activity, breakdowns, and minute series.
func (s *Service) GetWebsiteRealtime(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) (domain.RealtimeData, error) {
	if err := s.requireAnalyticsStore(); err != nil {
		return domain.RealtimeData{}, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, f.WebsiteID)
	if err != nil {
		return domain.RealtimeData{}, err
	}

	now := s.now()
	f.EndAt = now
	f.StartAt = now.Add(-30 * time.Minute).Truncate(time.Minute)
	if access.website.ResetAt != nil && f.StartAt.Before(*access.website.ResetAt) {
		f.StartAt = *access.website.ResetAt
	}

	tz, loc := store.ValidateTimezone(f.Timezone)
	f.Timezone = tz
	f.Unit = store.UnitMinute

	f, err = s.resolveSegmentAndCohort(ctx, f, now, loc)
	if err != nil {
		return domain.RealtimeData{}, err
	}

	if f.EndAt.Before(f.StartAt) {
		return domain.RealtimeData{
			Countries: map[string]int64{},
			URLs:      map[string]int64{},
			Referrers: map[string]int64{},
			Events:    []domain.RealtimeEvent{},
			Series: domain.RealtimeSeries{
				Views:    []domain.SeriesPoint{},
				Visitors: []domain.SeriesPoint{},
			},
			Timestamp: now.UnixMilli(),
		}, nil
	}

	return s.analytics.GetRealtimeActivity(ctx, f)
}

// ExportWebsiteZIP exports 7 metric CSVs in a formula-sanitized ZIP archive.
func (s *Service) ExportWebsiteZIP(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) (filename string, zipBytes []byte, err error) {
	f, access, err := s.prepareAnalyticsFilter(ctx, p, f)
	if err != nil {
		return "", nil, err
	}

	if f.Limit <= 0 {
		f.Limit = 500
	} else if f.Limit > 10000 {
		f.Limit = 10000
	}
	f.Offset = 0

	specs := []struct {
		metric   string
		filename string
	}{
		{"event", "events.csv"},
		{"path", "pages.csv"},
		{"referrer", "referrers.csv"},
		{"browser", "browsers.csv"},
		{"os", "os.csv"},
		{"device", "devices.csv"},
		{"country", "countries.csv"},
	}

	tables := make([]export.Table, 0, len(specs))
	for _, spec := range specs {
		var rows []domain.MetricRow
		if !f.EndAt.Before(f.StartAt) {
			rows, err = s.analytics.GetMetrics(ctx, spec.metric, f)
			if err != nil {
				return "", nil, err
			}
		}
		csvRows := make([][]string, 0, len(rows))
		for _, r := range rows {
			csvRows = append(csvRows, []string{r.X, strconv.FormatInt(r.Y, 10)})
		}
		tables = append(tables, export.Table{
			Filename: spec.filename,
			Headers:  []string{"x", "y"},
			Rows:     csvRows,
		})
	}

	var buf bytes.Buffer
	if err := export.WriteZIP(&buf, tables); err != nil {
		return "", nil, err
	}
	return safeExportZIPFilename(access.website.Domain, access.website.ID), buf.Bytes(), nil
}

func safeExportZIPFilename(domainName string, websiteID uuid.UUID) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(domainName)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	slug := strings.Trim(b.String(), ".-_")
	if slug == "" {
		slug = websiteID.String()
	}
	return fmt.Sprintf("fathom-%s.zip", slug)
}
