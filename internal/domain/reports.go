package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// MaxFunnelWindowMinutes is the maximum allowed conversion window for a funnel (1 year in minutes).
const MaxFunnelWindowMinutes = 525600

// FunnelStepFilter filters dynamic event_data properties on an event-based funnel step.
type FunnelStepFilter struct {
	Property string `json:"property"`
	Operator string `json:"operator"` // eq | neq | c | dnc
	Value    string `json:"value"`
}

// FunnelStep defines a single step (path or custom event) in a conversion funnel.
type FunnelStep struct {
	Type    string             `json:"type"` // path | event
	Value   string             `json:"value"`
	Filters []FunnelStepFilter `json:"filters,omitempty"`
}

// FunnelParameters holds the persisted step sequence, conversion window, and strict-mode settings.
type FunnelParameters struct {
	Window int          `json:"window"` // window in minutes (> 0)
	Strict bool         `json:"strict"`
	Steps  []FunnelStep `json:"steps"`
}

// Funnel represents a saved multi-step conversion funnel report for a website.
type Funnel struct {
	ID          uuid.UUID        `json:"id"`
	WebsiteID   uuid.UUID        `json:"websiteId"`
	UserID      uuid.UUID        `json:"userId"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Parameters  FunnelParameters `json:"parameters"`
	CreatedAt   time.Time        `json:"createdAt"`
	UpdatedAt   time.Time        `json:"updatedAt"`
}

// FunnelStepResult reports visitor counts, dropoff, and remaining share for one funnel step.
type FunnelStepResult struct {
	Type      string             `json:"type"`
	Value     string             `json:"value"`
	Filters   []FunnelStepFilter `json:"filters,omitempty"`
	Visitors  int64              `json:"visitors"`
	Previous  int64              `json:"previous"`
	Dropped   int64              `json:"dropped"`
	Dropoff   *float64           `json:"dropoff"`
	Remaining float64            `json:"remaining"`
}

// FunnelChartPoint represents a single time-bucketed entered vs converted visitor count for a funnel.
type FunnelChartPoint struct {
	T         string `json:"t"`
	Entered   int64  `json:"entered"`
	Converted int64  `json:"converted"`
}

// FunnelTimesResult reports median completion times (in seconds) overall and per transition.
type FunnelTimesResult struct {
	Total *int64   `json:"total"`
	Steps []*int64 `json:"steps"`
}

// FunnelBreakdownRow reports visitor counts across all funnel steps for a breakdown dimension value.
type FunnelBreakdownRow struct {
	Name     string  `json:"name"`
	Visitors []int64 `json:"visitors"`
}

// GoalParameters holds the target path or event definition for a conversion goal.
type GoalParameters struct {
	Type  string `json:"type"` // path | event
	Value string `json:"value"`
}

// ValidateFunnelParameters validates and normalizes funnel parameters (window, step count, types, values, and step filters).
func ValidateFunnelParameters(params FunnelParameters) (FunnelParameters, error) {
	if params.Window <= 0 || params.Window > MaxFunnelWindowMinutes {
		return FunnelParameters{}, fmt.Errorf("%w: funnel window must be between 1 and %d minutes", ErrValidation, MaxFunnelWindowMinutes)
	}
	if len(params.Steps) < 2 || len(params.Steps) > 8 {
		return FunnelParameters{}, fmt.Errorf("%w: funnel must define between 2 and 8 steps", ErrValidation)
	}
	cleanSteps := make([]FunnelStep, len(params.Steps))
	for i, step := range params.Steps {
		if step.Type != "path" && step.Type != "event" {
			return FunnelParameters{}, fmt.Errorf("%w: funnel step %d has unsupported type %q", ErrValidation, i+1, step.Type)
		}
		val := strings.TrimSpace(step.Value)
		if val == "" {
			return FunnelParameters{}, fmt.Errorf("%w: funnel step %d value is required", ErrValidation, i+1)
		}
		cleanFilters := make([]FunnelStepFilter, 0, len(step.Filters))
		for j, f := range step.Filters {
			prop := strings.TrimSpace(f.Property)
			if prop == "" {
				return FunnelParameters{}, fmt.Errorf("%w: funnel step %d filter %d property is required", ErrValidation, i+1, j+1)
			}
			op := f.Operator
			if op == "" {
				op = "eq"
			}
			switch op {
			case "eq", "neq", "c", "dnc":
			default:
				return FunnelParameters{}, fmt.Errorf("%w: funnel step %d filter %d has unsupported operator %q", ErrValidation, i+1, j+1, op)
			}
			cleanFilters = append(cleanFilters, FunnelStepFilter{
				Property: prop,
				Operator: op,
				Value:    f.Value,
			})
		}
		cleanSteps[i] = FunnelStep{
			Type:    step.Type,
			Value:   val,
			Filters: cleanFilters,
		}
	}
	return FunnelParameters{
		Window: params.Window,
		Strict: params.Strict,
		Steps:  cleanSteps,
	}, nil
}

// ValidateGoalParameters validates and normalizes conversion goal parameters.
func ValidateGoalParameters(params GoalParameters) (GoalParameters, error) {
	if params.Type != "path" && params.Type != "event" {
		return GoalParameters{}, fmt.Errorf("%w: goal type must be path or event", ErrValidation)
	}
	val := strings.TrimSpace(params.Value)
	if val == "" {
		return GoalParameters{}, fmt.Errorf("%w: goal value is required", ErrValidation)
	}
	return GoalParameters{
		Type:  params.Type,
		Value: val,
	}, nil
}

// Goal represents a saved single-action conversion goal for a website.
type Goal struct {
	ID          uuid.UUID      `json:"id"`
	WebsiteID   uuid.UUID      `json:"websiteId"`
	UserID      uuid.UUID      `json:"userId"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  GoalParameters `json:"parameters"`
	CreatedAt   time.Time      `json:"createdAt"`
	UpdatedAt   time.Time      `json:"updatedAt"`
}

// GoalStats reports unique converted visitors (Num) against total unique visitors (Total).
type GoalStats struct {
	Num   int64 `json:"num"`
	Total int64 `json:"total"`
}

// GoalSummary reports total goal completions and median seconds from session start to goal completion.
type GoalSummary struct {
	Completions int64  `json:"completions"`
	Median      *int64 `json:"median"`
}

// GoalChartPoint represents a single time-bucketed entered vs converted visitor count for a goal.
type GoalChartPoint struct {
	T         string `json:"t"`
	Entered   int64  `json:"entered"`
	Converted int64  `json:"converted"`
}

// GoalBreakdownRow reports total and converted visitor counts for a breakdown dimension value.
type GoalBreakdownRow struct {
	Name      string `json:"name"`
	Visitors  int64  `json:"visitors"`
	Converted int64  `json:"converted"`
}

// JourneyStepSequence represents a collapsed path/event sequence across visits and its occurrence count.
type JourneyStepSequence struct {
	Items []string `json:"items"`
	Count int64    `json:"count"`
}

// RetentionRow represents one cohort-day cell in a daily retention matrix.
type RetentionRow struct {
	Date           string  `json:"date"`
	Day            int     `json:"day"`
	Visitors       int64   `json:"visitors"`
	ReturnVisitors int64   `json:"returnVisitors"`
	Percentage     float64 `json:"percentage"`
}

// BreakdownRow holds multi-dimensional breakdown engagement metrics and selected dimension values.
// MarshalJSON flattens Fields alongside views, visitors, visits, bounces, and totaltime to match Umami.
type BreakdownRow struct {
	Fields    map[string]string
	Views     int64
	Visitors  int64
	Visits    int64
	Bounces   int64
	TotalTime int64
}

// MarshalJSON serializes BreakdownRow with selected dimension keys flattened at the top level.
func (r BreakdownRow) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, len(r.Fields)+5)
	for k, v := range r.Fields {
		out[k] = v
	}
	out["views"] = r.Views
	out["visitors"] = r.Visitors
	out["visits"] = r.Visits
	out["bounces"] = r.Bounces
	out["totaltime"] = r.TotalTime
	return json.Marshal(out)
}

// UnmarshalJSON deserializes a flat BreakdownRow JSON object back into Fields and engagement metrics.
func (r *BreakdownRow) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	fields := make(map[string]string)
	var out BreakdownRow
	for k, v := range raw {
		switch k {
		case "views":
			if err := json.Unmarshal(v, &out.Views); err != nil {
				return fmt.Errorf("unmarshal breakdown views: %w", err)
			}
		case "visitors":
			if err := json.Unmarshal(v, &out.Visitors); err != nil {
				return fmt.Errorf("unmarshal breakdown visitors: %w", err)
			}
		case "visits":
			if err := json.Unmarshal(v, &out.Visits); err != nil {
				return fmt.Errorf("unmarshal breakdown visits: %w", err)
			}
		case "bounces":
			if err := json.Unmarshal(v, &out.Bounces); err != nil {
				return fmt.Errorf("unmarshal breakdown bounces: %w", err)
			}
		case "totaltime":
			if err := json.Unmarshal(v, &out.TotalTime); err != nil {
				return fmt.Errorf("unmarshal breakdown totaltime: %w", err)
			}
		default:
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return fmt.Errorf("unmarshal breakdown field %q: %w", k, err)
			}
			fields[k] = s
		}
	}
	out.Fields = fields
	*r = out
	return nil
}

// AttributionMetric represents a single attributed source/campaign/ad-platform conversion count.
type AttributionMetric struct {
	Name  string `json:"name"`
	Value int64  `json:"value"`
}

// AttributionTotal summarizes overall conversion volume matching the attribution target step.
type AttributionTotal struct {
	Pageviews int64 `json:"pageviews"`
	Visitors  int64 `json:"visitors"`
	Visits    int64 `json:"visits"`
}

// AttributionResult bundles first-click or last-click attribution breakdowns across all channels.
type AttributionResult struct {
	Referrer    []AttributionMetric `json:"referrer"`
	PaidAds     []AttributionMetric `json:"paidAds"`
	UTMSource   []AttributionMetric `json:"utm_source"`
	UTMMedium   []AttributionMetric `json:"utm_medium"`
	UTMCampaign []AttributionMetric `json:"utm_campaign"`
	UTMContent  []AttributionMetric `json:"utm_content"`
	UTMTerm     []AttributionMetric `json:"utm_term"`
	Total       AttributionTotal    `json:"total"`
}

// UTMMetric represents a single UTM parameter value and its pageview count.
type UTMMetric struct {
	UTM   string `json:"utm"`
	Views int64  `json:"views"`
}

// RevenueStats aggregates revenue performance over a time window for a currency.
type RevenueStats struct {
	Sum         float64 `json:"sum"`
	Average     float64 `json:"average"`
	ARPU        float64 `json:"arpu"`
	Count       int64   `json:"count"`
	UniqueCount int64   `json:"unique_count"`
}

// RevenueStatsWithComparison pairs current-period revenue stats with a comparison period.
type RevenueStatsWithComparison struct {
	RevenueStats
	Comparison RevenueStats `json:"comparison"`
}

// RevenueChartPoint represents one time-bucketed revenue datapoint grouped by event name.
type RevenueChartPoint struct {
	X     string  `json:"x"`
	T     string  `json:"t"`
	Count int64   `json:"count"`
	Y     float64 `json:"y"`
}

// RevenueMetricRow represents a revenue breakdown row by country, region, referrer, or channel.
type RevenueMetricRow struct {
	Name    string  `json:"name"`
	Country string  `json:"country,omitempty"`
	Value   float64 `json:"value"`
}

// VitalPercentiles holds p50, p75, and p95 percentiles for a single Core Web Vital metric.
type VitalPercentiles struct {
	P50 float64 `json:"p50"`
	P75 float64 `json:"p75"`
	P95 float64 `json:"p95"`
}

// PerformanceStats summarizes Core Web Vitals percentiles across LCP, INP, CLS, FCP, and TTFB.
type PerformanceStats struct {
	LCP   VitalPercentiles `json:"lcp"`
	INP   VitalPercentiles `json:"inp"`
	CLS   VitalPercentiles `json:"cls"`
	FCP   VitalPercentiles `json:"fcp"`
	TTFB  VitalPercentiles `json:"ttfb"`
	Count int64            `json:"count"`
}

// PerformanceChartPoint represents one time-bucketed percentile datapoint for a Web Vital metric.
type PerformanceChartPoint struct {
	T   string  `json:"t"`
	P50 float64 `json:"p50"`
	P75 float64 `json:"p75"`
	P95 float64 `json:"p95"`
}

// PerformanceMetricRow represents Web Vital percentiles grouped by path, title, device, or browser.
type PerformanceMetricRow struct {
	Name  string  `json:"name"`
	P50   float64 `json:"p50"`
	P75   float64 `json:"p75"`
	P95   float64 `json:"p95"`
	Count int64   `json:"count"`
}
