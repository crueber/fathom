package store

import (
	"context"
	"slices"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

// FunnelBreakdownFields lists the session dimensions supported by funnel and goal breakdowns.
var FunnelBreakdownFields = []string{"device", "browser", "os", "country"}

var breakdownFieldSet = map[string]bool{
	"path":        true,
	"referrer":    true,
	"title":       true,
	"query":       true,
	"os":          true,
	"browser":     true,
	"device":      true,
	"country":     true,
	"region":      true,
	"city":        true,
	"tag":         true,
	"hostname":    true,
	"distinctId":  true,
	"language":    true,
	"event":       true,
	"utmSource":   true,
	"utmMedium":   true,
	"utmCampaign": true,
	"utmContent":  true,
	"utmTerm":     true,
}

var utmTypeSet = map[string]bool{
	"utm_source":   true,
	"utm_medium":   true,
	"utm_campaign": true,
	"utm_term":     true,
	"utm_content":  true,
}

var revenueMetricTypeSet = map[string]bool{
	"country":  true,
	"region":   true,
	"referrer": true,
	"channel":  true,
}

var performanceMetricSet = map[string]bool{
	"lcp":  true,
	"inp":  true,
	"cls":  true,
	"fcp":  true,
	"ttfb": true,
}

var performanceMetricTypeSet = map[string]bool{
	"path":    true,
	"title":   true,
	"device":  true,
	"browser": true,
}

// IsValidFunnelBreakdownField reports whether field is a supported funnel/goal breakdown field.
func IsValidFunnelBreakdownField(field string) bool {
	return slices.Contains(FunnelBreakdownFields, field)
}

// IsValidBreakdownField reports whether field is in the 20-field Breakdown allowlist.
func IsValidBreakdownField(field string) bool {
	return breakdownFieldSet[field]
}

// IsValidUTMType reports whether utmType is one of the 5 supported UTM parameter columns.
func IsValidUTMType(utmType string) bool {
	return utmTypeSet[utmType]
}

// IsValidRevenueMetricType reports whether metricType is one of country, region, referrer, or channel.
func IsValidRevenueMetricType(metricType string) bool {
	return revenueMetricTypeSet[metricType]
}

// IsValidPerformanceMetric reports whether metric is one of lcp, inp, cls, fcp, or ttfb.
func IsValidPerformanceMetric(metric string) bool {
	return performanceMetricSet[metric]
}

// IsValidPerformanceMetricType reports whether metricType is one of path, title, device, or browser.
func IsValidPerformanceMetricType(metricType string) bool {
	return performanceMetricTypeSet[metricType]
}

// ReportStore defines Phase 5 product report CRUD and analytics operations:
// Funnels, Goals, Journeys, Retention, Breakdown, Attribution, UTM, Revenue, and Web Performance.
type ReportStore interface {
	// Funnels CRUD + Analytics
	ListFunnels(ctx context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Funnel, int, error)
	GetFunnel(ctx context.Context, websiteID, funnelID uuid.UUID) (domain.Funnel, error)
	CreateFunnel(ctx context.Context, funnel domain.Funnel) (domain.Funnel, error)
	UpdateFunnel(ctx context.Context, funnel domain.Funnel) (domain.Funnel, error)
	DeleteFunnel(ctx context.Context, websiteID, funnelID uuid.UUID) error
	GetFunnelStats(ctx context.Context, params domain.FunnelParameters, filter AnalyticsFilter) ([]domain.FunnelStepResult, error)
	GetFunnelChart(ctx context.Context, params domain.FunnelParameters, filter AnalyticsFilter) ([]domain.FunnelChartPoint, error)
	GetFunnelBreakdown(ctx context.Context, params domain.FunnelParameters, field string, filter AnalyticsFilter) ([]domain.FunnelBreakdownRow, error)
	GetFunnelTimes(ctx context.Context, params domain.FunnelParameters, filter AnalyticsFilter) (domain.FunnelTimesResult, error)

	// Goals CRUD + Analytics
	ListGoals(ctx context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Goal, int, error)
	GetGoal(ctx context.Context, websiteID, goalID uuid.UUID) (domain.Goal, error)
	CreateGoal(ctx context.Context, goal domain.Goal) (domain.Goal, error)
	UpdateGoal(ctx context.Context, goal domain.Goal) (domain.Goal, error)
	DeleteGoal(ctx context.Context, websiteID, goalID uuid.UUID) error
	GetGoalStats(ctx context.Context, params domain.GoalParameters, filter AnalyticsFilter) (domain.GoalStats, error)
	GetGoalSummary(ctx context.Context, params domain.GoalParameters, filter AnalyticsFilter) (domain.GoalSummary, error)
	GetGoalChart(ctx context.Context, params domain.GoalParameters, filter AnalyticsFilter) ([]domain.GoalChartPoint, error)
	GetGoalBreakdown(ctx context.Context, params domain.GoalParameters, field string, filter AnalyticsFilter) ([]domain.GoalBreakdownRow, error)

	// Journeys, Retention, Breakdown, Attribution, UTM
	GetJourney(ctx context.Context, steps int, startStep, endStep string, filter AnalyticsFilter) ([]domain.JourneyStepSequence, error)
	GetRetention(ctx context.Context, filter AnalyticsFilter) ([]domain.RetentionRow, error)
	GetBreakdown(ctx context.Context, fields []string, filter AnalyticsFilter) ([]domain.BreakdownRow, error)
	GetAttribution(ctx context.Context, model, stepType, stepValue string, filter AnalyticsFilter) (domain.AttributionResult, error)
	GetUTMMetrics(ctx context.Context, utmType string, filter AnalyticsFilter) ([]domain.UTMMetric, error)

	// Revenue
	GetRevenueStats(ctx context.Context, currency string, filter AnalyticsFilter) (domain.RevenueStats, error)
	GetRevenueChart(ctx context.Context, currency string, filter AnalyticsFilter) ([]domain.RevenueChartPoint, error)
	GetRevenueMetrics(ctx context.Context, currency, metricType string, filter AnalyticsFilter) ([]domain.RevenueMetricRow, error)
	ListRevenueSessions(ctx context.Context, currency string, filter AnalyticsFilter, page, pageSize, maxResults int) ([]domain.WebsiteSessionRow, int, bool, error)

	// Web Performance (Core Web Vitals)
	GetPerformanceStats(ctx context.Context, metric string, filter AnalyticsFilter) (domain.PerformanceStats, error)
	GetPerformanceChart(ctx context.Context, metric string, filter AnalyticsFilter) ([]domain.PerformanceChartPoint, error)
	GetPerformanceMetrics(ctx context.Context, metric, metricType string, filter AnalyticsFilter) ([]domain.PerformanceMetricRow, error)
}
