// Package store defines Fathom's canonical storage interfaces, keeping HTTP/UI/service layers
// decoupled from PostgreSQL (v1) and future optional ClickHouse / Kafka drivers.
package store

import (
	"context"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

// MetadataStore is the canonical PostgreSQL OLTP contract for OIDC users, sessions,
// API keys, teams, RBAC, websites, and saved configuration objects.
type MetadataStore interface {
	Ping(ctx context.Context) error

	// App settings (used for /admin/sso configuration and global metadata)
	GetAppSetting(ctx context.Context, key string) (string, bool, error)
	SetAppSetting(ctx context.Context, key, value string) error
	SetAppSettings(ctx context.Context, settings map[string]string) error
	GetAppSettingsByPrefix(ctx context.Context, prefix string) (map[string]string, error)

	// Users (100% OIDC provisioned)
	CountUsers(ctx context.Context) (int64, error)
	CreateUser(ctx context.Context, user domain.User) error
	GetUserByID(ctx context.Context, id uuid.UUID) (domain.User, error)
	GetUserByOIDC(ctx context.Context, issuer, subject string) (domain.User, error)
	GetUserByUsername(ctx context.Context, username string) (domain.User, error)
	ListUsers(ctx context.Context) ([]domain.User, error)
	SearchUsersForTeam(ctx context.Context, teamID uuid.UUID, query string, limit int) ([]domain.User, error)
	UpdateUserLogin(ctx context.Context, user domain.User) error
	UpdateUserProfile(ctx context.Context, id uuid.UUID, displayName, locale, theme string, updatedAt time.Time) error
	UpdateUserActive(ctx context.Context, id uuid.UUID, active bool, updatedAt time.Time) error
	DeleteUser(ctx context.Context, id uuid.UUID) error

	// Sessions
	CreateSession(ctx context.Context, sess domain.Session) error
	GetSessionByTokenHash(ctx context.Context, tokenHash string) (domain.Session, error)
	TouchSession(ctx context.Context, id uuid.UUID, lastSeen time.Time) error
	DeleteSession(ctx context.Context, id uuid.UUID) error
	DeleteUserSessions(ctx context.Context, userID uuid.UUID) error

	// API Keys
	CreateAPIKey(ctx context.Context, key domain.APIKey) error
	GetAPIKeyByHash(ctx context.Context, keyHash string) (domain.APIKey, error)
	ListAPIKeysByUser(ctx context.Context, userID uuid.UUID) ([]domain.APIKey, error)
	TouchAPIKey(ctx context.Context, id uuid.UUID, usedAt time.Time) error
	DeleteAPIKey(ctx context.Context, id, userID uuid.UUID) error

	// Teams, Members & OIDC Group Team Sync
	CreateTeam(ctx context.Context, team domain.Team, ownerID, memberID uuid.UUID, memberSource string, now time.Time) error
	EnsureOIDCTeam(ctx context.Context, team domain.Team) (domain.Team, error)
	GetTeamByID(ctx context.Context, id uuid.UUID) (domain.Team, error)
	GetTeamByAccessCode(ctx context.Context, accessCode string) (domain.Team, error)
	GetTeamByOIDCGroup(ctx context.Context, oidcGroup string) (domain.Team, error)
	ListAllTeams(ctx context.Context) ([]domain.TeamWithRole, error)
	ListTeamsByUser(ctx context.Context, userID uuid.UUID) ([]domain.TeamWithRole, error)
	UpdateTeam(ctx context.Context, id uuid.UUID, name, accessCode string, updatedAt time.Time) error
	DeleteTeam(ctx context.Context, id uuid.UUID) error
	GetTeamMember(ctx context.Context, teamID, userID uuid.UUID) (domain.TeamMember, error)
	ListTeamMembers(ctx context.Context, teamID uuid.UUID) ([]domain.TeamMember, error)
	CreateTeamMember(ctx context.Context, member domain.TeamMember) error
	UpsertTeamMember(ctx context.Context, member domain.TeamMember) error
	UpdateTeamMemberRole(ctx context.Context, teamID, userID uuid.UUID, role domain.TeamRole, updatedAt time.Time) error
	DeleteTeamMember(ctx context.Context, teamID, userID uuid.UUID) error
	SyncUserOIDCTeams(ctx context.Context, userID uuid.UUID, desiredTeamIDs []uuid.UUID, now time.Time) error

	// Websites & Pins
	CreateWebsite(ctx context.Context, website domain.Website) error
	GetWebsiteByID(ctx context.Context, id uuid.UUID) (domain.Website, error)
	ListAllWebsites(ctx context.Context) ([]domain.Website, error)
	ListAccessibleWebsites(ctx context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessibleWebsite, error)
	ListWebsitesByTeam(ctx context.Context, teamID uuid.UUID) ([]domain.Website, error)
	UpdateWebsite(ctx context.Context, id uuid.UUID, name, domainName string, updatedAt time.Time) error
	ResetWebsite(ctx context.Context, id uuid.UUID, resetAt time.Time) error
	TransferWebsite(ctx context.Context, id uuid.UUID, newUserID, newTeamID *uuid.UUID, updatedAt time.Time) error
	DeleteWebsite(ctx context.Context, id uuid.UUID) error
	SetWebsitePinned(ctx context.Context, userID, websiteID uuid.UUID, pinned bool, now time.Time) error

	// Segments, Cohorts & Annotations
	ListSegments(ctx context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Segment, int, error)
	GetSegment(ctx context.Context, websiteID, segmentID uuid.UUID) (domain.Segment, error)
	CreateSegment(ctx context.Context, seg domain.Segment) (domain.Segment, error)
	UpdateSegment(ctx context.Context, seg domain.Segment) (domain.Segment, error)
	DeleteSegment(ctx context.Context, websiteID, segmentID uuid.UUID) error
	ListCohorts(ctx context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Cohort, int, error)
	GetCohort(ctx context.Context, websiteID, cohortID uuid.UUID) (domain.Cohort, error)
	CreateCohort(ctx context.Context, coh domain.Cohort) (domain.Cohort, error)
	UpdateCohort(ctx context.Context, coh domain.Cohort) (domain.Cohort, error)
	DeleteCohort(ctx context.Context, websiteID, cohortID uuid.UUID) error
	ListAnnotations(ctx context.Context, websiteID uuid.UUID, startAt, endAt *time.Time, search string, limit, offset int) ([]domain.Annotation, int, error)
	GetAnnotation(ctx context.Context, websiteID, annotationID uuid.UUID) (domain.Annotation, error)
	CreateAnnotation(ctx context.Context, ann domain.Annotation) (domain.Annotation, error)
	UpdateAnnotation(ctx context.Context, ann domain.Annotation) (domain.Annotation, error)
	DeleteAnnotation(ctx context.Context, websiteID, annotationID uuid.UUID) error
}

// Dynamic property data types persisted in event_data and session_data.
const (
	DataTypeString  int16 = 1
	DataTypeNumber  int16 = 2
	DataTypeBoolean int16 = 3
	DataTypeDate    int16 = 4
	DataTypeArray   int16 = 5
)

// DataProperty represents a typed key/value property attached to an event or identified session.
type DataProperty struct {
	Key         string
	StringValue *string
	NumberValue *float64
	DateValue   *time.Time
	DataType    int16 // 1=string, 2=number, 3=boolean, 4=date, 5=array
}

// RevenueRecord represents an extracted revenue metric attached to an event.
type RevenueRecord struct {
	EventName string
	Currency  string
	Amount    float64
}

// EventEnvelope is the canonical denormalized ingestion payload shared across
// PostgreSQL v1 and future ClickHouse / Kafka drivers.
type EventEnvelope struct {
	EventID        uuid.UUID
	WebsiteID      uuid.UUID
	SessionID      uuid.UUID
	VisitID        uuid.UUID
	EventType      int16
	EventName      string
	URLPath        string
	URLQuery       string
	UTMSource      string
	UTMMedium      string
	UTMCampaign    string
	UTMContent     string
	UTMTerm        string
	ReferrerPath   string
	ReferrerQuery  string
	ReferrerDomain string
	PageTitle      string
	GCLID          string
	FBCLID         string
	MSCLKID        string
	TTCLID         string
	LIFatID        string
	TWCLID         string
	Tag            string
	Hostname       string
	LCP            *float64
	INP            *float64
	CLS            *float64
	FCP            *float64
	TTFB           *float64
	Browser        string
	OS             string
	Device         string
	Screen         string
	Language       string
	Country        string
	Region         string
	City           string
	DistinctID     string
	Properties     []DataProperty
	Revenue        *RevenueRecord
	CreatedAt      time.Time
}

// IdentifyEnvelope carries session identification traits and optional properties.
type IdentifyEnvelope struct {
	WebsiteID  uuid.UUID
	SessionID  uuid.UUID
	DistinctID string
	Browser    string
	OS         string
	Device     string
	Screen     string
	Language   string
	Country    string
	Region     string
	City       string
	Properties []DataProperty
	CreatedAt  time.Time
}

// ClaimSessionRequest atomically links an anonymous session_id to a distinct_id if unclaimed.
type ClaimSessionRequest struct {
	WebsiteID  uuid.UUID
	SessionID  uuid.UUID
	DistinctID string
	CreatedAt  time.Time
}

// EventIngestor defines the write seam implemented by Postgres (Phase 2) and optionally ClickHouse/Kafka later.
type EventIngestor interface {
	IngestEvents(ctx context.Context, batch []EventEnvelope) error
	IngestIdentify(ctx context.Context, batch []IdentifyEnvelope) error
	ClaimAnonymousSession(ctx context.Context, req ClaimSessionRequest) (bool, error)
	ResetWebsiteData(ctx context.Context, websiteID uuid.UUID, resetAt time.Time) error
}

// AnalyticsFilter is the backend-agnostic filter AST for analytics queries (Phase 3+).
type AnalyticsFilter struct {
	WebsiteID       uuid.UUID
	StartAt         time.Time
	EndAt           time.Time
	Timezone        string
	Unit            string
	Compare         string
	ExcludeBounce   bool
	Match           string
	Predicates      []FilterPredicate
	PropertyFilters []PropertyFilterPredicate
	SegmentID       *uuid.UUID
	CohortID        *uuid.UUID
	CohortFilter    *ResolvedCohortFilter
	Search          string
	Limit           int
	Offset          int
}

// AnalyticsStore defines the read seam implemented by Postgres (Phase 3+) and optionally ClickHouse later.
type AnalyticsStore interface {
	ResetWebsiteData(ctx context.Context, websiteID uuid.UUID, resetAt time.Time) error
	GetWebsiteStats(ctx context.Context, filter AnalyticsFilter) (domain.StatsSummary, error)
	GetPageviewsSeries(ctx context.Context, filter AnalyticsFilter) (domain.PageviewsSeries, error)
	GetMetrics(ctx context.Context, metricType string, filter AnalyticsFilter) ([]domain.MetricRow, error)
	GetExpandedMetrics(ctx context.Context, metricType string, filter AnalyticsFilter) ([]domain.ExpandedMetricRow, error)
	GetValues(ctx context.Context, field string, filter AnalyticsFilter) ([]domain.ValueRow, error)
	GetActiveVisitors(ctx context.Context, websiteID uuid.UUID, since time.Time) (int64, error)
	GetDateRange(ctx context.Context, websiteID uuid.UUID) (domain.DateRange, error)
	GetRealtimeActivity(ctx context.Context, filter AnalyticsFilter) (domain.RealtimeData, error)
}
