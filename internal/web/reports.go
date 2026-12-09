package web

import (
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/i18n"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

const (
	reportKindFunnels     = "funnels"
	reportKindGoals       = "goals"
	reportKindJourneys    = "journeys"
	reportKindRetention   = "retention"
	reportKindBreakdown   = "breakdown"
	reportKindAttribution = "attribution"
	reportKindUTM         = "utm"
	reportKindRevenue     = "revenue"
	reportKindPerformance = "performance"
)

type reportSubTab struct {
	Key    string
	Label  string
	Href   string
	Active bool
}

type reportSelectOption struct {
	Value    string
	Label    string
	Selected bool
}

type funnelStepRowView struct {
	Index      int
	Type       string
	Value      string
	Visitors   int64
	Previous   int64
	Dropped    int64
	Dropoff    *float64
	Remaining  float64
	MedianTime *int64
}

type funnelStepInput struct {
	Type  string
	Value string
}

type retentionCellView struct {
	Day        int
	Present    bool
	Percentage float64
	TierClass  string
}

type retentionMatrixRow struct {
	Date     string
	Visitors int64
	Cells    []retentionCellView
}

type breakdownCell struct {
	Field string
	Value string
}

type breakdownTableRowView struct {
	Dimensions []breakdownCell
	Views      int64
	Visitors   int64
	Visits     int64
	Bounces    int64
	TotalTime  int64
}

type utmGroupSection struct {
	Key   string
	Title string
	Rows  []domain.UTMMetric
}

type vitalCardView struct {
	Key         string
	Label       string
	P50         string
	P75         string
	P95         string
	RatingClass string
	RatingLabel string
	Href        string
	Active      bool
}

type perfMetricRowView struct {
	Name        string
	P50         string
	P75         string
	P95         string
	Count       int64
	RatingClass string
	RatingLabel string
}

type websiteReportsPageData struct {
	chromeData
	Site           SiteItem
	Item           SiteItem
	Website        domain.Website
	SubTabs        []websiteSubTab
	ReportSubTabs  []reportSubTab
	ActiveReport   string
	Range          string
	Compare        string
	Timezone       string
	Ranges         []rangeOption
	CompareOptions []compareOption
	ShowCompare    bool
	FlashMessage   string
	ErrorMessage   string

	// Funnels
	Funnels               []domain.Funnel
	ActiveFunnel          *domain.Funnel
	FunnelSteps           []funnelStepRowView
	FunnelTimes           domain.FunnelTimesResult
	FunnelBarsSVG         template.HTML
	FunnelBreakdown       []domain.FunnelBreakdownRow
	FunnelBreakdownField  string
	FunnelBreakdownFields []reportSelectOption
	FunnelFormName        string
	FunnelFormDesc        string
	FunnelFormWindow      int
	FunnelFormStrict      bool
	FunnelFormSteps       []funnelStepInput

	// Goals
	Goals               []domain.Goal
	ActiveGoal          *domain.Goal
	GoalStats           domain.GoalStats
	GoalSummary         domain.GoalSummary
	GoalConvRate        float64
	GoalBreakdown       []domain.GoalBreakdownRow
	GoalBreakdownField  string
	GoalBreakdownFields []reportSelectOption
	GoalFormName        string
	GoalFormDesc        string
	GoalFormType        string
	GoalFormValue       string

	// Journeys
	JourneySteps     int
	JourneyStepOpts  []reportSelectOption
	JourneyStartStep string
	JourneyEndStep   string
	JourneyRows      []domain.JourneyStepSequence

	// Retention
	RetentionDays []int
	RetentionRows []retentionMatrixRow

	// Breakdown
	BreakdownField      string
	BreakdownField2     string
	BreakdownFields     []reportSelectOption
	BreakdownField2Opts []reportSelectOption
	BreakdownColumns    []string
	BreakdownRows       []breakdownTableRowView

	// Attribution
	AttrModel      string
	AttrModelOpts  []reportSelectOption
	AttrStepType   string
	AttrStepTypes  []reportSelectOption
	AttrStepValue  string
	AttrResult     domain.AttributionResult
	AttrTotalPages int64

	// UTM
	UTMSections []utmGroupSection

	// Revenue
	RevCurrency     string
	RevCurrencyOpts []reportSelectOption
	RevKPIs         []kpiCardData
	RevCountries    []domain.RevenueMetricRow
	RevChannels     []domain.RevenueMetricRow
	RevReferrers    []domain.RevenueMetricRow

	// Performance
	PerfMetric     string
	PerfMetricOpts []reportSelectOption
	PerfDim        string
	PerfDimOpts    []reportSelectOption
	PerfCount      int64
	PerfCards      []vitalCardView
	PerfRows       []perfMetricRowView
}

func normalizeReportKind(raw string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case reportKindGoals:
		return reportKindGoals
	case reportKindJourneys:
		return reportKindJourneys
	case reportKindRetention:
		return reportKindRetention
	case reportKindBreakdown:
		return reportKindBreakdown
	case reportKindAttribution:
		return reportKindAttribution
	case reportKindUTM:
		return reportKindUTM
	case reportKindRevenue:
		return reportKindRevenue
	case reportKindPerformance:
		return reportKindPerformance
	default:
		return reportKindFunnels
	}
}

func (h *handler) handleWebsiteReportsGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	switch r.URL.Query().Get("notice") {
	case "funnel_created":
		flashMsg = i18n.T(loc, "funnels.created")
	case "funnel_deleted":
		flashMsg = i18n.T(loc, "funnels.deleted")
	case "goal_created":
		flashMsg = i18n.T(loc, "goals.created")
	case "goal_deleted":
		flashMsg = i18n.T(loc, "goals.deleted")
	}

	h.renderWebsiteReportsPage(w, r, p, websiteID, http.StatusOK, websiteReportsPageData{
		FlashMessage: flashMsg,
	})
}

func (h *handler) renderWebsiteReportsPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	websiteID uuid.UUID,
	status int,
	overrides websiteReportsPageData,
) {
	_, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	q := r.URL.Query()
	activeReport := overrides.ActiveReport
	if activeReport == "" {
		activeReport = normalizeReportKind(q.Get("report"))
	}

	params := parseAnalyticsQuery(r)
	basePath := "/websites/" + websiteID.String() + "/reports"
	buildReportURL := func(reportKind string, extra func(*url.Values)) string {
		return params.buildURL(basePath, func(v *url.Values) {
			if reportKind != reportKindRevenue {
				v.Del("compare")
			}
			v.Set("report", reportKind)
			if extra != nil {
				extra(v)
			}
		})
	}

	reportSpecs := []struct {
		Key   string
		Label string
	}{
		{Key: reportKindFunnels, Label: i18n.T(loc, "reports.funnels")},
		{Key: reportKindGoals, Label: i18n.T(loc, "reports.goals")},
		{Key: reportKindJourneys, Label: i18n.T(loc, "reports.journeys")},
		{Key: reportKindRetention, Label: i18n.T(loc, "reports.retention")},
		{Key: reportKindBreakdown, Label: i18n.T(loc, "reports.breakdown")},
		{Key: reportKindAttribution, Label: i18n.T(loc, "reports.attribution")},
		{Key: reportKindUTM, Label: i18n.T(loc, "reports.utm")},
		{Key: reportKindRevenue, Label: i18n.T(loc, "reports.revenue")},
		{Key: reportKindPerformance, Label: i18n.T(loc, "reports.performance")},
	}

	preserveActiveParams := func(v *url.Values) {
		for _, key := range []string{
			"funnelId", "goalId", "breakdownField", "steps", "startStep", "endStep",
			"field", "field2", "model", "stepType", "stepValue", "currency", "metric", "metricType",
		} {
			if val := strings.TrimSpace(q.Get(key)); val != "" {
				v.Set(key, val)
			}
		}
	}

	reportTabs := make([]reportSubTab, 0, len(reportSpecs))
	for _, sp := range reportSpecs {
		reportTabs = append(reportTabs, reportSubTab{
			Key:    sp.Key,
			Label:  sp.Label,
			Href:   buildReportURL(sp.Key, preserveActiveParams),
			Active: activeReport == sp.Key,
		})
	}

	ranges := []rangeOption{
		{Key: "24h", Label: i18n.T(loc, "analytics.range.24h"), Href: buildReportURL(activeReport, func(v *url.Values) { preserveActiveParams(v); v.Set("range", "24h") }), Active: params.Range == "24h"},
		{Key: "7d", Label: i18n.T(loc, "analytics.range.7d"), Href: buildReportURL(activeReport, func(v *url.Values) { preserveActiveParams(v); v.Set("range", "7d") }), Active: params.Range == "7d"},
		{Key: "30d", Label: i18n.T(loc, "analytics.range.30d"), Href: buildReportURL(activeReport, func(v *url.Values) { preserveActiveParams(v); v.Set("range", "30d") }), Active: params.Range == "30d"},
		{Key: "90d", Label: i18n.T(loc, "analytics.range.90d"), Href: buildReportURL(activeReport, func(v *url.Values) { preserveActiveParams(v); v.Set("range", "90d") }), Active: params.Range == "90d"},
	}

	compareOpts := []compareOption{
		{Key: "prev", Label: i18n.T(loc, "analytics.compare.prev"), Selected: params.Compare == "prev"},
		{Key: "yoy", Label: i18n.T(loc, "analytics.compare.yoy"), Selected: params.Compare == "yoy"},
		{Key: "off", Label: i18n.T(loc, "analytics.compare.off"), Selected: params.Compare == ""},
	}

	data := websiteReportsPageData{
		chromeData:     chrome,
		Site:           current,
		Item:           current,
		Website:        current.Website,
		SubTabs:        buildWebsiteSubTabs(loc, websiteID, "reports"),
		ReportSubTabs:  reportTabs,
		ActiveReport:   activeReport,
		Range:          params.Range,
		Compare:        params.Compare,
		Timezone:       params.Timezone,
		Ranges:         ranges,
		CompareOptions: compareOpts,
		ShowCompare:    activeReport == reportKindRevenue,
		FlashMessage:   overrides.FlashMessage,
		ErrorMessage:   overrides.ErrorMessage,
	}

	filter := params.toFilter(websiteID)

	switch activeReport {
	case reportKindFunnels:
		if err := h.populateFunnelsReport(r, p, loc, websiteID, filter, &data, overrides); err != nil {
			h.handleServiceError(w, r, p, err)
			return
		}
	case reportKindGoals:
		if err := h.populateGoalsReport(r, p, loc, websiteID, filter, &data, overrides); err != nil {
			h.handleServiceError(w, r, p, err)
			return
		}
	case reportKindJourneys:
		if err := h.populateJourneysReport(r, p, filter, &data); err != nil {
			h.handleServiceError(w, r, p, err)
			return
		}
	case reportKindRetention:
		if err := h.populateRetentionReport(r, p, filter, &data); err != nil {
			h.handleServiceError(w, r, p, err)
			return
		}
	case reportKindBreakdown:
		if err := h.populateBreakdownReport(r, p, loc, filter, &data); err != nil {
			h.handleServiceError(w, r, p, err)
			return
		}
	case reportKindAttribution:
		if err := h.populateAttributionReport(r, p, loc, filter, &data); err != nil {
			h.handleServiceError(w, r, p, err)
			return
		}
	case reportKindUTM:
		if err := h.populateUTMReport(r, p, loc, filter, &data); err != nil {
			h.handleServiceError(w, r, p, err)
			return
		}
	case reportKindRevenue:
		if err := h.populateRevenueReport(r, p, loc, params, filter, &data); err != nil {
			h.handleServiceError(w, r, p, err)
			return
		}
	case reportKindPerformance:
		if err := h.populatePerformanceReport(r, p, loc, params, websiteID, filter, &data); err != nil {
			h.handleServiceError(w, r, p, err)
			return
		}
	}

	renderPage(w, status, "website_reports", data)
}

func funnelBreakdownOptions(loc, selected string) []reportSelectOption {
	specs := []struct {
		Val string
		Key string
	}{
		{"country", "analytics.breakdown.countries"},
		{"device", "analytics.breakdown.devices"},
		{"browser", "analytics.breakdown.browsers"},
		{"os", "analytics.breakdown.os"},
	}
	opts := make([]reportSelectOption, 0, len(specs))
	for _, sp := range specs {
		opts = append(opts, reportSelectOption{
			Value:    sp.Val,
			Label:    i18n.T(loc, sp.Key),
			Selected: selected == sp.Val,
		})
	}
	return opts
}

func (h *handler) populateFunnelsReport(
	r *http.Request,
	p domain.Principal,
	loc string,
	websiteID uuid.UUID,
	filter store.AnalyticsFilter,
	data *websiteReportsPageData,
	overrides websiteReportsPageData,
) error {
	funnels, _, err := h.d.Service.ListFunnels(r.Context(), p, websiteID, "", 1, 100)
	if err != nil {
		return err
	}
	data.Funnels = funnels

	data.FunnelFormName = overrides.FunnelFormName
	data.FunnelFormDesc = overrides.FunnelFormDesc
	data.FunnelFormWindow = overrides.FunnelFormWindow
	if data.FunnelFormWindow <= 0 {
		data.FunnelFormWindow = 30
	}
	data.FunnelFormStrict = overrides.FunnelFormStrict
	data.FunnelFormSteps = overrides.FunnelFormSteps
	if len(data.FunnelFormSteps) < 2 {
		data.FunnelFormSteps = []funnelStepInput{
			{Type: "path", Value: ""},
			{Type: "path", Value: ""},
		}
	}

	bdField := strings.TrimSpace(r.URL.Query().Get("breakdownField"))
	if !store.IsValidFunnelBreakdownField(bdField) {
		bdField = "country"
	}
	data.FunnelBreakdownField = bdField
	data.FunnelBreakdownFields = funnelBreakdownOptions(loc, bdField)

	if len(funnels) == 0 {
		return nil
	}

	var active *domain.Funnel
	if rawID := strings.TrimSpace(r.URL.Query().Get("funnelId")); rawID != "" {
		if fid, pErr := uuid.Parse(rawID); pErr == nil {
			for i := range funnels {
				if funnels[i].ID == fid {
					active = &funnels[i]
					break
				}
			}
		}
	}
	if active == nil {
		active = &funnels[0]
	}
	data.ActiveFunnel = active

	stats, err := h.d.Service.GetFunnelStats(r.Context(), p, active.Parameters, filter)
	if err != nil {
		return err
	}
	times, err := h.d.Service.GetFunnelTimes(r.Context(), p, active.Parameters, filter)
	if err != nil {
		return err
	}
	bdRows, err := h.d.Service.GetFunnelBreakdown(r.Context(), p, active.Parameters, bdField, filter)
	if err != nil {
		return err
	}

	data.FunnelTimes = times
	data.FunnelBarsSVG = BuildFunnelBarsSVG(loc, stats, times)
	data.FunnelBreakdown = bdRows

	stepViews := make([]funnelStepRowView, 0, len(stats))
	for i, st := range stats {
		var med *int64
		if i < len(times.Steps) {
			med = times.Steps[i]
		}
		stepViews = append(stepViews, funnelStepRowView{
			Index:      i + 1,
			Type:       st.Type,
			Value:      st.Value,
			Visitors:   st.Visitors,
			Previous:   st.Previous,
			Dropped:    st.Dropped,
			Dropoff:    st.Dropoff,
			Remaining:  st.Remaining,
			MedianTime: med,
		})
	}
	data.FunnelSteps = stepViews
	return nil
}

func (h *handler) populateGoalsReport(
	r *http.Request,
	p domain.Principal,
	loc string,
	websiteID uuid.UUID,
	filter store.AnalyticsFilter,
	data *websiteReportsPageData,
	overrides websiteReportsPageData,
) error {
	goals, _, err := h.d.Service.ListGoals(r.Context(), p, websiteID, "", 1, 100)
	if err != nil {
		return err
	}
	data.Goals = goals

	data.GoalFormName = overrides.GoalFormName
	data.GoalFormDesc = overrides.GoalFormDesc
	data.GoalFormType = overrides.GoalFormType
	if data.GoalFormType != "event" {
		data.GoalFormType = "path"
	}
	data.GoalFormValue = overrides.GoalFormValue

	bdField := strings.TrimSpace(r.URL.Query().Get("breakdownField"))
	if !store.IsValidFunnelBreakdownField(bdField) {
		bdField = "country"
	}
	data.GoalBreakdownField = bdField
	data.GoalBreakdownFields = funnelBreakdownOptions(loc, bdField)

	if len(goals) == 0 {
		return nil
	}

	var active *domain.Goal
	if rawID := strings.TrimSpace(r.URL.Query().Get("goalId")); rawID != "" {
		if gid, pErr := uuid.Parse(rawID); pErr == nil {
			for i := range goals {
				if goals[i].ID == gid {
					active = &goals[i]
					break
				}
			}
		}
	}
	if active == nil {
		active = &goals[0]
	}
	data.ActiveGoal = active

	stats, err := h.d.Service.GetGoalStats(r.Context(), p, active.Parameters, filter)
	if err != nil {
		return err
	}
	summary, err := h.d.Service.GetGoalSummary(r.Context(), p, active.Parameters, filter)
	if err != nil {
		return err
	}
	bdRows, err := h.d.Service.GetGoalBreakdown(r.Context(), p, active.Parameters, bdField, filter)
	if err != nil {
		return err
	}

	data.GoalStats = stats
	data.GoalSummary = summary
	if stats.Total > 0 {
		data.GoalConvRate = (float64(stats.Num) / float64(stats.Total)) * 100.0
	}
	data.GoalBreakdown = bdRows
	return nil
}

func (h *handler) populateJourneysReport(
	r *http.Request,
	p domain.Principal,
	filter store.AnalyticsFilter,
	data *websiteReportsPageData,
) error {
	q := r.URL.Query()
	steps := 3
	if raw := strings.TrimSpace(q.Get("steps")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 2 && n <= 7 {
			steps = n
		}
	}
	startStep := strings.TrimSpace(q.Get("startStep"))
	endStep := strings.TrimSpace(q.Get("endStep"))

	opts := make([]reportSelectOption, 0, 6)
	for n := 2; n <= 7; n++ {
		opts = append(opts, reportSelectOption{
			Value:    strconv.Itoa(n),
			Label:    strconv.Itoa(n),
			Selected: n == steps,
		})
	}

	rows, err := h.d.Service.GetWebsiteJourney(r.Context(), p, steps, startStep, endStep, filter)
	if err != nil {
		return err
	}

	data.JourneySteps = steps
	data.JourneyStepOpts = opts
	data.JourneyStartStep = startStep
	data.JourneyEndStep = endStep
	data.JourneyRows = rows
	return nil
}

var retentionDayColumns = []int{0, 1, 2, 3, 4, 5, 6, 7, 14, 21, 28}

func retentionTierClass(pct float64) string {
	switch {
	case pct <= 0:
		return "ret-tier-0"
	case pct < 15:
		return "ret-tier-1"
	case pct < 35:
		return "ret-tier-2"
	case pct < 60:
		return "ret-tier-3"
	case pct < 85:
		return "ret-tier-4"
	default:
		return "ret-tier-5"
	}
}

func (h *handler) populateRetentionReport(
	r *http.Request,
	p domain.Principal,
	filter store.AnalyticsFilter,
	data *websiteReportsPageData,
) error {
	rawRows, err := h.d.Service.GetWebsiteRetention(r.Context(), p, filter)
	if err != nil {
		return err
	}

	type cohortBucket struct {
		date     string
		visitors int64
		byDay    map[int]float64
	}
	buckets := make(map[string]*cohortBucket)
	var dates []string

	for _, row := range rawRows {
		dateKey := strings.TrimSpace(row.Date)
		if len(dateKey) >= 10 {
			dateKey = dateKey[:10]
		}
		if dateKey == "" {
			continue
		}
		b, ok := buckets[dateKey]
		if !ok {
			b = &cohortBucket{
				date:     dateKey,
				visitors: row.Visitors,
				byDay:    make(map[int]float64),
			}
			buckets[dateKey] = b
			dates = append(dates, dateKey)
		}
		if row.Visitors > b.visitors {
			b.visitors = row.Visitors
		}
		b.byDay[row.Day] = row.Percentage
	}

	sort.Strings(dates)

	matrix := make([]retentionMatrixRow, 0, len(dates))
	for _, d := range dates {
		b := buckets[d]
		cells := make([]retentionCellView, 0, len(retentionDayColumns))
		for _, day := range retentionDayColumns {
			pct, present := b.byDay[day]
			tier := "ret-tier-0"
			if present {
				tier = retentionTierClass(pct)
			}
			cells = append(cells, retentionCellView{
				Day:        day,
				Present:    present,
				Percentage: pct,
				TierClass:  tier,
			})
		}
		matrix = append(matrix, retentionMatrixRow{
			Date:     d,
			Visitors: b.visitors,
			Cells:    cells,
		})
	}

	data.RetentionDays = retentionDayColumns
	data.RetentionRows = matrix
	return nil
}

func (h *handler) populateBreakdownReport(
	r *http.Request,
	p domain.Principal,
	loc string,
	filter store.AnalyticsFilter,
	data *websiteReportsPageData,
) error {
	q := r.URL.Query()
	field := strings.TrimSpace(q.Get("field"))
	if !store.IsValidBreakdownField(field) {
		field = "path"
	}
	field2 := strings.TrimSpace(q.Get("field2"))
	if field2 == field || !store.IsValidBreakdownField(field2) {
		field2 = ""
	}

	dimSpecs := []struct {
		Val string
		Key string
	}{
		{"path", "analytics.breakdown.pages"},
		{"country", "analytics.breakdown.countries"},
		{"browser", "analytics.breakdown.browsers"},
		{"os", "analytics.breakdown.os"},
		{"device", "analytics.breakdown.devices"},
		{"referrer", "analytics.breakdown.referrers"},
		{"utmSource", "analytics.field.utmSource"},
		{"utmCampaign", "analytics.field.utmCampaign"},
	}

	fieldOpts := make([]reportSelectOption, 0, len(dimSpecs))
	field2Opts := []reportSelectOption{
		{Value: "", Label: i18n.T(loc, "analytics.filter.none"), Selected: field2 == ""},
	}
	for _, sp := range dimSpecs {
		lbl := i18n.T(loc, sp.Key)
		fieldOpts = append(fieldOpts, reportSelectOption{
			Value:    sp.Val,
			Label:    lbl,
			Selected: sp.Val == field,
		})
		field2Opts = append(field2Opts, reportSelectOption{
			Value:    sp.Val,
			Label:    lbl,
			Selected: sp.Val == field2,
		})
	}

	fields := []string{field}
	if field2 != "" {
		fields = append(fields, field2)
	}

	rawRows, err := h.d.Service.GetWebsiteBreakdown(r.Context(), p, fields, filter)
	if err != nil {
		return err
	}

	colLabels := make([]string, 0, len(fields))
	for _, f := range fields {
		colLabels = append(colLabels, filterFieldLabel(loc, f))
	}

	rows := make([]breakdownTableRowView, 0, len(rawRows))
	for _, rRow := range rawRows {
		dims := make([]breakdownCell, 0, len(fields))
		for _, f := range fields {
			val := strings.TrimSpace(rRow.Fields[f])
			if val == "" {
				val = i18n.T(loc, "analytics.filter.none")
			}
			dims = append(dims, breakdownCell{Field: f, Value: val})
		}
		rows = append(rows, breakdownTableRowView{
			Dimensions: dims,
			Views:      rRow.Views,
			Visitors:   rRow.Visitors,
			Visits:     rRow.Visits,
			Bounces:    rRow.Bounces,
			TotalTime:  rRow.TotalTime,
		})
	}

	data.BreakdownField = field
	data.BreakdownField2 = field2
	data.BreakdownFields = fieldOpts
	data.BreakdownField2Opts = field2Opts
	data.BreakdownColumns = colLabels
	data.BreakdownRows = rows
	return nil
}

func (h *handler) populateAttributionReport(
	r *http.Request,
	p domain.Principal,
	loc string,
	filter store.AnalyticsFilter,
	data *websiteReportsPageData,
) error {
	q := r.URL.Query()
	model := strings.TrimSpace(q.Get("model"))
	if model != "last-click" {
		model = "first-click"
	}
	stepType := strings.TrimSpace(q.Get("stepType"))
	if stepType != "event" {
		stepType = "path"
	}
	stepValue := strings.TrimSpace(q.Get("stepValue"))
	if stepValue == "" {
		stepValue = "/"
	}

	res, err := h.d.Service.GetWebsiteAttribution(r.Context(), p, model, stepType, stepValue, filter)
	if err != nil {
		return err
	}

	data.AttrModel = model
	data.AttrModelOpts = []reportSelectOption{
		{Value: "first-click", Label: i18n.T(loc, "attribution.firstClick"), Selected: model == "first-click"},
		{Value: "last-click", Label: i18n.T(loc, "attribution.lastClick"), Selected: model == "last-click"},
	}
	data.AttrStepType = stepType
	data.AttrStepTypes = []reportSelectOption{
		{Value: "path", Label: i18n.T(loc, "funnels.typePath"), Selected: stepType == "path"},
		{Value: "event", Label: i18n.T(loc, "funnels.typeEvent"), Selected: stepType == "event"},
	}
	data.AttrStepValue = stepValue
	data.AttrResult = res
	return nil
}

func (h *handler) populateUTMReport(
	r *http.Request,
	p domain.Principal,
	loc string,
	filter store.AnalyticsFilter,
	data *websiteReportsPageData,
) error {
	specs := []struct {
		Type string
		Key  string
	}{
		{"utm_source", "utm.source"},
		{"utm_medium", "utm.medium"},
		{"utm_campaign", "utm.campaign"},
		{"utm_term", "utm.term"},
		{"utm_content", "utm.content"},
	}

	sections := make([]utmGroupSection, 0, len(specs))
	for _, sp := range specs {
		rows, err := h.d.Service.GetWebsiteUTMMetrics(r.Context(), p, sp.Type, filter)
		if err != nil {
			return err
		}
		sections = append(sections, utmGroupSection{
			Key:   sp.Type,
			Title: i18n.T(loc, sp.Key),
			Rows:  rows,
		})
	}
	data.UTMSections = sections
	return nil
}

func buildFloatCurrencyKPI(key, label, currency string, curr, prev float64, showCompare bool, subLabel string) kpiCardData {
	delta := ""
	cls := "neutral"
	if showCompare {
		if prev == 0 {
			if curr > 0 {
				delta = "+100.0%"
				cls = "up"
			} else {
				delta = "0.0%"
			}
		} else {
			pct := ((curr - prev) / math.Abs(prev)) * 100.0
			if math.Abs(pct) < 0.05 {
				delta = "0.0%"
			} else if pct > 0 {
				delta = fmt.Sprintf("+%.1f%%", pct)
				cls = "up"
			} else {
				delta = fmt.Sprintf("%.1f%%", pct)
				cls = "down"
			}
		}
	}
	return kpiCardData{
		Key:      key,
		Label:    label,
		Value:    formatCurrencyAmount(currency, curr),
		Delta:    delta,
		DeltaCls: cls,
		SubLabel: subLabel,
	}
}

func (h *handler) populateRevenueReport(
	r *http.Request,
	p domain.Principal,
	loc string,
	params parsedAnalyticsParams,
	filter store.AnalyticsFilter,
	data *websiteReportsPageData,
) error {
	cur := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("currency")))
	if cur == "" || len(cur) > 10 {
		cur = "USD"
	}

	stats, err := h.d.Service.GetRevenueStats(r.Context(), p, cur, filter)
	if err != nil {
		return err
	}
	countries, err := h.d.Service.GetRevenueMetrics(r.Context(), p, cur, "country", filter)
	if err != nil {
		return err
	}
	channels, err := h.d.Service.GetRevenueMetrics(r.Context(), p, cur, "channel", filter)
	if err != nil {
		return err
	}
	referrers, err := h.d.Service.GetRevenueMetrics(r.Context(), p, cur, "referrer", filter)
	if err != nil {
		return err
	}

	showCmp := params.Compare != ""
	subLabel := comparisonSubLabel(loc, params.Compare)

	kpis := []kpiCardData{
		buildFloatCurrencyKPI("sum", i18n.T(loc, "revenue.total"), cur, stats.Sum, stats.Comparison.Sum, showCmp, subLabel),
		buildFloatCurrencyKPI("average", i18n.T(loc, "revenue.average"), cur, stats.Average, stats.Comparison.Average, showCmp, subLabel),
		buildFloatCurrencyKPI("arpu", i18n.T(loc, "revenue.arpu"), cur, stats.ARPU, stats.Comparison.ARPU, showCmp, subLabel),
		buildCountKPI("count", i18n.T(loc, "revenue.transactions"), stats.Count, stats.Comparison.Count, showCmp, true, subLabel),
		buildCountKPI("unique", i18n.T(loc, "revenue.uniqueBuyers"), stats.UniqueCount, stats.Comparison.UniqueCount, showCmp, true, subLabel),
	}

	baseCurrencies := []string{"USD", "EUR", "GBP", "JPY", "CAD", "AUD"}
	curOpts := make([]reportSelectOption, 0, len(baseCurrencies)+1)
	seenCur := false
	for _, c := range baseCurrencies {
		if c == cur {
			seenCur = true
		}
		curOpts = append(curOpts, reportSelectOption{Value: c, Label: c, Selected: c == cur})
	}
	if !seenCur {
		curOpts = append(curOpts, reportSelectOption{Value: cur, Label: cur, Selected: true})
	}

	data.RevCurrency = cur
	data.RevCurrencyOpts = curOpts
	data.RevKPIs = kpis
	data.RevCountries = countries
	data.RevChannels = channels
	data.RevReferrers = referrers
	return nil
}

func (h *handler) populatePerformanceReport(
	r *http.Request,
	p domain.Principal,
	loc string,
	params parsedAnalyticsParams,
	websiteID uuid.UUID,
	filter store.AnalyticsFilter,
	data *websiteReportsPageData,
) error {
	q := r.URL.Query()
	metric := strings.ToLower(strings.TrimSpace(q.Get("metric")))
	if !store.IsValidPerformanceMetric(metric) {
		metric = "lcp"
	}
	dim := strings.TrimSpace(q.Get("metricType"))
	if !store.IsValidPerformanceMetricType(dim) {
		dim = "path"
	}

	stats, err := h.d.Service.GetPerformanceStats(r.Context(), p, metric, filter)
	if err != nil {
		return err
	}
	rows, err := h.d.Service.GetPerformanceMetrics(r.Context(), p, metric, dim, filter)
	if err != nil {
		return err
	}

	basePath := "/websites/" + websiteID.String() + "/reports"
	vitalSpecs := []struct {
		Key   string
		Label string
		Vals  domain.VitalPercentiles
	}{
		{"lcp", "LCP", stats.LCP},
		{"inp", "INP", stats.INP},
		{"cls", "CLS", stats.CLS},
		{"fcp", "FCP", stats.FCP},
		{"ttfb", "TTFB", stats.TTFB},
	}

	cards := make([]vitalCardView, 0, len(vitalSpecs))
	metricOpts := make([]reportSelectOption, 0, len(vitalSpecs))
	for _, sp := range vitalSpecs {
		rCls := "vital-neutral"
		rLbl := ""
		if stats.Count > 0 {
			var lblKey string
			rCls, lblKey = BuildWebVitalsRatingHelper(sp.Key, sp.Vals.P75)
			if lblKey != "" {
				rLbl = i18n.T(loc, lblKey)
			}
		}
		href := params.buildURL(basePath, func(v *url.Values) {
			v.Del("compare")
			v.Set("report", reportKindPerformance)
			v.Set("metric", sp.Key)
			v.Set("metricType", dim)
		})
		cards = append(cards, vitalCardView{
			Key:         sp.Key,
			Label:       sp.Label,
			P50:         formatVitalMetric(sp.Key, sp.Vals.P50),
			P75:         formatVitalMetric(sp.Key, sp.Vals.P75),
			P95:         formatVitalMetric(sp.Key, sp.Vals.P95),
			RatingClass: rCls,
			RatingLabel: rLbl,
			Href:        href,
			Active:      metric == sp.Key,
		})
		metricOpts = append(metricOpts, reportSelectOption{
			Value:    sp.Key,
			Label:    sp.Label,
			Selected: metric == sp.Key,
		})
	}

	dimSpecs := []struct {
		Val string
		Key string
	}{
		{"path", "analytics.breakdown.pages"},
		{"title", "analytics.field.title"},
		{"device", "analytics.breakdown.devices"},
		{"browser", "analytics.breakdown.browsers"},
	}
	dimOpts := make([]reportSelectOption, 0, len(dimSpecs))
	for _, sp := range dimSpecs {
		dimOpts = append(dimOpts, reportSelectOption{
			Value:    sp.Val,
			Label:    i18n.T(loc, sp.Key),
			Selected: dim == sp.Val,
		})
	}

	perfRows := make([]perfMetricRowView, 0, len(rows))
	for _, row := range rows {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			name = "-"
		}
		rCls, lblKey := BuildWebVitalsRatingHelper(metric, row.P75)
		rLbl := ""
		if lblKey != "" {
			rLbl = i18n.T(loc, lblKey)
		}
		perfRows = append(perfRows, perfMetricRowView{
			Name:        name,
			P50:         formatVitalMetric(metric, row.P50),
			P75:         formatVitalMetric(metric, row.P75),
			P95:         formatVitalMetric(metric, row.P95),
			Count:       row.Count,
			RatingClass: rCls,
			RatingLabel: rLbl,
		})
	}

	data.PerfMetric = metric
	data.PerfMetricOpts = metricOpts
	data.PerfDim = dim
	data.PerfDimOpts = dimOpts
	data.PerfCount = stats.Count
	data.PerfCards = cards
	data.PerfRows = perfRows
	return nil
}

func (h *handler) handleWebsiteReportsFunnelCreate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)

	name := strings.TrimSpace(r.FormValue("name"))
	desc := strings.TrimSpace(r.FormValue("description"))
	winRaw := strings.TrimSpace(r.FormValue("window"))
	winMin := 30
	if winRaw != "" {
		parsedWin, convErr := strconv.Atoi(winRaw)
		if convErr != nil {
			winMin = 0
		} else {
			winMin = parsedWin
		}
	}
	strict := parseCheckbox(r.FormValue("strict"))

	stepTypes := r.Form["stepType"]
	stepValues := r.Form["stepValue"]
	nSteps := max(len(stepTypes), len(stepValues))
	steps := make([]domain.FunnelStep, 0, nSteps)
	formSteps := make([]funnelStepInput, 0, max(2, nSteps))
	for i := 0; i < nSteps; i++ {
		stType := "path"
		if i < len(stepTypes) && strings.TrimSpace(stepTypes[i]) == "event" {
			stType = "event"
		}
		stVal := ""
		if i < len(stepValues) {
			stVal = strings.TrimSpace(stepValues[i])
		}
		formSteps = append(formSteps, funnelStepInput{Type: stType, Value: stVal})
		if stVal != "" {
			steps = append(steps, domain.FunnelStep{
				Type:  stType,
				Value: stVal,
			})
		}
	}

	params := domain.FunnelParameters{
		Window: winMin,
		Strict: strict,
		Steps:  steps,
	}

	created, err := h.d.Service.CreateFunnel(r.Context(), p, websiteID, name, desc, params)
	if err != nil {
		if h.handleReportMutationError(w, r, p, err) {
			return
		}
		h.renderWebsiteReportsPage(w, r, p, websiteID, httpStatusForServiceErr(err), websiteReportsPageData{
			ActiveReport:     reportKindFunnels,
			ErrorMessage:     friendlyServiceErr(loc, err),
			FunnelFormName:   name,
			FunnelFormDesc:   desc,
			FunnelFormWindow: winMin,
			FunnelFormStrict: strict,
			FunnelFormSteps:  formSteps,
		})
		return
	}

	http.Redirect(w, r, "/websites/"+websiteID.String()+"/reports?report=funnels&funnelId="+created.ID.String()+"&notice=funnel_created", http.StatusSeeOther)
}

func (h *handler) handleWebsiteReportsFunnelDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	funnelID, err := uuid.Parse(r.PathValue("funnelId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	if err := h.d.Service.DeleteFunnel(r.Context(), p, websiteID, funnelID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	http.Redirect(w, r, "/websites/"+websiteID.String()+"/reports?report=funnels&notice=funnel_deleted", http.StatusSeeOther)
}

func (h *handler) handleWebsiteReportsGoalCreate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)

	name := strings.TrimSpace(r.FormValue("name"))
	desc := strings.TrimSpace(r.FormValue("description"))
	goalType := strings.TrimSpace(r.FormValue("type"))
	if goalType != "event" {
		goalType = "path"
	}
	goalVal := strings.TrimSpace(r.FormValue("value"))

	created, err := h.d.Service.CreateGoal(r.Context(), p, websiteID, name, desc, domain.GoalParameters{
		Type:  goalType,
		Value: goalVal,
	})
	if err != nil {
		if h.handleReportMutationError(w, r, p, err) {
			return
		}
		h.renderWebsiteReportsPage(w, r, p, websiteID, httpStatusForServiceErr(err), websiteReportsPageData{
			ActiveReport:  reportKindGoals,
			ErrorMessage:  friendlyServiceErr(loc, err),
			GoalFormName:  name,
			GoalFormDesc:  desc,
			GoalFormType:  goalType,
			GoalFormValue: goalVal,
		})
		return
	}

	http.Redirect(w, r, "/websites/"+websiteID.String()+"/reports?report=goals&goalId="+created.ID.String()+"&notice=goal_created", http.StatusSeeOther)
}

func (h *handler) handleWebsiteReportsGoalDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	goalID, err := uuid.Parse(r.PathValue("goalId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	if err := h.d.Service.DeleteGoal(r.Context(), p, websiteID, goalID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	http.Redirect(w, r, "/websites/"+websiteID.String()+"/reports?report=goals&notice=goal_deleted", http.StatusSeeOther)
}

func (h *handler) handleReportMutationError(w http.ResponseWriter, r *http.Request, p domain.Principal, err error) bool {
	if errors.Is(err, domain.ErrNotFound) {
		NotFoundHandler(w, r)
		return true
	}
	if errors.Is(err, domain.ErrForbidden) {
		h.renderForbidden(w, r, p)
		return true
	}
	return false
}
