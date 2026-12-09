package domain

import (
	"time"

	"github.com/google/uuid"
)

// WebsiteEventRow represents a single event or pageview row returned by ListWebsiteEvents.
type WebsiteEventRow struct {
	ID             uuid.UUID `json:"id"`
	WebsiteID      uuid.UUID `json:"websiteId"`
	SessionID      uuid.UUID `json:"sessionId"`
	VisitID        uuid.UUID `json:"visitId"`
	CreatedAt      time.Time `json:"createdAt"`
	Hostname       string    `json:"hostname"`
	URLPath        string    `json:"urlPath"`
	URLQuery       string    `json:"urlQuery"`
	ReferrerPath   string    `json:"referrerPath"`
	ReferrerQuery  string    `json:"referrerQuery"`
	ReferrerDomain string    `json:"referrerDomain"`
	Country        string    `json:"country"`
	City           string    `json:"city"`
	Device         string    `json:"device"`
	OS             string    `json:"os"`
	Browser        string    `json:"browser"`
	PageTitle      string    `json:"pageTitle"`
	EventName      string    `json:"eventName"`
	EventType      int16     `json:"eventType"`
	HasData        bool      `json:"hasData"`
}

// EventSeriesPoint is a single custom-event time-series point grouped by event name and bucket.
type EventSeriesPoint struct {
	X string `json:"x"`
	T string `json:"t"`
	Y int64  `json:"y"`
}

// EventStatsSummary aggregates custom-event counts over a time window.
type EventStatsSummary struct {
	Events       int64 `json:"events"`
	Visitors     int64 `json:"visitors"`
	Visits       int64 `json:"visits"`
	UniqueEvents int64 `json:"uniqueEvents"`
}

// EventStatsWithComparison pairs current-period event stats with a comparison period.
type EventStatsWithComparison struct {
	EventStatsSummary
	Comparison EventStatsSummary `json:"comparison"`
}

// EventDataItem represents a single typed property attached to an event.
type EventDataItem struct {
	WebsiteID   uuid.UUID  `json:"websiteId"`
	EventID     uuid.UUID  `json:"eventId"`
	EventName   string     `json:"eventName"`
	DataKey     string     `json:"dataKey"`
	StringValue *string    `json:"stringValue"`
	NumberValue *float64   `json:"numberValue"`
	DateValue   *time.Time `json:"dateValue"`
	DataType    int16      `json:"dataType"`
	CreatedAt   time.Time  `json:"createdAt"`
}

// EventDataGroup groups all event_data properties belonging to a single event.
type EventDataGroup struct {
	WebsiteID       uuid.UUID       `json:"websiteId"`
	EventID         uuid.UUID       `json:"eventId"`
	EventName       string          `json:"eventName"`
	EventProperties []EventDataItem `json:"eventProperties"`
}

// EventDataEventRow summarizes an event property (and optional value) with its occurrence count.
type EventDataEventRow struct {
	EventName     string  `json:"eventName"`
	PropertyName  string  `json:"propertyName"`
	DataType      int16   `json:"dataType"`
	PropertyValue *string `json:"propertyValue,omitempty"`
	Total         int64   `json:"total"`
}

// EventDataFieldRow summarizes a property key and data type across events or sessions.
type EventDataFieldRow struct {
	PropertyName string `json:"propertyName"`
	DataType     int16  `json:"dataType"`
	Total        int64  `json:"total"`
}

// EventDataStats summarizes total events with properties, distinct property keys, and records.
type EventDataStats struct {
	Events     int64 `json:"events"`
	Properties int64 `json:"properties"`
	Records    int64 `json:"records"`
}

// EventDataValueRow represents a property value count along with the pre-limit grand total.
type EventDataValueRow struct {
	Value      string `json:"value"`
	Total      int64  `json:"total"`
	GrandTotal int64  `json:"grandTotal"`
}

// DataPivotRow represents a pivoted row of aligned property keys and values for an event or session.
type DataPivotRow struct {
	EventID        uuid.UUID `json:"eventId"`
	SessionID      uuid.UUID `json:"sessionId"`
	EventName      string    `json:"eventName,omitempty"`
	URLPath        string    `json:"urlPath,omitempty"`
	DistinctID     string    `json:"distinctId,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	PropertyKeys   []string  `json:"propertyKeys"`
	PropertyValues []string  `json:"propertyValues"`
}

// PivotSeriesPoint represents a time-series point for event-data or session-data pivot charts.
type PivotSeriesPoint struct {
	X string  `json:"x,omitempty"`
	T string  `json:"t"`
	Y float64 `json:"y"`
}

// NumericStats summarizes aggregate statistics for a numeric event or session property.
type NumericStats struct {
	Total   float64 `json:"total"`
	Average float64 `json:"average"`
	Median  float64 `json:"median"`
	Max     float64 `json:"max"`
	Min     float64 `json:"min"`
}

// WebsiteSessionRow represents a session summary row returned by ListWebsiteSessions.
type WebsiteSessionRow struct {
	ID        uuid.UUID `json:"id"`
	WebsiteID uuid.UUID `json:"websiteId"`
	Hostname  string    `json:"hostname"`
	Browser   string    `json:"browser"`
	OS        string    `json:"os"`
	Device    string    `json:"device"`
	Screen    string    `json:"screen"`
	Language  string    `json:"language"`
	Country   string    `json:"country"`
	Region    string    `json:"region"`
	City      string    `json:"city"`
	FirstAt   time.Time `json:"firstAt"`
	LastAt    time.Time `json:"lastAt"`
	CreatedAt time.Time `json:"createdAt"`
	Visits    int64     `json:"visits"`
	Views     int64     `json:"views"`
	Events    int64     `json:"events"`
}

// SessionStats aggregates session-level traffic metrics over a time window.
type SessionStats struct {
	Pageviews int64 `json:"pageviews"`
	Visitors  int64 `json:"visitors"`
	Visits    int64 `json:"visits"`
	Countries int64 `json:"countries"`
	Events    int64 `json:"events"`
}

// WebsiteSessionDetail holds detailed metadata, stitching info, and engagement totals for a session.
type WebsiteSessionDetail struct {
	ID                   uuid.UUID `json:"id"`
	WebsiteID            uuid.UUID `json:"websiteId"`
	DistinctID           string    `json:"distinctId,omitempty"`
	DistinctIDs          []string  `json:"distinctIds"`
	StitchedSessionCount int       `json:"stitchedSessionCount"`
	CanDelete            bool      `json:"canDelete"`
	Hostname             string    `json:"hostname,omitempty"`
	Browser              string    `json:"browser"`
	OS                   string    `json:"os"`
	Device               string    `json:"device"`
	Screen               string    `json:"screen"`
	Language             string    `json:"language"`
	Country              string    `json:"country"`
	Region               string    `json:"region"`
	City                 string    `json:"city"`
	ReferrerDomain       string    `json:"referrerDomain"`
	FirstAt              time.Time `json:"firstAt"`
	LastAt               time.Time `json:"lastAt"`
	Visits               int64     `json:"visits"`
	Views                int64     `json:"views"`
	Events               int64     `json:"events"`
	TotalTime            int64     `json:"totaltime"`
}

// SessionActivityRow represents a single event or pageview in a session's activity timeline.
type SessionActivityRow struct {
	CreatedAt      time.Time `json:"createdAt"`
	URLPath        string    `json:"urlPath"`
	URLQuery       string    `json:"urlQuery"`
	ReferrerDomain string    `json:"referrerDomain"`
	EventName      string    `json:"eventName"`
	Hostname       string    `json:"hostname"`
	EventID        uuid.UUID `json:"eventId"`
	VisitID        uuid.UUID `json:"visitId"`
	EventType      int16     `json:"eventType"`
	HasData        bool      `json:"hasData"`
}

// SessionDataPropertyRow represents a single typed property stored on a session.
type SessionDataPropertyRow struct {
	WebsiteID   uuid.UUID  `json:"websiteId"`
	SessionID   uuid.UUID  `json:"sessionId"`
	DataKey     string     `json:"dataKey"`
	DataType    int16      `json:"dataType"`
	StringValue *string    `json:"stringValue"`
	NumberValue *float64   `json:"numberValue"`
	DateValue   *time.Time `json:"dateValue"`
	CreatedAt   time.Time  `json:"createdAt"`
}

// SessionDataValueRow represents a session property value and its occurrence count.
type SessionDataValueRow struct {
	Value string `json:"value"`
	Total int64  `json:"total"`
}

// SessionDataActivityStatsRow summarizes activity totals grouped by a string session property value.
type SessionDataActivityStatsRow struct {
	Label    string `json:"label"`
	Activity int64  `json:"activity"`
	Sessions int64  `json:"sessions"`
	Visits   int64  `json:"visits"`
	Views    int64  `json:"views"`
	Events   int64  `json:"events"`
}

// LinkedSession represents a session linked to a distinct_id via session_links.
type LinkedSession struct {
	SessionID uuid.UUID `json:"sessionId"`
	CreatedAt time.Time `json:"createdAt"`
}
