package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func (s *Service) requireEventSessionStore() error {
	if s.eventSessions == nil {
		return errors.New("event/session store unavailable")
	}
	return nil
}

func validateServiceTimezone(tz string) (string, *time.Location, error) {
	if tz == "" || strings.EqualFold(tz, "utc") {
		return "UTC", time.UTC, nil
	}
	if len(tz) > 64 {
		return "", nil, fmt.Errorf("%w: timezone too long", domain.ErrValidation)
	}
	canonical, loc, err := store.ParseTimezone(tz)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	return canonical, loc, nil
}

func isValidServiceUnit(unit string) bool {
	switch unit {
	case store.UnitMinute, store.UnitHour, store.UnitDay, store.UnitMonth, store.UnitYear:
		return true
	default:
		return false
	}
}

func normalizePivotQuery(pq store.PivotQuery) (store.PivotQuery, error) {
	switch pq.Metric {
	case "":
		pq.Metric = "sum"
	case "sum", "avg", "count":
	default:
		return store.PivotQuery{}, fmt.Errorf("%w: unsupported metric %q", domain.ErrValidation, pq.Metric)
	}
	return pq, nil
}

func (s *Service) prepareEventSessionFilter(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) (store.AnalyticsFilter, websiteAccess, error) {
	if err := s.requireEventSessionStore(); err != nil {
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

	tz, loc, err := validateServiceTimezone(f.Timezone)
	if err != nil {
		return store.AnalyticsFilter{}, websiteAccess{}, err
	}
	f.Timezone = tz

	if f.Unit != "" && !isValidServiceUnit(f.Unit) {
		return store.AnalyticsFilter{}, websiteAccess{}, fmt.Errorf("%w: unsupported time unit %q", domain.ErrValidation, f.Unit)
	}
	f.Unit = store.ResolveUnit(f.StartAt, f.EndAt, f.Unit)

	f, err = s.resolveSegmentAndCohort(ctx, f, now, loc)
	if err != nil {
		return store.AnalyticsFilter{}, websiteAccess{}, err
	}
	return f, access, nil
}

func (s *Service) prepareEventSessionPivot(
	ctx context.Context,
	p domain.Principal,
	f store.AnalyticsFilter,
	pq store.PivotQuery,
) (store.AnalyticsFilter, store.PivotQuery, error) {
	normPQ, err := normalizePivotQuery(pq)
	if err != nil {
		return store.AnalyticsFilter{}, store.PivotQuery{}, err
	}
	prepared, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return store.AnalyticsFilter{}, store.PivotQuery{}, err
	}
	return prepared, normPQ, nil
}

// ListWebsiteEvents returns paginated raw events (excluding performance events) for a website.
func (s *Service) ListWebsiteEvents(
	ctx context.Context,
	p domain.Principal,
	f store.AnalyticsFilter,
	page, pageSize, maxResults int,
) ([]domain.WebsiteEventRow, int, bool, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return nil, 0, false, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.WebsiteEventRow{}, 0, false, nil
	}
	return s.eventSessions.ListWebsiteEvents(ctx, f, page, pageSize, maxResults)
}

// GetEventsSeries returns time-bucketed custom-event counts grouped by event name.
func (s *Service) GetEventsSeries(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) ([]domain.EventSeriesPoint, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.EventSeriesPoint{}, nil
	}
	return s.eventSessions.GetEventsSeries(ctx, f)
}

// GetWebsiteEventStats returns custom-event aggregates paired with the comparison period.
func (s *Service) GetWebsiteEventStats(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) (domain.EventStatsWithComparison, error) {
	f, access, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return domain.EventStatsWithComparison{}, err
	}

	compare := f.Compare
	if compare == "" {
		compare = "prev"
	}
	if compare != "prev" && compare != "yoy" {
		return domain.EventStatsWithComparison{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
	}
	f.Compare = ""

	if f.EndAt.Before(f.StartAt) {
		return domain.EventStatsWithComparison{}, nil
	}

	current, err := s.eventSessions.GetWebsiteEventStats(ctx, f)
	if err != nil {
		return domain.EventStatsWithComparison{}, err
	}

	now := s.now()
	cmpStart, cmpEnd, ok := store.ComputeCompareRange(compare, f.StartAt, f.EndAt, &now)
	if !ok {
		return domain.EventStatsWithComparison{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
	}

	var comparison domain.EventStatsSummary
	if !cmpEnd.Before(cmpStart) {
		if access.website.ResetAt != nil {
			if cmpEnd.Before(*access.website.ResetAt) {
				return domain.EventStatsWithComparison{EventStatsSummary: current}, nil
			}
			if cmpStart.Before(*access.website.ResetAt) {
				cmpStart = *access.website.ResetAt
			}
		}
		cmpFilter := f
		cmpFilter.StartAt = cmpStart
		cmpFilter.EndAt = cmpEnd
		comparison, err = s.eventSessions.GetWebsiteEventStats(ctx, cmpFilter)
		if err != nil {
			return domain.EventStatsWithComparison{}, err
		}
	}

	return domain.EventStatsWithComparison{
		EventStatsSummary: current,
		Comparison:        comparison,
	}, nil
}

// ListEventData returns paginated event_data items grouped by event_id.
func (s *Service) ListEventData(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, page, pageSize int) ([]domain.EventDataGroup, int, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return nil, 0, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.EventDataGroup{}, 0, nil
	}
	return s.eventSessions.ListEventData(ctx, f, page, pageSize)
}

// GetEventDataEvents returns event property summaries, optionally detailed by value for eventName.
func (s *Service) GetEventDataEvents(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, eventName string) ([]domain.EventDataEventRow, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.EventDataEventRow{}, nil
	}
	return s.eventSessions.GetEventDataEvents(ctx, f, eventName)
}

// GetEventDataFields returns property keys, types, and counts across event_data.
func (s *Service) GetEventDataFields(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, eventName string) ([]domain.EventDataFieldRow, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.EventDataFieldRow{}, nil
	}
	return s.eventSessions.GetEventDataFields(ctx, f, eventName)
}

// GetEventDataProperties returns top (eventName, propertyName, dataType) combinations ordered by count.
func (s *Service) GetEventDataProperties(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) ([]domain.EventDataEventRow, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.EventDataEventRow{}, nil
	}
	return s.eventSessions.GetEventDataProperties(ctx, f)
}

// GetEventDataStats summarizes distinct events with data, distinct property keys, and total records.
func (s *Service) GetEventDataStats(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) (domain.EventDataStats, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return domain.EventDataStats{}, err
	}
	if f.EndAt.Before(f.StartAt) {
		return domain.EventDataStats{}, nil
	}
	return s.eventSessions.GetEventDataStats(ctx, f)
}

// GetEventDataValues returns top property values with counts and pre-limit grandTotal.
func (s *Service) GetEventDataValues(
	ctx context.Context,
	p domain.Principal,
	f store.AnalyticsFilter,
	eventName, propertyName string,
	dataType int16,
) ([]domain.EventDataValueRow, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.EventDataValueRow{}, nil
	}
	return s.eventSessions.GetEventDataValues(ctx, f, eventName, propertyName, dataType)
}

// GetEventDataByID returns all typed event_data properties for a single event.
func (s *Service) GetEventDataByID(ctx context.Context, p domain.Principal, websiteID, eventID uuid.UUID) ([]domain.EventDataItem, error) {
	if err := s.requireEventSessionStore(); err != nil {
		return nil, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return nil, err
	}
	items, err := s.eventSessions.GetEventDataByID(ctx, websiteID, eventID)
	if err != nil {
		return nil, err
	}
	if access.website.ResetAt != nil {
		filtered := make([]domain.EventDataItem, 0, len(items))
		for _, item := range items {
			if !item.CreatedAt.Before(*access.website.ResetAt) {
				filtered = append(filtered, item)
			}
		}
		return filtered, nil
	}
	if items == nil {
		return []domain.EventDataItem{}, nil
	}
	return items, nil
}

// GetEventDataPivot returns paginated pivoted event rows with aligned propertyKeys and propertyValues.
func (s *Service) GetEventDataPivot(
	ctx context.Context,
	p domain.Principal,
	f store.AnalyticsFilter,
	pq store.PivotQuery,
	page, pageSize int,
) ([]domain.DataPivotRow, int, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return nil, 0, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.DataPivotRow{}, 0, nil
	}
	return s.eventSessions.GetEventDataPivot(ctx, f, pq, page, pageSize)
}

// GetEventDataArraySeries returns time-bucketed occurrence counts for an array event property.
func (s *Service) GetEventDataArraySeries(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.PivotSeriesPoint{}, nil
	}
	return s.eventSessions.GetEventDataArraySeries(ctx, f, pq)
}

// GetEventDataDateSeries returns counts grouped by exact timestamp of a date event property.
func (s *Service) GetEventDataDateSeries(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.PivotSeriesPoint{}, nil
	}
	return s.eventSessions.GetEventDataDateSeries(ctx, f, pq)
}

// GetEventDataNumericSeries returns time-bucketed sum, avg, or count over a numeric event property.
func (s *Service) GetEventDataNumericSeries(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.PivotSeriesPoint{}, nil
	}
	return s.eventSessions.GetEventDataNumericSeries(ctx, f, pq)
}

// GetEventDataNumericStats computes total, average, median, max, and min for a numeric event property.
func (s *Service) GetEventDataNumericStats(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (domain.NumericStats, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return domain.NumericStats{}, err
	}
	if f.EndAt.Before(f.StartAt) {
		return domain.NumericStats{}, nil
	}
	return s.eventSessions.GetEventDataNumericStats(ctx, f, pq)
}

// GetEventDataPropertySeries returns time-bucketed counts grouped by string/boolean event property value.
func (s *Service) GetEventDataPropertySeries(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.PivotSeriesPoint{}, nil
	}
	return s.eventSessions.GetEventDataPropertySeries(ctx, f, pq)
}

// ListWebsiteSessions returns paginated session summaries with visit/view/event rollups.
func (s *Service) ListWebsiteSessions(
	ctx context.Context,
	p domain.Principal,
	f store.AnalyticsFilter,
	page, pageSize, maxResults int,
) ([]domain.WebsiteSessionRow, int, bool, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return nil, 0, false, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.WebsiteSessionRow{}, 0, false, nil
	}
	return s.eventSessions.ListWebsiteSessions(ctx, f, page, pageSize, maxResults)
}

// GetWebsiteSessionStats aggregates pageviews, visitors, visits, distinct countries, and events.
func (s *Service) GetWebsiteSessionStats(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) (domain.SessionStats, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return domain.SessionStats{}, err
	}
	if f.EndAt.Before(f.StartAt) {
		return domain.SessionStats{}, nil
	}
	return s.eventSessions.GetWebsiteSessionStats(ctx, f)
}

// GetWebsiteWeeklyTraffic returns a 7x24 matrix (0=Sunday..6=Saturday, 0..23 hours) of distinct session counts.
func (s *Service) GetWebsiteWeeklyTraffic(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) ([7][24]int64, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return [7][24]int64{}, err
	}
	if f.EndAt.Before(f.StartAt) {
		return [7][24]int64{}, nil
	}
	return s.eventSessions.GetWeeklyTraffic(ctx, f)
}

// GetWebsiteSession returns detailed session metadata and enforces the multi-identity collision guard.
func (s *Service) GetWebsiteSession(ctx context.Context, p domain.Principal, websiteID, sessionID uuid.UUID) (domain.WebsiteSessionDetail, error) {
	if err := s.requireEventSessionStore(); err != nil {
		return domain.WebsiteSessionDetail{}, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.WebsiteSessionDetail{}, err
	}
	detail, err := s.eventSessions.GetWebsiteSession(ctx, websiteID, sessionID)
	if err != nil {
		return domain.WebsiteSessionDetail{}, err
	}
	if access.website.ResetAt != nil && detail.LastAt.Before(*access.website.ResetAt) {
		return domain.WebsiteSessionDetail{}, domain.ErrNotFound
	}

	distinctIDs := detail.DistinctIDs
	if len(distinctIDs) == 0 {
		linked, err := s.eventSessions.GetLinkedDistinctIDs(ctx, websiteID, sessionID)
		if err != nil {
			return domain.WebsiteSessionDetail{}, err
		}
		distinctIDs = linked
		if len(distinctIDs) == 0 && detail.DistinctID != "" {
			distinctIDs = []string{detail.DistinctID}
		}
	}
	if distinctIDs == nil {
		distinctIDs = []string{}
	}
	detail.DistinctIDs = distinctIDs

	if len(distinctIDs) == 1 {
		detail.DistinctID = distinctIDs[0]
		if detail.StitchedSessionCount <= 0 {
			linkedSessions, err := s.eventSessions.GetLinkedSessionIDs(ctx, websiteID, detail.DistinctID)
			if err != nil {
				return domain.WebsiteSessionDetail{}, err
			}
			seen := map[uuid.UUID]struct{}{sessionID: {}}
			for _, ls := range linkedSessions {
				seen[ls.SessionID] = struct{}{}
			}
			detail.StitchedSessionCount = len(seen)
		}
	} else {
		detail.DistinctID = ""
		detail.StitchedSessionCount = 1
	}
	detail.CanDelete = access.canManage
	return detail, nil
}

// DeleteWebsiteSession removes a session and its session_links for website managers.
func (s *Service) DeleteWebsiteSession(ctx context.Context, p domain.Principal, websiteID, sessionID uuid.UUID) error {
	if err := s.requireEventSessionStore(); err != nil {
		return err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return err
	}
	if !access.canManage {
		return domain.ErrForbidden
	}
	return s.eventSessions.DeleteWebsiteSession(ctx, websiteID, sessionID)
}

// GetSessionActivity returns recent activity for a session, stitching linked sessions when
// a single distinctId is resolved and widening [startAt, endAt] to month boundaries.
func (s *Service) GetSessionActivity(
	ctx context.Context,
	p domain.Principal,
	websiteID, sessionID uuid.UUID,
	startAt, endAt time.Time,
	timezone, distinctID string,
) ([]domain.SessionActivityRow, error) {
	if err := s.requireEventSessionStore(); err != nil {
		return nil, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return nil, err
	}
	_, loc, err := validateServiceTimezone(timezone)
	if err != nil {
		return nil, err
	}

	now := s.now()
	if startAt.IsZero() && endAt.IsZero() {
		endAt = now
		startAt = now.Add(-24 * time.Hour)
	} else if startAt.IsZero() {
		startAt = endAt.Add(-24 * time.Hour)
	} else if endAt.IsZero() {
		endAt = now
	}
	if endAt.Before(startAt) {
		return nil, fmt.Errorf("%w: endAt must be >= startAt", domain.ErrValidation)
	}

	if access.website.ResetAt != nil && startAt.Before(*access.website.ResetAt) {
		startAt = *access.website.ResetAt
	}
	if endAt.Before(startAt) {
		return []domain.SessionActivityRow{}, nil
	}

	var resolvedDistinctID string
	if distinctID != "" {
		resolvedDistinctID = distinctID
	} else {
		linkedDIDs, err := s.eventSessions.GetLinkedDistinctIDs(ctx, websiteID, sessionID)
		if err != nil {
			return nil, err
		}
		if len(linkedDIDs) == 1 {
			resolvedDistinctID = linkedDIDs[0]
		}
		// Collision guard: >1 distinct_id linked without explicit override; query only sessionID.
	}

	sessionIDs := []uuid.UUID{sessionID}
	if resolvedDistinctID != "" {
		linkedSessions, err := s.eventSessions.GetLinkedSessionIDs(ctx, websiteID, resolvedDistinctID)
		if err != nil {
			return nil, err
		}
		seen := map[uuid.UUID]struct{}{sessionID: {}}
		minTime := startAt
		maxTime := endAt
		for _, ls := range linkedSessions {
			if _, ok := seen[ls.SessionID]; !ok {
				seen[ls.SessionID] = struct{}{}
				sessionIDs = append(sessionIDs, ls.SessionID)
			}
			if !ls.CreatedAt.IsZero() {
				if ls.CreatedAt.Before(minTime) {
					minTime = ls.CreatedAt
				}
				if ls.CreatedAt.After(maxTime) {
					maxTime = ls.CreatedAt
				}
			}
		}

		if len(sessionIDs) > 1 {
			minZoned := minTime.In(loc)
			maxZoned := maxTime.In(loc)
			startAt = time.Date(minZoned.Year(), minZoned.Month(), 1, 0, 0, 0, 0, loc).UTC()
			endAt = time.Date(maxZoned.Year(), maxZoned.Month()+1, 0, 23, 59, 59, 999*int(time.Millisecond), loc).UTC()
			if endAt.Before(maxTime) {
				endAt = maxTime
			}
			if access.website.ResetAt != nil && startAt.Before(*access.website.ResetAt) {
				startAt = *access.website.ResetAt
			}
			if endAt.Before(startAt) {
				return []domain.SessionActivityRow{}, nil
			}
		}
	}

	return s.eventSessions.GetSessionActivity(ctx, websiteID, sessionIDs, startAt, endAt)
}

// GetSessionProperties returns persisted session_data properties for a single session.
func (s *Service) GetSessionProperties(ctx context.Context, p domain.Principal, websiteID, sessionID uuid.UUID) ([]domain.SessionDataPropertyRow, error) {
	if err := s.requireEventSessionStore(); err != nil {
		return nil, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return nil, err
	}
	rows, err := s.eventSessions.GetSessionProperties(ctx, websiteID, sessionID)
	if err != nil {
		return nil, err
	}
	if access.website.ResetAt != nil {
		filtered := make([]domain.SessionDataPropertyRow, 0, len(rows))
		for _, row := range rows {
			if !row.CreatedAt.Before(*access.website.ResetAt) {
				filtered = append(filtered, row)
			}
		}
		return filtered, nil
	}
	if rows == nil {
		return []domain.SessionDataPropertyRow{}, nil
	}
	return rows, nil
}

// GetSessionDataProperties returns session property keys and distinct session counts.
func (s *Service) GetSessionDataProperties(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, propertyName string) ([]domain.EventDataFieldRow, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.EventDataFieldRow{}, nil
	}
	return s.eventSessions.GetSessionDataProperties(ctx, f, propertyName)
}

// GetSessionDataValues returns session property value counts across matching events.
func (s *Service) GetSessionDataValues(
	ctx context.Context,
	p domain.Principal,
	f store.AnalyticsFilter,
	propertyName string,
	dataType int16,
) ([]domain.SessionDataValueRow, error) {
	f, _, err := s.prepareEventSessionFilter(ctx, p, f)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.SessionDataValueRow{}, nil
	}
	return s.eventSessions.GetSessionDataValues(ctx, f, propertyName, dataType)
}

// GetSessionDataPivot returns paginated pivoted session rows with aligned propertyKeys and propertyValues.
func (s *Service) GetSessionDataPivot(
	ctx context.Context,
	p domain.Principal,
	f store.AnalyticsFilter,
	pq store.PivotQuery,
	page, pageSize int,
) ([]domain.DataPivotRow, int, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return nil, 0, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.DataPivotRow{}, 0, nil
	}
	return s.eventSessions.GetSessionDataPivot(ctx, f, pq, page, pageSize)
}

// GetSessionDataActivityStats returns activity, sessions, visits, views, and events grouped by string session property.
func (s *Service) GetSessionDataActivityStats(
	ctx context.Context,
	p domain.Principal,
	f store.AnalyticsFilter,
	pq store.PivotQuery,
) ([]domain.SessionDataActivityStatsRow, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.SessionDataActivityStatsRow{}, nil
	}
	return s.eventSessions.GetSessionDataActivityStats(ctx, f, pq)
}

// GetSessionDataArraySeries returns time-bucketed distinct session counts for an array session property.
func (s *Service) GetSessionDataArraySeries(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.PivotSeriesPoint{}, nil
	}
	return s.eventSessions.GetSessionDataArraySeries(ctx, f, pq)
}

// GetSessionDataDateSeries returns distinct session counts grouped by exact timestamp of a date session property.
func (s *Service) GetSessionDataDateSeries(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.PivotSeriesPoint{}, nil
	}
	return s.eventSessions.GetSessionDataDateSeries(ctx, f, pq)
}

// GetSessionDataNumericSeries returns time-bucketed sum, avg, or distinct-session count over a numeric session property.
func (s *Service) GetSessionDataNumericSeries(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.PivotSeriesPoint{}, nil
	}
	return s.eventSessions.GetSessionDataNumericSeries(ctx, f, pq)
}

// GetSessionDataNumericStats computes total, average, median, max, and min for a numeric session property.
func (s *Service) GetSessionDataNumericStats(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (domain.NumericStats, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return domain.NumericStats{}, err
	}
	if f.EndAt.Before(f.StartAt) {
		return domain.NumericStats{}, nil
	}
	return s.eventSessions.GetSessionDataNumericStats(ctx, f, pq)
}

// GetSessionDataPropertySeries returns time-bucketed distinct session counts grouped by string/boolean session property value.
func (s *Service) GetSessionDataPropertySeries(ctx context.Context, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	f, pq, err := s.prepareEventSessionPivot(ctx, p, f, pq)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.PivotSeriesPoint{}, nil
	}
	return s.eventSessions.GetSessionDataPropertySeries(ctx, f, pq)
}
