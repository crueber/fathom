package domain

import (
	"time"

	"github.com/google/uuid"
)

// FilterRule is a persisted filter rule stored in segment parameters or cohort definitions.
type FilterRule struct {
	Name     string `json:"name"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
}

// PropertyFilterRule is a persisted property filter rule for event or session data.
type PropertyFilterRule struct {
	PropertyName string `json:"propertyName"`
	DataType     int16  `json:"dataType"`
	Operator     string `json:"operator"`
	Value        string `json:"value"`
}

// SegmentParameters holds the JSONB filter configuration for a saved segment.
type SegmentParameters struct {
	Filters                []FilterRule         `json:"filters"`
	SessionPropertyFilters []PropertyFilterRule `json:"sessionPropertyFilters,omitempty"`
	Match                  string               `json:"match,omitempty"`
}

// Segment represents a saved reusable filter segment for a website.
type Segment struct {
	ID         uuid.UUID         `json:"id"`
	WebsiteID  uuid.UUID         `json:"websiteId"`
	Type       string            `json:"type"`
	Name       string            `json:"name"`
	Parameters SegmentParameters `json:"parameters"`
	CreatedAt  time.Time         `json:"createdAt"`
	UpdatedAt  time.Time         `json:"updatedAt"`
}

// CohortAction identifies the qualifying path or event action for a cohort.
type CohortAction struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// CohortDefinition holds the JSONB behavioral definition for a saved cohort.
type CohortDefinition struct {
	Filters   []FilterRule `json:"filters"`
	Match     string       `json:"match,omitempty"`
	DateRange string       `json:"dateRange"`
	Action    CohortAction `json:"action"`
}

// Cohort represents a saved visitor cohort for a website.
type Cohort struct {
	ID         uuid.UUID        `json:"id"`
	WebsiteID  uuid.UUID        `json:"websiteId"`
	Type       string           `json:"type"`
	Name       string           `json:"name"`
	Definition CohortDefinition `json:"definition"`
	CreatedAt  time.Time        `json:"createdAt"`
	UpdatedAt  time.Time        `json:"updatedAt"`
}

// Annotation marks a notable website event on analytics timelines.
type Annotation struct {
	ID          uuid.UUID  `json:"id"`
	WebsiteID   uuid.UUID  `json:"websiteId"`
	UserID      *uuid.UUID `json:"userId,omitempty"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	EventDate   time.Time  `json:"eventDate"`
	AllDay      bool       `json:"allDay"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

// StatsSummary aggregates top-line traffic metrics over a time window.
type StatsSummary struct {
	Pageviews int64 `json:"pageviews"`
	Visitors  int64 `json:"visitors"`
	Visits    int64 `json:"visits"`
	Bounces   int64 `json:"bounces"`
	TotalTime int64 `json:"totaltime"`
}

// StatsWithComparison pairs current-period summary stats with a comparison period.
type StatsWithComparison struct {
	StatsSummary
	Comparison StatsSummary `json:"comparison"`
}

// SeriesPoint is a single bucketed time-series datapoint.
type SeriesPoint struct {
	X string `json:"x"`
	Y int64  `json:"y"`
}

// PageviewsSeries holds pageview and visitor series with optional comparison data.
type PageviewsSeries struct {
	Pageviews []SeriesPoint    `json:"pageviews"`
	Sessions  []SeriesPoint    `json:"sessions"`
	StartDate time.Time        `json:"startDate"`
	EndDate   time.Time        `json:"endDate"`
	Compare   *PageviewsSeries `json:"compare,omitempty"`
}

// MetricRow represents a single breakdown metric row (with optional Country for city/region).
type MetricRow struct {
	X       string `json:"x"`
	Y       int64  `json:"y"`
	Country string `json:"country,omitempty"`
}

// ExpandedMetricRow represents a full engagement breakdown row for a dimension value.
type ExpandedMetricRow struct {
	Name      string `json:"name"`
	Country   string `json:"country,omitempty"`
	Pageviews int64  `json:"pageviews"`
	Visitors  int64  `json:"visitors"`
	Visits    int64  `json:"visits"`
	Bounces   int64  `json:"bounces"`
	TotalTime int64  `json:"totaltime"`
}

// ValueRow represents an autocomplete value and occurrence count for a filter field.
type ValueRow struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

// DateRange represents the earliest and latest recorded event timestamps for a website.
type DateRange struct {
	StartDate *time.Time `json:"startDate"`
	EndDate   *time.Time `json:"endDate"`
}

// RealtimeEvent represents a session, pageview, or custom event in the live activity feed.
type RealtimeEvent struct {
	Type           string    `json:"__type"`
	SessionID      uuid.UUID `json:"sessionId"`
	EventName      string    `json:"eventName"`
	CreatedAt      time.Time `json:"createdAt"`
	Browser        string    `json:"browser"`
	OS             string    `json:"os"`
	Device         string    `json:"device"`
	Country        string    `json:"country"`
	URLPath        string    `json:"urlPath"`
	ReferrerDomain string    `json:"referrerDomain"`
	Hostname       string    `json:"hostname"`
}

// RealtimeTotals summarizes live totals over the realtime window.
type RealtimeTotals struct {
	Views     int64 `json:"views"`
	Visitors  int64 `json:"visitors"`
	Events    int64 `json:"events"`
	Countries int64 `json:"countries"`
}

// RealtimeSeries holds minute-level live view and visitor series.
type RealtimeSeries struct {
	Views    []SeriesPoint `json:"views"`
	Visitors []SeriesPoint `json:"visitors"`
}

// RealtimeData is the complete payload returned by realtime analytics queries.
type RealtimeData struct {
	Countries map[string]int64 `json:"countries"`
	URLs      map[string]int64 `json:"urls"`
	Referrers map[string]int64 `json:"referrers"`
	Events    []RealtimeEvent  `json:"events"`
	Series    RealtimeSeries   `json:"series"`
	Totals    RealtimeTotals   `json:"totals"`
	Timestamp int64            `json:"timestamp"`
}
