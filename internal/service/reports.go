package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func (s *Service) requireReportStore() error {
	if s.reports == nil {
		return errors.New("report store unavailable")
	}
	return nil
}

func (s *Service) prepareReportFilter(ctx context.Context, p domain.Principal, f store.AnalyticsFilter) (store.AnalyticsFilter, websiteAccess, error) {
	if err := s.requireReportStore(); err != nil {
		return store.AnalyticsFilter{}, websiteAccess{}, err
	}
	return s.prepareAnalyticsFilter(ctx, p, f)
}

func validateReportNameAndDescription(kind, name, description string) (string, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 200 {
		return "", "", fmt.Errorf("%w: %s name must be 1..200 characters", domain.ErrValidation, kind)
	}
	description = strings.TrimSpace(description)
	if utf8.RuneCountInString(description) > 500 {
		return "", "", fmt.Errorf("%w: %s description must be <= 500 characters", domain.ErrValidation, kind)
	}
	return name, description, nil
}

func validateFunnelInput(name, description string, params domain.FunnelParameters) (string, string, domain.FunnelParameters, error) {
	cleanName, cleanDesc, err := validateReportNameAndDescription("funnel", name, description)
	if err != nil {
		return "", "", domain.FunnelParameters{}, err
	}
	cleanParams, err := domain.ValidateFunnelParameters(params)
	if err != nil {
		return "", "", domain.FunnelParameters{}, err
	}
	return cleanName, cleanDesc, cleanParams, nil
}

func validateGoalInput(name, description string, params domain.GoalParameters) (string, string, domain.GoalParameters, error) {
	cleanName, cleanDesc, err := validateReportNameAndDescription("goal", name, description)
	if err != nil {
		return "", "", domain.GoalParameters{}, err
	}
	cleanParams, err := domain.ValidateGoalParameters(params)
	if err != nil {
		return "", "", domain.GoalParameters{}, err
	}
	return cleanName, cleanDesc, cleanParams, nil
}

func normalizeReportCurrency(currency string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(currency))
	if c == "" || len(c) > 10 {
		return "", fmt.Errorf("%w: currency must be 1..10 characters", domain.ErrValidation)
	}
	return c, nil
}

func normalizePerformanceMetric(metric string) (string, error) {
	if metric == "" {
		metric = "lcp"
	}
	if !store.IsValidPerformanceMetric(metric) {
		return "", fmt.Errorf("%w: unsupported performance metric %q", domain.ErrValidation, metric)
	}
	return metric, nil
}

// --- Funnels ---

// ListFunnels returns paginated saved funnels for websiteID.
func (s *Service) ListFunnels(ctx context.Context, p domain.Principal, websiteID uuid.UUID, search string, page, pageSize int) ([]domain.Funnel, int, error) {
	if err := s.requireReportStore(); err != nil {
		return nil, 0, err
	}
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return nil, 0, err
	}
	limit, offset := normalizePagination(page, pageSize)
	return s.reports.ListFunnels(ctx, websiteID, search, limit, offset)
}

// GetFunnel retrieves a single funnel scoped to websiteID.
func (s *Service) GetFunnel(ctx context.Context, p domain.Principal, websiteID, funnelID uuid.UUID) (domain.Funnel, error) {
	if err := s.requireReportStore(); err != nil {
		return domain.Funnel{}, err
	}
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return domain.Funnel{}, err
	}
	return s.reports.GetFunnel(ctx, websiteID, funnelID)
}

// CreateFunnel validates and creates a saved conversion funnel on websiteID.
func (s *Service) CreateFunnel(ctx context.Context, p domain.Principal, websiteID uuid.UUID, name, description string, params domain.FunnelParameters) (domain.Funnel, error) {
	if err := s.requireReportStore(); err != nil {
		return domain.Funnel{}, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Funnel{}, err
	}
	if !access.canWrite {
		return domain.Funnel{}, domain.ErrForbidden
	}
	cleanName, cleanDesc, cleanParams, err := validateFunnelInput(name, description, params)
	if err != nil {
		return domain.Funnel{}, err
	}
	now := s.now()
	return s.reports.CreateFunnel(ctx, domain.Funnel{
		ID:          uuid.New(),
		WebsiteID:   websiteID,
		UserID:      p.User.ID,
		Name:        cleanName,
		Description: cleanDesc,
		Parameters:  cleanParams,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
}

// UpdateFunnel validates and updates an existing conversion funnel on websiteID.
func (s *Service) UpdateFunnel(ctx context.Context, p domain.Principal, websiteID, funnelID uuid.UUID, name, description string, params domain.FunnelParameters) (domain.Funnel, error) {
	if err := s.requireReportStore(); err != nil {
		return domain.Funnel{}, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Funnel{}, err
	}
	if !access.canWrite {
		return domain.Funnel{}, domain.ErrForbidden
	}
	cleanName, cleanDesc, cleanParams, err := validateFunnelInput(name, description, params)
	if err != nil {
		return domain.Funnel{}, err
	}
	return s.reports.UpdateFunnel(ctx, domain.Funnel{
		ID:          funnelID,
		WebsiteID:   websiteID,
		Name:        cleanName,
		Description: cleanDesc,
		Parameters:  cleanParams,
		UpdatedAt:   s.now(),
	})
}

// DeleteFunnel removes a saved funnel on websiteID.
func (s *Service) DeleteFunnel(ctx context.Context, p domain.Principal, websiteID, funnelID uuid.UUID) error {
	if err := s.requireReportStore(); err != nil {
		return err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return err
	}
	if !access.canWrite {
		return domain.ErrForbidden
	}
	return s.reports.DeleteFunnel(ctx, websiteID, funnelID)
}

// GetFunnelStats computes per-step funnel visitor counts, dropoffs, and remaining ratios.
func (s *Service) GetFunnelStats(ctx context.Context, p domain.Principal, params domain.FunnelParameters, filter store.AnalyticsFilter) ([]domain.FunnelStepResult, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	cleanParams, err := domain.ValidateFunnelParameters(params)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		out := make([]domain.FunnelStepResult, len(cleanParams.Steps))
		for i, step := range cleanParams.Steps {
			out[i] = domain.FunnelStepResult{
				Type:    step.Type,
				Value:   step.Value,
				Filters: slices.Clone(step.Filters),
			}
		}
		return out, nil
	}
	return s.reports.GetFunnelStats(ctx, cleanParams, f)
}

// GetFunnelChart returns time-bucketed entered vs converted visitor counts for a funnel.
func (s *Service) GetFunnelChart(ctx context.Context, p domain.Principal, params domain.FunnelParameters, filter store.AnalyticsFilter) ([]domain.FunnelChartPoint, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	cleanParams, err := domain.ValidateFunnelParameters(params)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.FunnelChartPoint{}, nil
	}
	return s.reports.GetFunnelChart(ctx, cleanParams, f)
}

// GetFunnelBreakdown returns funnel step visitor counts grouped by a supported session dimension.
func (s *Service) GetFunnelBreakdown(ctx context.Context, p domain.Principal, params domain.FunnelParameters, field string, filter store.AnalyticsFilter) ([]domain.FunnelBreakdownRow, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	cleanParams, err := domain.ValidateFunnelParameters(params)
	if err != nil {
		return nil, err
	}
	if !store.IsValidFunnelBreakdownField(field) {
		return nil, fmt.Errorf("%w: unsupported funnel breakdown field %q", domain.ErrValidation, field)
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.FunnelBreakdownRow{}, nil
	}
	return s.reports.GetFunnelBreakdown(ctx, cleanParams, field, f)
}

// GetFunnelTimes computes median transition and total completion seconds for a funnel.
func (s *Service) GetFunnelTimes(ctx context.Context, p domain.Principal, params domain.FunnelParameters, filter store.AnalyticsFilter) (domain.FunnelTimesResult, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return domain.FunnelTimesResult{}, err
	}
	cleanParams, err := domain.ValidateFunnelParameters(params)
	if err != nil {
		return domain.FunnelTimesResult{}, err
	}
	if f.EndAt.Before(f.StartAt) {
		return domain.FunnelTimesResult{Steps: make([]*int64, len(cleanParams.Steps))}, nil
	}
	return s.reports.GetFunnelTimes(ctx, cleanParams, f)
}

// --- Goals ---

// ListGoals returns paginated saved goals for websiteID.
func (s *Service) ListGoals(ctx context.Context, p domain.Principal, websiteID uuid.UUID, search string, page, pageSize int) ([]domain.Goal, int, error) {
	if err := s.requireReportStore(); err != nil {
		return nil, 0, err
	}
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return nil, 0, err
	}
	limit, offset := normalizePagination(page, pageSize)
	return s.reports.ListGoals(ctx, websiteID, search, limit, offset)
}

// GetGoal retrieves a single goal scoped to websiteID.
func (s *Service) GetGoal(ctx context.Context, p domain.Principal, websiteID, goalID uuid.UUID) (domain.Goal, error) {
	if err := s.requireReportStore(); err != nil {
		return domain.Goal{}, err
	}
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return domain.Goal{}, err
	}
	return s.reports.GetGoal(ctx, websiteID, goalID)
}

// CreateGoal validates and creates a saved conversion goal on websiteID.
func (s *Service) CreateGoal(ctx context.Context, p domain.Principal, websiteID uuid.UUID, name, description string, params domain.GoalParameters) (domain.Goal, error) {
	if err := s.requireReportStore(); err != nil {
		return domain.Goal{}, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Goal{}, err
	}
	if !access.canWrite {
		return domain.Goal{}, domain.ErrForbidden
	}
	cleanName, cleanDesc, cleanParams, err := validateGoalInput(name, description, params)
	if err != nil {
		return domain.Goal{}, err
	}
	now := s.now()
	return s.reports.CreateGoal(ctx, domain.Goal{
		ID:          uuid.New(),
		WebsiteID:   websiteID,
		UserID:      p.User.ID,
		Name:        cleanName,
		Description: cleanDesc,
		Parameters:  cleanParams,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
}

// UpdateGoal validates and updates an existing conversion goal on websiteID.
func (s *Service) UpdateGoal(ctx context.Context, p domain.Principal, websiteID, goalID uuid.UUID, name, description string, params domain.GoalParameters) (domain.Goal, error) {
	if err := s.requireReportStore(); err != nil {
		return domain.Goal{}, err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Goal{}, err
	}
	if !access.canWrite {
		return domain.Goal{}, domain.ErrForbidden
	}
	cleanName, cleanDesc, cleanParams, err := validateGoalInput(name, description, params)
	if err != nil {
		return domain.Goal{}, err
	}
	return s.reports.UpdateGoal(ctx, domain.Goal{
		ID:          goalID,
		WebsiteID:   websiteID,
		Name:        cleanName,
		Description: cleanDesc,
		Parameters:  cleanParams,
		UpdatedAt:   s.now(),
	})
}

// DeleteGoal removes a saved goal on websiteID.
func (s *Service) DeleteGoal(ctx context.Context, p domain.Principal, websiteID, goalID uuid.UUID) error {
	if err := s.requireReportStore(); err != nil {
		return err
	}
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return err
	}
	if !access.canWrite {
		return domain.ErrForbidden
	}
	return s.reports.DeleteGoal(ctx, websiteID, goalID)
}

// GetGoalStats computes converted visitors against total visitors for a goal.
func (s *Service) GetGoalStats(ctx context.Context, p domain.Principal, params domain.GoalParameters, filter store.AnalyticsFilter) (domain.GoalStats, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return domain.GoalStats{}, err
	}
	cleanParams, err := domain.ValidateGoalParameters(params)
	if err != nil {
		return domain.GoalStats{}, err
	}
	if f.EndAt.Before(f.StartAt) {
		return domain.GoalStats{}, nil
	}
	return s.reports.GetGoalStats(ctx, cleanParams, f)
}

// GetGoalSummary computes total completions and median time-to-conversion for a goal.
func (s *Service) GetGoalSummary(ctx context.Context, p domain.Principal, params domain.GoalParameters, filter store.AnalyticsFilter) (domain.GoalSummary, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return domain.GoalSummary{}, err
	}
	cleanParams, err := domain.ValidateGoalParameters(params)
	if err != nil {
		return domain.GoalSummary{}, err
	}
	if f.EndAt.Before(f.StartAt) {
		return domain.GoalSummary{}, nil
	}
	return s.reports.GetGoalSummary(ctx, cleanParams, f)
}

// GetGoalChart returns time-bucketed entered vs converted visitor counts for a goal.
func (s *Service) GetGoalChart(ctx context.Context, p domain.Principal, params domain.GoalParameters, filter store.AnalyticsFilter) ([]domain.GoalChartPoint, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	cleanParams, err := domain.ValidateGoalParameters(params)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.GoalChartPoint{}, nil
	}
	return s.reports.GetGoalChart(ctx, cleanParams, f)
}

// GetGoalBreakdown breaks down goal visitors and conversions across top values of field.
func (s *Service) GetGoalBreakdown(ctx context.Context, p domain.Principal, params domain.GoalParameters, field string, filter store.AnalyticsFilter) ([]domain.GoalBreakdownRow, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	cleanParams, err := domain.ValidateGoalParameters(params)
	if err != nil {
		return nil, err
	}
	if !store.IsValidFunnelBreakdownField(field) {
		return nil, fmt.Errorf("%w: unsupported goal breakdown field %q", domain.ErrValidation, field)
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.GoalBreakdownRow{}, nil
	}
	return s.reports.GetGoalBreakdown(ctx, cleanParams, field, f)
}

// --- Journeys, Retention, Breakdown, Attribution, UTM ---

// GetWebsiteJourney returns collapsed visitor path/event sequences of length steps (2..7).
func (s *Service) GetWebsiteJourney(ctx context.Context, p domain.Principal, steps int, startStep, endStep string, filter store.AnalyticsFilter) ([]domain.JourneyStepSequence, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	if steps < 2 || steps > 7 {
		return nil, fmt.Errorf("%w: journey steps must be between 2 and 7", domain.ErrValidation)
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.JourneyStepSequence{}, nil
	}
	return s.reports.GetJourney(ctx, steps, startStep, endStep, f)
}

// GetWebsiteRetention computes daily cohort retention across days 0..31.
func (s *Service) GetWebsiteRetention(ctx context.Context, p domain.Principal, filter store.AnalyticsFilter) ([]domain.RetentionRow, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.RetentionRow{}, nil
	}
	return s.reports.GetRetention(ctx, f)
}

// GetWebsiteBreakdown computes multi-dimensional engagement metrics across fields.
func (s *Service) GetWebsiteBreakdown(ctx context.Context, p domain.Principal, fields []string, filter store.AnalyticsFilter) ([]domain.BreakdownRow, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("%w: at least one breakdown field is required", domain.ErrValidation)
	}
	for _, field := range fields {
		if !store.IsValidBreakdownField(field) {
			return nil, fmt.Errorf("%w: unsupported breakdown field %q", domain.ErrValidation, field)
		}
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.BreakdownRow{}, nil
	}
	return s.reports.GetBreakdown(ctx, fields, f)
}

// GetWebsiteAttribution computes first-click or last-click attribution for a target path or event.
func (s *Service) GetWebsiteAttribution(ctx context.Context, p domain.Principal, model, stepType, stepValue string, filter store.AnalyticsFilter) (domain.AttributionResult, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return domain.AttributionResult{}, err
	}
	if model != "first-click" && model != "last-click" {
		return domain.AttributionResult{}, fmt.Errorf("%w: unsupported attribution model %q", domain.ErrValidation, model)
	}
	if stepType != "path" && stepType != "event" {
		return domain.AttributionResult{}, fmt.Errorf("%w: unsupported attribution step type %q", domain.ErrValidation, stepType)
	}
	stepValue = strings.TrimSpace(stepValue)
	if stepValue == "" {
		return domain.AttributionResult{}, fmt.Errorf("%w: attribution step value is required", domain.ErrValidation)
	}
	if f.EndAt.Before(f.StartAt) {
		return domain.AttributionResult{
			Referrer:    []domain.AttributionMetric{},
			PaidAds:     []domain.AttributionMetric{},
			UTMSource:   []domain.AttributionMetric{},
			UTMMedium:   []domain.AttributionMetric{},
			UTMCampaign: []domain.AttributionMetric{},
			UTMContent:  []domain.AttributionMetric{},
			UTMTerm:     []domain.AttributionMetric{},
		}, nil
	}
	return s.reports.GetAttribution(ctx, model, stepType, stepValue, f)
}

// GetWebsiteUTMMetrics returns pageview counts grouped by utmType.
func (s *Service) GetWebsiteUTMMetrics(ctx context.Context, p domain.Principal, utmType string, filter store.AnalyticsFilter) ([]domain.UTMMetric, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	if !store.IsValidUTMType(utmType) {
		return nil, fmt.Errorf("%w: unsupported UTM type %q", domain.ErrValidation, utmType)
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.UTMMetric{}, nil
	}
	return s.reports.GetUTMMetrics(ctx, utmType, f)
}

// --- Revenue ---

// GetRevenueStats aggregates revenue totals paired with a comparison period.
func (s *Service) GetRevenueStats(ctx context.Context, p domain.Principal, currency string, filter store.AnalyticsFilter) (domain.RevenueStatsWithComparison, error) {
	f, access, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return domain.RevenueStatsWithComparison{}, err
	}
	normCur, err := normalizeReportCurrency(currency)
	if err != nil {
		return domain.RevenueStatsWithComparison{}, err
	}

	compare := f.Compare
	if compare == "" {
		compare = "prev"
	}
	if compare != "prev" && compare != "yoy" {
		return domain.RevenueStatsWithComparison{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
	}
	f.Compare = ""

	if f.EndAt.Before(f.StartAt) {
		return domain.RevenueStatsWithComparison{}, nil
	}

	current, err := s.reports.GetRevenueStats(ctx, normCur, f)
	if err != nil {
		return domain.RevenueStatsWithComparison{}, err
	}

	now := s.now()
	cmpStart, cmpEnd, ok := store.ComputeCompareRange(compare, f.StartAt, f.EndAt, &now)
	if !ok {
		return domain.RevenueStatsWithComparison{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
	}

	var comparison domain.RevenueStats
	if !cmpEnd.Before(cmpStart) {
		if access.website.ResetAt != nil {
			if cmpEnd.Before(*access.website.ResetAt) {
				return domain.RevenueStatsWithComparison{RevenueStats: current}, nil
			}
			if cmpStart.Before(*access.website.ResetAt) {
				cmpStart = *access.website.ResetAt
			}
		}
		cmpFilter := f
		cmpFilter.StartAt = cmpStart
		cmpFilter.EndAt = cmpEnd
		comparison, err = s.reports.GetRevenueStats(ctx, normCur, cmpFilter)
		if err != nil {
			return domain.RevenueStatsWithComparison{}, err
		}
	}

	return domain.RevenueStatsWithComparison{
		RevenueStats: current,
		Comparison:   comparison,
	}, nil
}

// GetRevenueChart returns time-bucketed revenue totals grouped by event name.
func (s *Service) GetRevenueChart(ctx context.Context, p domain.Principal, currency string, filter store.AnalyticsFilter) ([]domain.RevenueChartPoint, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	normCur, err := normalizeReportCurrency(currency)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.RevenueChartPoint{}, nil
	}
	return s.reports.GetRevenueChart(ctx, normCur, f)
}

// GetRevenueMetrics breaks down revenue totals by country, region, referrer, or channel.
func (s *Service) GetRevenueMetrics(ctx context.Context, p domain.Principal, currency, metricType string, filter store.AnalyticsFilter) ([]domain.RevenueMetricRow, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	normCur, err := normalizeReportCurrency(currency)
	if err != nil {
		return nil, err
	}
	if !store.IsValidRevenueMetricType(metricType) {
		return nil, fmt.Errorf("%w: unsupported revenue metric type %q", domain.ErrValidation, metricType)
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.RevenueMetricRow{}, nil
	}
	return s.reports.GetRevenueMetrics(ctx, normCur, metricType, f)
}

// ListRevenueSessions returns paginated session summaries for visitors who recorded revenue.
func (s *Service) ListRevenueSessions(ctx context.Context, p domain.Principal, currency string, filter store.AnalyticsFilter, page, pageSize, maxResults int) ([]domain.WebsiteSessionRow, int, bool, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, 0, false, err
	}
	normCur, err := normalizeReportCurrency(currency)
	if err != nil {
		return nil, 0, false, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.WebsiteSessionRow{}, 0, false, nil
	}
	return s.reports.ListRevenueSessions(ctx, normCur, f, page, pageSize, maxResults)
}

// --- Web Performance (Core Web Vitals) ---

// GetPerformanceStats computes p50/p75/p95 percentiles across all Core Web Vitals and sample count for metric.
func (s *Service) GetPerformanceStats(ctx context.Context, p domain.Principal, metric string, filter store.AnalyticsFilter) (domain.PerformanceStats, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return domain.PerformanceStats{}, err
	}
	normMetric, err := normalizePerformanceMetric(metric)
	if err != nil {
		return domain.PerformanceStats{}, err
	}
	if f.EndAt.Before(f.StartAt) {
		return domain.PerformanceStats{}, nil
	}
	return s.reports.GetPerformanceStats(ctx, normMetric, f)
}

// GetPerformanceChart returns time-bucketed p50/p75/p95 percentiles for a Core Web Vital metric.
func (s *Service) GetPerformanceChart(ctx context.Context, p domain.Principal, metric string, filter store.AnalyticsFilter) ([]domain.PerformanceChartPoint, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	normMetric, err := normalizePerformanceMetric(metric)
	if err != nil {
		return nil, err
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.PerformanceChartPoint{}, nil
	}
	return s.reports.GetPerformanceChart(ctx, normMetric, f)
}

// GetPerformanceMetrics breaks down p50/p75/p95 percentiles and counts by path, title, device, or browser.
func (s *Service) GetPerformanceMetrics(ctx context.Context, p domain.Principal, metric, metricType string, filter store.AnalyticsFilter) ([]domain.PerformanceMetricRow, error) {
	f, _, err := s.prepareReportFilter(ctx, p, filter)
	if err != nil {
		return nil, err
	}
	normMetric, err := normalizePerformanceMetric(metric)
	if err != nil {
		return nil, err
	}
	if !store.IsValidPerformanceMetricType(metricType) {
		return nil, fmt.Errorf("%w: unsupported performance metric type %q", domain.ErrValidation, metricType)
	}
	if f.EndAt.Before(f.StartAt) {
		return []domain.PerformanceMetricRow{}, nil
	}
	return s.reports.GetPerformanceMetrics(ctx, normMetric, metricType, f)
}
