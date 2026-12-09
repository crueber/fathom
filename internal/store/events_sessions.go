package store

import (
	"context"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

// PivotQuery configures event-data and session-data pivot, series, and numeric stats queries.
type PivotQuery struct {
	EventName       string
	PropertyName    string
	Metric          string // "sum" | "avg" | "count"
	DataType        int16
	PropertyFilters []PropertyFilterPredicate
}

// EventSessionStore defines Phase 4 read/write operations for events, event_data,
// sessions, session_links, and session_data analytics & pivots.
type EventSessionStore interface {
	ListWebsiteEvents(ctx context.Context, f AnalyticsFilter, page, pageSize, maxResults int) ([]domain.WebsiteEventRow, int, bool, error)
	GetEventsSeries(ctx context.Context, f AnalyticsFilter) ([]domain.EventSeriesPoint, error)
	GetWebsiteEventStats(ctx context.Context, f AnalyticsFilter) (domain.EventStatsSummary, error)
	ListEventData(ctx context.Context, f AnalyticsFilter, page, pageSize int) ([]domain.EventDataGroup, int, error)
	GetEventDataEvents(ctx context.Context, f AnalyticsFilter, eventName string) ([]domain.EventDataEventRow, error)
	GetEventDataFields(ctx context.Context, f AnalyticsFilter, eventName string) ([]domain.EventDataFieldRow, error)
	GetEventDataProperties(ctx context.Context, f AnalyticsFilter) ([]domain.EventDataEventRow, error)
	GetEventDataStats(ctx context.Context, f AnalyticsFilter) (domain.EventDataStats, error)
	GetEventDataValues(ctx context.Context, f AnalyticsFilter, eventName, propertyName string, dataType int16) ([]domain.EventDataValueRow, error)
	GetEventDataByID(ctx context.Context, websiteID, eventID uuid.UUID) ([]domain.EventDataItem, error)
	GetEventDataPivot(ctx context.Context, f AnalyticsFilter, pq PivotQuery, page, pageSize int) ([]domain.DataPivotRow, int, error)
	GetEventDataArraySeries(ctx context.Context, f AnalyticsFilter, pq PivotQuery) ([]domain.PivotSeriesPoint, error)
	GetEventDataDateSeries(ctx context.Context, f AnalyticsFilter, pq PivotQuery) ([]domain.PivotSeriesPoint, error)
	GetEventDataNumericSeries(ctx context.Context, f AnalyticsFilter, pq PivotQuery) ([]domain.PivotSeriesPoint, error)
	GetEventDataNumericStats(ctx context.Context, f AnalyticsFilter, pq PivotQuery) (domain.NumericStats, error)
	GetEventDataPropertySeries(ctx context.Context, f AnalyticsFilter, pq PivotQuery) ([]domain.PivotSeriesPoint, error)

	ListWebsiteSessions(ctx context.Context, f AnalyticsFilter, page, pageSize, maxResults int) ([]domain.WebsiteSessionRow, int, bool, error)
	GetWebsiteSessionStats(ctx context.Context, f AnalyticsFilter) (domain.SessionStats, error)
	GetWeeklyTraffic(ctx context.Context, f AnalyticsFilter) ([7][24]int64, error)
	GetWebsiteSession(ctx context.Context, websiteID, sessionID uuid.UUID) (domain.WebsiteSessionDetail, error)
	DeleteWebsiteSession(ctx context.Context, websiteID, sessionID uuid.UUID) error
	GetLinkedDistinctIDs(ctx context.Context, websiteID, sessionID uuid.UUID) ([]string, error)
	GetLinkedSessionIDs(ctx context.Context, websiteID uuid.UUID, distinctID string) ([]domain.LinkedSession, error)
	GetSessionActivity(ctx context.Context, websiteID uuid.UUID, sessionIDs []uuid.UUID, startAt, endAt time.Time) ([]domain.SessionActivityRow, error)
	GetSessionProperties(ctx context.Context, websiteID, sessionID uuid.UUID) ([]domain.SessionDataPropertyRow, error)
	GetSessionDataProperties(ctx context.Context, f AnalyticsFilter, propertyName string) ([]domain.EventDataFieldRow, error)
	GetSessionDataValues(ctx context.Context, f AnalyticsFilter, propertyName string, dataType int16) ([]domain.SessionDataValueRow, error)
	GetSessionDataPivot(ctx context.Context, f AnalyticsFilter, pq PivotQuery, page, pageSize int) ([]domain.DataPivotRow, int, error)
	GetSessionDataActivityStats(ctx context.Context, f AnalyticsFilter, pq PivotQuery) ([]domain.SessionDataActivityStatsRow, error)
	GetSessionDataArraySeries(ctx context.Context, f AnalyticsFilter, pq PivotQuery) ([]domain.PivotSeriesPoint, error)
	GetSessionDataDateSeries(ctx context.Context, f AnalyticsFilter, pq PivotQuery) ([]domain.PivotSeriesPoint, error)
	GetSessionDataNumericSeries(ctx context.Context, f AnalyticsFilter, pq PivotQuery) ([]domain.PivotSeriesPoint, error)
	GetSessionDataNumericStats(ctx context.Context, f AnalyticsFilter, pq PivotQuery) (domain.NumericStats, error)
	GetSessionDataPropertySeries(ctx context.Context, f AnalyticsFilter, pq PivotQuery) ([]domain.PivotSeriesPoint, error)
}
