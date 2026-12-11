package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/export"
	"github.com/crueber/fathom/internal/i18n"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type websiteSubTab struct {
	Key    string
	Label  string
	Href   string
	Active bool
}

type rangeOption struct {
	Key    string
	Label  string
	Href   string
	Active bool
}

type compareOption struct {
	Key      string
	Label    string
	Selected bool
}

type chartModeOption struct {
	Key    string
	Label  string
	Href   string
	Active bool
}

type activeFilterChip struct {
	Kind          string // "filter", "segment", "cohort", "excludeBounce"
	Field         string
	FieldLabel    string
	Operator      string
	OperatorLabel string
	Value         string
	RemoveHref    string
}

type filterFieldOption struct {
	Value string
	Label string
}

type kpiCardData struct {
	Key      string
	Label    string
	Value    string
	Delta    string
	DeltaCls string // "up", "down", "neutral"
	SubLabel string
}

type breakdownTabItem struct {
	Key    string
	Label  string
	Href   string
	Active bool
}

type breakdownRowData struct {
	Label      string
	IsLTRToken bool
	Visitors   int64
	Pageviews  int64
	SharePct   float64
	FilterHref string
}

type websiteOverviewPageData struct {
	chromeData
	Site            SiteItem
	Item            SiteItem
	Website         domain.Website
	SubTabs         []websiteSubTab
	ActiveVisitors  int64
	Range           string
	Compare         string
	Unit            string
	Timezone        string
	ChartMode       string
	BreakdownTab    string
	MatchMode       string
	ExcludeBounce   bool
	SelectedSegment string
	SelectedCohort  string
	Ranges          []rangeOption
	CompareOptions  []compareOption
	ChartModes      []chartModeOption
	ActiveFilters   []activeFilterChip
	RawFilters      []store.FilterPredicate
	FilterFields    []filterFieldOption
	FilterOps       []filterFieldOption
	Segments        []domain.Segment
	Cohorts         []domain.Cohort
	ResetHref       string
	ExportHref      string
	KPIs            []kpiCardData
	TrajectorySVG   template.HTML
	TrajectoryJSON  string
	WorldMapSVG     template.HTML
	BreakdownTabs   []breakdownTabItem
	BreakdownRows   []breakdownRowData
	MaxBreakdown    int64
	Annotations     []domain.Annotation
	BaseURL         string
	ScriptURL       string
	TransferOptions []TransferOption
	FlashMessage    string
	ErrorMessage    string
}

type realtimeTopRow struct {
	Label      string `json:"label"`
	Count      int64  `json:"count"`
	IsLTRToken bool   `json:"isLTRToken"`
}

type realtimeFeedRow struct {
	TimeAgo     string `json:"timeAgo"`
	Type        string `json:"type"`
	TypeLabel   string `json:"typeLabel"`
	PillClass   string `json:"pillClass"`
	EventName   string `json:"eventName"`
	Path        string `json:"path"`
	Country     string `json:"country"`
	CountryName string `json:"countryName"`
	Client      string `json:"client"`
}

type websiteRealtimePageData struct {
	chromeData
	Site          SiteItem
	Item          SiteItem
	Website       domain.Website
	SubTabs       []websiteSubTab
	ActiveCount   int64
	Totals        domain.RealtimeTotals
	SparklineSVG  template.HTML
	SparklineJSON string
	TopPages      []realtimeTopRow
	TopReferrers  []realtimeTopRow
	TopCountries  []realtimeTopRow
	Feed          []realtimeFeedRow
	MaxTopPages   int64
	MaxTopRefs    int64
	MaxTopCtry    int64
	PollingURL    string
}

type segmentViewItem struct {
	domain.Segment
	ApplyHref string
}

type cohortViewItem struct {
	domain.Cohort
	ApplyHref string
}

type websiteSegmentsPageData struct {
	chromeData
	Site         SiteItem
	Item         SiteItem
	Website      domain.Website
	SubTabs      []websiteSubTab
	Segments     []segmentViewItem
	Cohorts      []cohortViewItem
	SearchQuery  string
	FilterFields []filterFieldOption
	FilterOps    []filterFieldOption
	FormKind     string
	FormName     string
	FormMatch    string
	FormField    string
	FormOp       string
	FormVal      string
	FormRange    string
	FormAction   string
	FormActVal   string
	FlashMessage string
	ErrorMessage string
}

type websiteAnnotationsPageData struct {
	chromeData
	Site         SiteItem
	Item         SiteItem
	Website      domain.Website
	SubTabs      []websiteSubTab
	Annotations  []domain.Annotation
	SearchQuery  string
	Timezone     string
	FormDate     string
	FormAllDay   bool
	FormTitle    string
	FormDesc     string
	FlashMessage string
	ErrorMessage string
}

type websiteSettingsPageData struct {
	chromeData
	Site                 SiteItem
	Item                 SiteItem
	Website              domain.Website
	SubTabs              []websiteSubTab
	BaseURL              string
	ScriptURL            string
	RecorderScriptURL    string
	RecorderEnabled      bool
	ReplayConfig         domain.ReplayConfig
	SampleRatePct        string
	HeatmapSampleRatePct string
	MCPEnabled           bool
	MCPEndpointURL       string
	TransferOptions      []TransferOption
	FlashMessage         string
	ErrorMessage         string
}

type parsedAnalyticsParams struct {
	Range         string
	Compare       string
	Unit          string
	Timezone      string
	TZLoc         *time.Location
	ChartMode     string
	BreakdownTab  string
	MetricType    string
	Match         string
	ExcludeBounce bool
	SegmentID     *uuid.UUID
	CohortID      *uuid.UUID
	Predicates    []store.FilterPredicate
	StartAt       time.Time
	EndAt         time.Time
}

var breakdownSpecList = []struct {
	Tab        string
	MetricType string
	I18nKey    string
}{
	{Tab: "pages", MetricType: "path", I18nKey: "analytics.breakdown.pages"},
	{Tab: "entry", MetricType: "entry", I18nKey: "analytics.breakdown.entry"},
	{Tab: "exit", MetricType: "exit", I18nKey: "analytics.breakdown.exit"},
	{Tab: "referrers", MetricType: "referrer", I18nKey: "analytics.breakdown.referrers"},
	{Tab: "channels", MetricType: "channel", I18nKey: "analytics.breakdown.channels"},
	{Tab: "browsers", MetricType: "browser", I18nKey: "analytics.breakdown.browsers"},
	{Tab: "os", MetricType: "os", I18nKey: "analytics.breakdown.os"},
	{Tab: "devices", MetricType: "device", I18nKey: "analytics.breakdown.devices"},
	{Tab: "countries", MetricType: "country", I18nKey: "analytics.breakdown.countries"},
	{Tab: "languages", MetricType: "language", I18nKey: "analytics.breakdown.languages"},
	{Tab: "screens", MetricType: "screen", I18nKey: "analytics.breakdown.screens"},
	{Tab: "hostnames", MetricType: "hostname", I18nKey: "analytics.breakdown.hostnames"},
	{Tab: "events", MetricType: "event", I18nKey: "analytics.breakdown.events"},
	{Tab: "utm", MetricType: "utmSource", I18nKey: "analytics.breakdown.utm"},
}

var shorthandFilterFields = []string{
	"country", "device", "browser", "os", "path", "referrer", "event", "language", "hostname", "utmSource", "region", "city",
}

func (h *handler) loadWebsiteContext(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	websiteID uuid.UUID,
) (domain.AccessibleWebsite, SiteItem, string, chromeData, bool) {
	aw, err := h.d.Service.GetWebsite(r.Context(), p, websiteID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return domain.AccessibleWebsite{}, SiteItem{}, "", chromeData{}, false
	}

	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	allSites, err := h.buildSiteItems(r.Context(), p, loc)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return domain.AccessibleWebsite{}, SiteItem{}, "", chromeData{}, false
	}

	var current SiteItem
	found := false
	for _, s := range allSites {
		if s.Website.ID == aw.Website.ID {
			current = s
			found = true
			break
		}
	}
	if !found {
		wsKey := "ws-teal"
		if aw.WorkspaceType == "personal" {
			wsKey = "ws-personal"
		}
		current = toSiteItem(aw, loc, wsKey)
	}

	chrome, err := h.buildChromeFromSites(r, p, loc, "site", current.Website.Domain, true, &current, allSites)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return domain.AccessibleWebsite{}, SiteItem{}, "", chromeData{}, false
	}

	return aw, current, loc, chrome, true
}

func buildWebsiteSubTabs(loc string, websiteID uuid.UUID, active string) []websiteSubTab {
	base := "/websites/" + websiteID.String()
	return []websiteSubTab{
		{Key: "overview", Label: i18n.T(loc, "tabs.overview"), Href: base, Active: active == "overview"},
		{Key: "realtime", Label: i18n.T(loc, "tabs.realtime"), Href: base + "/realtime", Active: active == "realtime"},
		{Key: "events", Label: i18n.T(loc, "tabs.events"), Href: base + "/events", Active: active == "events"},
		{Key: "sessions", Label: i18n.T(loc, "tabs.sessions"), Href: base + "/sessions", Active: active == "sessions"},
		{Key: "reports", Label: i18n.T(loc, "tabs.reports"), Href: base + "/reports", Active: active == "reports"},
		{Key: "replays", Label: i18n.T(loc, "tabs.replays"), Href: base + "/replays", Active: active == "replays"},
		{Key: "heatmaps", Label: i18n.T(loc, "tabs.heatmaps"), Href: base + "/heatmaps", Active: active == "heatmaps"},
		{Key: "errors", Label: i18n.T(loc, "tabs.errors"), Href: base + "/errors", Active: active == "errors"},
		{Key: "segments", Label: i18n.T(loc, "tabs.segments"), Href: base + "/segments", Active: active == "segments"},
		{Key: "annotations", Label: i18n.T(loc, "tabs.annotations"), Href: base + "/annotations", Active: active == "annotations"},
		{Key: "shares", Label: i18n.T(loc, "tabs.shares"), Href: base + "/shares", Active: active == "shares"},
		{Key: "settings", Label: i18n.T(loc, "tabs.settings"), Href: base + "/settings", Active: active == "settings"},
	}
}

func parseAnalyticsQuery(r *http.Request) parsedAnalyticsParams {
	q := r.URL.Query()
	tzName, tzLoc := store.ValidateTimezone(strings.TrimSpace(q.Get("tz")))

	rangeKey := strings.TrimSpace(q.Get("range"))
	switch rangeKey {
	case "24h", "7d", "30d", "90d":
	default:
		rangeKey = "30d"
	}

	now := time.Now().UTC()
	startAt, endAt, ok := store.ParsePeriod(rangeKey, now, tzLoc)
	if !ok {
		rangeKey = "30d"
		startAt, endAt, _ = store.ParsePeriod(rangeKey, now, tzLoc)
	}

	defaultUnit := store.UnitDay
	if rangeKey == "24h" {
		defaultUnit = store.UnitHour
	}
	reqUnit := strings.TrimSpace(q.Get("unit"))
	if reqUnit == "" {
		reqUnit = defaultUnit
	}
	unit := store.ResolveUnit(startAt, endAt, reqUnit)

	compare := strings.TrimSpace(q.Get("compare"))
	if compare == "" && !q.Has("compare") {
		compare = "prev"
	} else if compare == "off" || compare == "none" {
		compare = ""
	} else if compare != "prev" && compare != "yoy" {
		compare = ""
	}

	chartMode := strings.TrimSpace(q.Get("chart"))
	if chartMode != "pageviews" {
		chartMode = "visitors"
	}

	tab := strings.TrimSpace(q.Get("tab"))
	metricType := "path"
	matchedTab := false
	for _, spec := range breakdownSpecList {
		if spec.Tab == tab {
			metricType = spec.MetricType
			matchedTab = true
			break
		}
	}
	if !matchedTab {
		tab = "pages"
	}

	matchMode := strings.TrimSpace(q.Get("match"))
	if matchMode != "any" {
		matchMode = "all"
	}

	excludeBounce := parseCheckbox(q.Get("excludeBounce"))

	var segID, cohID *uuid.UUID
	if rawSeg := strings.TrimSpace(q.Get("segmentId")); rawSeg != "" {
		if parsed, err := uuid.Parse(rawSeg); err == nil {
			segID = &parsed
		}
	}
	if rawCoh := strings.TrimSpace(q.Get("cohortId")); rawCoh != "" {
		if parsed, err := uuid.Parse(rawCoh); err == nil {
			cohID = &parsed
		}
	}

	var preds []store.FilterPredicate
	for _, raw := range q["filter"] {
		parts := strings.SplitN(raw, ":", 3)
		if len(parts) != 3 {
			continue
		}
		field := strings.TrimSpace(parts[0])
		op := store.FilterOperator(strings.TrimSpace(parts[1]))
		val := strings.TrimSpace(parts[2])
		if store.IsValidFilterField(field) && isAllowedAnalyticsColumnOp(op) && (val != "" || op == store.OpSet || op == store.OpNotSet) {
			preds = append(preds, store.FilterPredicate{Field: field, Operator: op, Value: val})
		}
	}

	for _, field := range shorthandFilterFields {
		val := strings.TrimSpace(q.Get(field))
		if val != "" {
			preds = append(preds, store.FilterPredicate{
				Field:    field,
				Operator: store.OpEq,
				Value:    val,
			})
		}
	}

	addField := strings.TrimSpace(q.Get("add_field"))
	addOp := store.FilterOperator(strings.TrimSpace(q.Get("add_op")))
	if addOp == "" {
		addOp = store.OpEq
	}
	addVal := strings.TrimSpace(q.Get("add_val"))
	if store.IsValidFilterField(addField) && isAllowedAnalyticsColumnOp(addOp) && (addVal != "" || addOp == store.OpSet || addOp == store.OpNotSet) {
		preds = append(preds, store.FilterPredicate{
			Field:    addField,
			Operator: addOp,
			Value:    addVal,
		})
	}

	// Deduplicate predicates while preserving order.
	seenPred := make(map[string]bool, len(preds))
	deduped := make([]store.FilterPredicate, 0, len(preds))
	for _, pr := range preds {
		key := pr.Field + ":" + string(pr.Operator) + ":" + pr.Value
		if !seenPred[key] {
			seenPred[key] = true
			deduped = append(deduped, pr)
		}
	}

	return parsedAnalyticsParams{
		Range:         rangeKey,
		Compare:       compare,
		Unit:          unit,
		Timezone:      tzName,
		TZLoc:         tzLoc,
		ChartMode:     chartMode,
		BreakdownTab:  tab,
		MetricType:    metricType,
		Match:         matchMode,
		ExcludeBounce: excludeBounce,
		SegmentID:     segID,
		CohortID:      cohID,
		Predicates:    deduped,
		StartAt:       startAt,
		EndAt:         endAt,
	}
}

func (p parsedAnalyticsParams) toFilter(websiteID uuid.UUID) store.AnalyticsFilter {
	match := ""
	if p.Match == "any" {
		match = "any"
	}
	return store.AnalyticsFilter{
		WebsiteID:     websiteID,
		StartAt:       p.StartAt,
		EndAt:         p.EndAt,
		Timezone:      p.Timezone,
		Unit:          p.Unit,
		Compare:       p.Compare,
		ExcludeBounce: p.ExcludeBounce,
		Match:         match,
		Predicates:    p.Predicates,
		SegmentID:     p.SegmentID,
		CohortID:      p.CohortID,
	}
}

func (p parsedAnalyticsParams) buildURL(basePath string, override func(*url.Values)) string {
	v := url.Values{}
	if p.Range != "" {
		v.Set("range", p.Range)
	}
	if p.Compare == "" {
		v.Set("compare", "off")
	} else {
		v.Set("compare", p.Compare)
	}
	if p.ChartMode != "" && p.ChartMode != "visitors" {
		v.Set("chart", p.ChartMode)
	}
	if p.BreakdownTab != "" && p.BreakdownTab != "pages" {
		v.Set("tab", p.BreakdownTab)
	}
	if p.Match == "any" {
		v.Set("match", "any")
	}
	if p.ExcludeBounce {
		v.Set("excludeBounce", "1")
	}
	if p.SegmentID != nil {
		v.Set("segmentId", p.SegmentID.String())
	}
	if p.CohortID != nil {
		v.Set("cohortId", p.CohortID.String())
	}
	if p.Timezone != "" && p.Timezone != "UTC" {
		v.Set("tz", p.Timezone)
	}
	for _, f := range p.Predicates {
		v.Add("filter", f.Field+":"+string(f.Operator)+":"+f.Value)
	}
	if override != nil {
		override(&v)
	}
	enc := v.Encode()
	if enc == "" {
		return basePath
	}
	return basePath + "?" + enc
}

func buildRangeResetHref(basePath string, params parsedAnalyticsParams) string {
	v := url.Values{}
	v.Set("range", params.Range)
	if params.Timezone != "" && params.Timezone != "UTC" {
		v.Set("tz", params.Timezone)
	}
	return basePath + "?" + v.Encode()
}

func analyticsFilterFields(loc string) []filterFieldOption {
	return []filterFieldOption{
		{Value: "country", Label: i18n.T(loc, "analytics.breakdown.countries")},
		{Value: "region", Label: i18n.T(loc, "analytics.field.region")},
		{Value: "city", Label: i18n.T(loc, "analytics.field.city")},
		{Value: "path", Label: i18n.T(loc, "analytics.breakdown.pages")},
		{Value: "entry", Label: i18n.T(loc, "analytics.breakdown.entry")},
		{Value: "exit", Label: i18n.T(loc, "analytics.breakdown.exit")},
		{Value: "referrer", Label: i18n.T(loc, "analytics.breakdown.referrers")},
		{Value: "domain", Label: i18n.T(loc, "analytics.field.domain")},
		{Value: "hostname", Label: i18n.T(loc, "analytics.breakdown.hostnames")},
		{Value: "title", Label: i18n.T(loc, "analytics.field.title")},
		{Value: "query", Label: i18n.T(loc, "analytics.field.query")},
		{Value: "event", Label: i18n.T(loc, "analytics.breakdown.events")},
		{Value: "eventType", Label: i18n.T(loc, "analytics.field.eventType")},
		{Value: "tag", Label: i18n.T(loc, "analytics.field.tag")},
		{Value: "browser", Label: i18n.T(loc, "analytics.breakdown.browsers")},
		{Value: "os", Label: i18n.T(loc, "analytics.breakdown.os")},
		{Value: "device", Label: i18n.T(loc, "analytics.breakdown.devices")},
		{Value: "screen", Label: i18n.T(loc, "analytics.breakdown.screens")},
		{Value: "language", Label: i18n.T(loc, "analytics.breakdown.languages")},
		{Value: "utmSource", Label: i18n.T(loc, "analytics.field.utmSource")},
		{Value: "utmMedium", Label: i18n.T(loc, "analytics.field.utmMedium")},
		{Value: "utmCampaign", Label: i18n.T(loc, "analytics.field.utmCampaign")},
		{Value: "utmContent", Label: i18n.T(loc, "analytics.field.utmContent")},
		{Value: "utmTerm", Label: i18n.T(loc, "analytics.field.utmTerm")},
		{Value: "distinctId", Label: i18n.T(loc, "analytics.field.distinctId")},
	}
}

func analyticsFilterOps(loc string) []filterFieldOption {
	return []filterFieldOption{
		{Value: "eq", Label: i18n.T(loc, "analytics.op.eq")},
		{Value: "neq", Label: i18n.T(loc, "analytics.op.neq")},
		{Value: "c", Label: i18n.T(loc, "analytics.op.c")},
		{Value: "dnc", Label: i18n.T(loc, "analytics.op.dnc")},
		{Value: "sw", Label: i18n.T(loc, "analytics.op.sw")},
		{Value: "ew", Label: i18n.T(loc, "analytics.op.ew")},
		{Value: "re", Label: i18n.T(loc, "analytics.op.re")},
		{Value: "nre", Label: i18n.T(loc, "analytics.op.nre")},
		{Value: "s", Label: i18n.T(loc, "analytics.op.s")},
		{Value: "ns", Label: i18n.T(loc, "analytics.op.ns")},
	}
}

func isAllowedAnalyticsColumnOp(op store.FilterOperator) bool {
	switch op {
	case store.OpEq, store.OpNeq, store.OpContains, store.OpNotContains,
		store.OpStartsWith, store.OpEndsWith, store.OpRegex, store.OpNotRegex,
		store.OpSet, store.OpNotSet:
		return true
	default:
		return false
	}
}

func filterFieldLabel(loc, field string) string {
	for _, opt := range analyticsFilterFields(loc) {
		if opt.Value == field {
			return opt.Label
		}
	}
	return field
}

func filterOpLabel(loc, op string) string {
	key := "analytics.op." + op
	tr := i18n.T(loc, key)
	if tr != key {
		return tr
	}
	return op
}

func (h *handler) renderWebsiteDetailPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	websiteID uuid.UUID,
	status int,
	flashMsg, errMsg string,
) {
	aw, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	params := parseAnalyticsQuery(r)
	f := params.toFilter(websiteID)
	basePath := "/websites/" + websiteID.String()

	stats, err := h.d.Service.GetWebsiteStats(r.Context(), p, f)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	series, err := h.d.Service.GetWebsitePageviews(r.Context(), p, f)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	countryFilter := f
	countryFilter.Limit = 100
	countryRows, err := h.d.Service.GetWebsiteMetrics(r.Context(), p, "country", countryFilter)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	breakdownFilter := f
	breakdownFilter.Limit = 50
	expandedRows, err := h.d.Service.GetWebsiteExpandedMetrics(r.Context(), p, params.MetricType, breakdownFilter)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	activeVisitors, _ := h.d.Service.GetWebsiteActive(r.Context(), p, websiteID)
	annotations, _, _ := h.d.Service.ListAnnotations(r.Context(), p, websiteID, &f.StartAt, &f.EndAt, "", 1, 50)
	segments, _, _ := h.d.Service.ListSegments(r.Context(), p, websiteID, "", 1, 50)
	cohorts, _, _ := h.d.Service.ListCohorts(r.Context(), p, websiteID, "", 1, 50)

	// Build KPI cards
	bounceCurr := 0.0
	if stats.Visits > 0 {
		bounceCurr = (float64(stats.Bounces) / float64(stats.Visits)) * 100.0
	}
	bouncePrev := 0.0
	if stats.Comparison.Visits > 0 {
		bouncePrev = (float64(stats.Comparison.Bounces) / float64(stats.Comparison.Visits)) * 100.0
	}
	avgDurCurr := int64(0)
	if stats.Visits > 0 {
		avgDurCurr = stats.TotalTime / stats.Visits
	}
	avgDurPrev := int64(0)
	if stats.Comparison.Visits > 0 {
		avgDurPrev = stats.Comparison.TotalTime / stats.Comparison.Visits
	}

	subLabel := ""
	switch params.Compare {
	case "prev":
		subLabel = i18n.T(loc, "analytics.vsPrevious")
	case "yoy":
		subLabel = i18n.T(loc, "analytics.vsLastYear")
	}

	kpis := []kpiCardData{
		buildCountKPI("visitors", i18n.T(loc, "analytics.kpi.visitors"), stats.Visitors, stats.Comparison.Visitors, params.Compare != "", true, subLabel),
		buildCountKPI("visits", i18n.T(loc, "analytics.kpi.visits"), stats.Visits, stats.Comparison.Visits, params.Compare != "", true, subLabel),
		buildCountKPI("pageviews", i18n.T(loc, "analytics.kpi.pageviews"), stats.Pageviews, stats.Comparison.Pageviews, params.Compare != "", true, subLabel),
		buildFloatPctKPI("bounceRate", i18n.T(loc, "analytics.kpi.bounceRate"), bounceCurr, bouncePrev, params.Compare != "", false, subLabel),
		buildDurationKPI("avgDuration", i18n.T(loc, "analytics.kpi.avgDuration"), avgDurCurr, avgDurPrev, params.Compare != "", subLabel),
	}

	// World map counts + active country highlight
	countryCounts := make(map[string]int64, len(countryRows))
	for _, row := range countryRows {
		countryCounts[strings.ToUpper(strings.TrimSpace(row.X))] += row.Y
	}
	activeCountry := ""
	for _, pred := range params.Predicates {
		if pred.Field == "country" && pred.Operator == store.OpEq {
			activeCountry = pred.Value
			break
		}
	}
	worldMapSVG := BuildWorldMapSVG(loc, countryCounts, activeCountry)

	// Trajectory SVG + JSON tooltip data
	trajSVG, trajJSON := BuildTrajectorySVGInZone(loc, series, annotations, params.ChartMode, params.TZLoc)

	// Breakdown tabs & rows
	breakdownTabs := make([]breakdownTabItem, 0, len(breakdownSpecList))
	for _, spec := range breakdownSpecList {
		tabKey := spec.Tab
		breakdownTabs = append(breakdownTabs, breakdownTabItem{
			Key:    tabKey,
			Label:  i18n.T(loc, spec.I18nKey),
			Href:   params.buildURL(basePath, func(v *url.Values) { v.Set("tab", tabKey) }),
			Active: params.BreakdownTab == tabKey,
		})
	}

	var totalMetric int64
	var maxMetric int64
	for _, row := range expandedRows {
		totalMetric += row.Visitors
		if row.Visitors > maxMetric {
			maxMetric = row.Visitors
		}
	}
	if totalMetric == 0 {
		totalMetric = 1
	}

	breakdownRows := make([]breakdownRowData, 0, len(expandedRows))
	for _, row := range expandedRows {
		lbl := row.Name
		isLTR := true
		switch params.BreakdownTab {
		case "channels":
			key := "analytics.channel." + row.Name
			if tr := i18n.T(loc, key); tr != key {
				lbl = tr
				isLTR = false
			}
		case "countries":
			lbl = countryLabel(loc, row.Name)
			isLTR = false
		}
		share := (float64(row.Visitors) / float64(totalMetric)) * 100.0
		breakdownRows = append(breakdownRows, breakdownRowData{
			Label:      lbl,
			IsLTRToken: isLTR,
			Visitors:   row.Visitors,
			Pageviews:  row.Pageviews,
			SharePct:   share,
			FilterHref: buildBreakdownFilterHref(basePath, params, params.BreakdownTab, row.Name),
		})
	}

	// Range options
	ranges := []rangeOption{
		{Key: "24h", Label: i18n.T(loc, "analytics.range.24h"), Href: params.buildURL(basePath, func(v *url.Values) { v.Set("range", "24h") }), Active: params.Range == "24h"},
		{Key: "7d", Label: i18n.T(loc, "analytics.range.7d"), Href: params.buildURL(basePath, func(v *url.Values) { v.Set("range", "7d") }), Active: params.Range == "7d"},
		{Key: "30d", Label: i18n.T(loc, "analytics.range.30d"), Href: params.buildURL(basePath, func(v *url.Values) { v.Set("range", "30d") }), Active: params.Range == "30d"},
		{Key: "90d", Label: i18n.T(loc, "analytics.range.90d"), Href: params.buildURL(basePath, func(v *url.Values) { v.Set("range", "90d") }), Active: params.Range == "90d"},
	}

	compareOpts := []compareOption{
		{Key: "prev", Label: i18n.T(loc, "analytics.compare.prev"), Selected: params.Compare == "prev"},
		{Key: "yoy", Label: i18n.T(loc, "analytics.compare.yoy"), Selected: params.Compare == "yoy"},
		{Key: "off", Label: i18n.T(loc, "analytics.compare.off"), Selected: params.Compare == ""},
	}

	chartModes := []chartModeOption{
		{Key: "visitors", Label: i18n.T(loc, "analytics.chart.visitors"), Href: params.buildURL(basePath, func(v *url.Values) { v.Set("chart", "visitors") }), Active: params.ChartMode == "visitors"},
		{Key: "pageviews", Label: i18n.T(loc, "analytics.chart.pageviews"), Href: params.buildURL(basePath, func(v *url.Values) { v.Set("chart", "pageviews") }), Active: params.ChartMode == "pageviews"},
	}

	// Active filter chips with single-click remove URLs
	activeChips := make([]activeFilterChip, 0, len(params.Predicates)+3)
	for idx, pred := range params.Predicates {
		removeIdx := idx
		removeHref := params.buildURL(basePath, func(v *url.Values) {
			v.Del("filter")
			for i, fItem := range params.Predicates {
				if i != removeIdx {
					v.Add("filter", fItem.Field+":"+string(fItem.Operator)+":"+fItem.Value)
				}
			}
		})
		activeChips = append(activeChips, activeFilterChip{
			Kind:          "filter",
			Field:         pred.Field,
			FieldLabel:    filterFieldLabel(loc, pred.Field),
			Operator:      string(pred.Operator),
			OperatorLabel: filterOpLabel(loc, string(pred.Operator)),
			Value:         pred.Value,
			RemoveHref:    removeHref,
		})
	}
	if params.SegmentID != nil {
		segName := params.SegmentID.String()
		for _, seg := range segments {
			if seg.ID == *params.SegmentID {
				segName = seg.Name
				break
			}
		}
		activeChips = append(activeChips, activeFilterChip{
			Kind:       "segment",
			FieldLabel: i18n.T(loc, "analytics.filter.segment"),
			Value:      segName,
			RemoveHref: params.buildURL(basePath, func(v *url.Values) { v.Del("segmentId") }),
		})
	}
	if params.CohortID != nil {
		cohName := params.CohortID.String()
		for _, coh := range cohorts {
			if coh.ID == *params.CohortID {
				cohName = coh.Name
				break
			}
		}
		activeChips = append(activeChips, activeFilterChip{
			Kind:       "cohort",
			FieldLabel: i18n.T(loc, "analytics.filter.cohort"),
			Value:      cohName,
			RemoveHref: params.buildURL(basePath, func(v *url.Values) { v.Del("cohortId") }),
		})
	}
	if params.ExcludeBounce {
		activeChips = append(activeChips, activeFilterChip{
			Kind:       "excludeBounce",
			FieldLabel: i18n.T(loc, "analytics.filter.excludeBounce"),
			Value:      "✓",
			RemoveHref: params.buildURL(basePath, func(v *url.Values) { v.Del("excludeBounce") }),
		})
	}

	selSeg := ""
	if params.SegmentID != nil {
		selSeg = params.SegmentID.String()
	}
	selCoh := ""
	if params.CohortID != nil {
		selCoh = params.CohortID.String()
	}

	baseURL := strings.TrimRight(h.d.Config.BaseURL, "/")
	if baseURL == "" {
		baseURL = "http://localhost:8080"
	}
	scriptURL := buildTrackerScriptURL(baseURL, h.d.Config.TrackerScriptNames)
	var transferOpts []TransferOption
	if current.CanManage {
		transferOpts = h.buildTransferOptions(r.Context(), p, loc, aw.Website)
	}

	data := websiteOverviewPageData{
		chromeData:      chrome,
		Site:            current,
		Item:            current,
		Website:         current.Website,
		SubTabs:         buildWebsiteSubTabs(loc, websiteID, "overview"),
		ActiveVisitors:  activeVisitors,
		Range:           params.Range,
		Compare:         params.Compare,
		Unit:            params.Unit,
		Timezone:        params.Timezone,
		ChartMode:       params.ChartMode,
		BreakdownTab:    params.BreakdownTab,
		MatchMode:       params.Match,
		ExcludeBounce:   params.ExcludeBounce,
		SelectedSegment: selSeg,
		SelectedCohort:  selCoh,
		Ranges:          ranges,
		CompareOptions:  compareOpts,
		ChartModes:      chartModes,
		ActiveFilters:   activeChips,
		RawFilters:      params.Predicates,
		FilterFields:    analyticsFilterFields(loc),
		FilterOps:       analyticsFilterOps(loc),
		Segments:        segments,
		Cohorts:         cohorts,
		ResetHref:       buildRangeResetHref(basePath, params),
		ExportHref:      params.buildURL(basePath+"/export", nil),
		KPIs:            kpis,
		TrajectorySVG:   trajSVG,
		TrajectoryJSON:  trajJSON,
		WorldMapSVG:     worldMapSVG,
		BreakdownTabs:   breakdownTabs,
		BreakdownRows:   breakdownRows,
		MaxBreakdown:    maxMetric,
		Annotations:     annotations,
		BaseURL:         baseURL,
		ScriptURL:       scriptURL,
		TransferOptions: transferOpts,
		FlashMessage:    flashMsg,
		ErrorMessage:    errMsg,
	}
	renderPage(w, status, "website_detail", data)
}

func buildBreakdownFilterHref(basePath string, params parsedAnalyticsParams, tab, rawVal string) string {
	var field string
	switch tab {
	case "pages":
		field = "path"
	case "referrers":
		field = "referrer"
	case "browsers":
		field = "browser"
	case "os":
		field = "os"
	case "devices":
		field = "device"
	case "countries":
		field = "country"
	case "languages":
		field = "language"
	case "hostnames":
		field = "hostname"
	case "events":
		field = "event"
	case "utm":
		field = "utmSource"
	default:
		return ""
	}
	if strings.TrimSpace(rawVal) == "" {
		return ""
	}
	return params.buildURL(basePath, func(v *url.Values) {
		v.Del("filter")
		exists := false
		for _, pr := range params.Predicates {
			if pr.Field == field && pr.Operator == store.OpEq && pr.Value == rawVal {
				exists = true
				continue
			}
			v.Add("filter", pr.Field+":"+string(pr.Operator)+":"+pr.Value)
		}
		if !exists {
			v.Add("filter", field+":eq:"+rawVal)
		}
	})
}

func buildCountKPI(key, label string, curr, prev int64, showCompare, goodUp bool, subLabel string) kpiCardData {
	delta := ""
	cls := "neutral"
	if showCompare {
		delta = formatDeltaInt64(curr, prev)
		if prev == 0 && curr == 0 {
			cls = "neutral"
		} else {
			isUp := curr >= prev
			if (isUp && goodUp) || (!isUp && !goodUp) {
				cls = "up"
			} else {
				cls = "down"
			}
		}
	}
	return kpiCardData{
		Key:      key,
		Label:    label,
		Value:    formatInt64(curr),
		Delta:    delta,
		DeltaCls: cls,
		SubLabel: subLabel,
	}
}

func buildFloatPctKPI(key, label string, curr, prev float64, showCompare, goodUp bool, subLabel string) kpiCardData {
	delta := ""
	cls := "neutral"
	if showCompare {
		diff := curr - prev
		if prev > 0 {
			diff = ((curr - prev) / prev) * 100.0
		}
		if math.Abs(diff) < 0.05 {
			delta = "0.0%"
		} else if diff > 0 {
			delta = fmt.Sprintf("+%.1f%%", diff)
			if goodUp {
				cls = "up"
			} else {
				cls = "down"
			}
		} else {
			delta = fmt.Sprintf("%.1f%%", diff)
			if !goodUp {
				cls = "up"
			} else {
				cls = "down"
			}
		}
	}
	return kpiCardData{
		Key:      key,
		Label:    label,
		Value:    fmt.Sprintf("%.1f%%", curr),
		Delta:    delta,
		DeltaCls: cls,
		SubLabel: subLabel,
	}
}

func buildDurationKPI(key, label string, currSec, prevSec int64, showCompare bool, subLabel string) kpiCardData {
	k := buildCountKPI(key, label, currSec, prevSec, showCompare, true, subLabel)
	k.Value = formatDurationSec(currSec)
	return k
}

func (h *handler) handleWebsiteRealtime(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	_, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	now := time.Now().UTC()
	rtFilter := store.AnalyticsFilter{
		WebsiteID: websiteID,
		StartAt:   now.Add(-30 * time.Minute).Truncate(time.Minute),
		EndAt:     now,
		Timezone:  "UTC",
		Unit:      store.UnitMinute,
	}

	rt, err := h.d.Service.GetWebsiteRealtime(r.Context(), p, rtFilter)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	activeCount, _ := h.d.Service.GetWebsiteActive(r.Context(), p, websiteID)

	topPages, maxPages := sortRealtimeMap(rt.URLs, 10, true, loc)
	topRefs, maxRefs := sortRealtimeMap(rt.Referrers, 10, true, loc)
	topCountries, maxCtry := sortRealtimeMap(rt.Countries, 10, false, loc)
	feedRows := buildRealtimeFeedRows(loc, rt.Events, now)

	if r.URL.Query().Get("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json") {
		payload := struct {
			Active       int64                 `json:"active"`
			Totals       domain.RealtimeTotals `json:"totals"`
			Series       domain.RealtimeSeries `json:"series"`
			TopPages     []realtimeTopRow      `json:"topPages"`
			TopReferrers []realtimeTopRow      `json:"topReferrers"`
			TopCountries []realtimeTopRow      `json:"topCountries"`
			Feed         []realtimeFeedRow     `json:"feed"`
			Timestamp    int64                 `json:"timestamp"`
		}{
			Active:       activeCount,
			Totals:       rt.Totals,
			Series:       rt.Series,
			TopPages:     topPages,
			TopReferrers: topRefs,
			TopCountries: topCountries,
			Feed:         feedRows,
			Timestamp:    rt.Timestamp,
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(payload)
		return
	}

	sparkSVG, sparkJSON := BuildRealtimeSparklineSVG(loc, rt.Series.Visitors)

	data := websiteRealtimePageData{
		chromeData:    chrome,
		Site:          current,
		Item:          current,
		Website:       current.Website,
		SubTabs:       buildWebsiteSubTabs(loc, websiteID, "realtime"),
		ActiveCount:   activeCount,
		Totals:        rt.Totals,
		SparklineSVG:  sparkSVG,
		SparklineJSON: sparkJSON,
		TopPages:      topPages,
		TopReferrers:  topRefs,
		TopCountries:  topCountries,
		Feed:          feedRows,
		MaxTopPages:   maxPages,
		MaxTopRefs:    maxRefs,
		MaxTopCtry:    maxCtry,
		PollingURL:    "/websites/" + websiteID.String() + "/realtime?format=json",
	}
	renderPage(w, http.StatusOK, "website_realtime", data)
}

func sortRealtimeMap(m map[string]int64, limit int, isLTR bool, loc string) ([]realtimeTopRow, int64) {
	rows := make([]realtimeTopRow, 0, len(m))
	for k, v := range m {
		if strings.TrimSpace(k) == "" || v <= 0 {
			continue
		}
		lbl := k
		if !isLTR {
			lbl = countryLabel(loc, k)
		}
		rows = append(rows, realtimeTopRow{
			Label:      lbl,
			Count:      v,
			IsLTRToken: isLTR,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Count != rows[j].Count {
			return rows[i].Count > rows[j].Count
		}
		return rows[i].Label < rows[j].Label
	})
	if len(rows) > limit {
		rows = rows[:limit]
	}
	var maxVal int64 = 1
	if len(rows) > 0 && rows[0].Count > maxVal {
		maxVal = rows[0].Count
	}
	return rows, maxVal
}

func buildRealtimeFeedRows(loc string, events []domain.RealtimeEvent, now time.Time) []realtimeFeedRow {
	maxRows := 40
	if len(events) < maxRows {
		maxRows = len(events)
	}
	rows := make([]realtimeFeedRow, 0, maxRows)
	for i := 0; i < maxRows; i++ {
		ev := events[i]
		typeKey := ev.Type
		if typeKey == "" {
			if ev.EventName != "" {
				typeKey = "event"
			} else {
				typeKey = "pageview"
			}
		}
		pillCls := "ignored"
		typeLbl := i18n.T(loc, "realtime.type.pageview")
		switch typeKey {
		case "event":
			pillCls = "resolved"
			typeLbl = i18n.T(loc, "realtime.type.event")
		case "session":
			pillCls = "oidc"
			typeLbl = i18n.T(loc, "realtime.type.session")
		}

		client := strings.TrimSpace(ev.Browser)
		if ev.OS != "" {
			if client != "" {
				client += " · " + ev.OS
			} else {
				client = ev.OS
			}
		}
		if client == "" {
			client = ev.Device
		}

		path := ev.URLPath
		if ev.EventName != "" {
			if path != "" {
				path = ev.EventName + " (" + path + ")"
			} else {
				path = ev.EventName
			}
		}
		if path == "" {
			path = "/"
		}

		agoSec := int64(now.Sub(ev.CreatedAt).Seconds())
		var timeAgo string
		switch {
		case agoSec < 5:
			timeAgo = "just now"
		case agoSec < 60:
			timeAgo = fmt.Sprintf("%ds", agoSec)
		default:
			timeAgo = fmt.Sprintf("%dm", agoSec/60)
		}

		rows = append(rows, realtimeFeedRow{
			TimeAgo:     timeAgo,
			Type:        typeKey,
			TypeLabel:   typeLbl,
			PillClass:   pillCls,
			EventName:   ev.EventName,
			Path:        path,
			Country:     ev.Country,
			CountryName: countryLabel(loc, ev.Country),
			Client:      client,
		})
	}
	return rows
}

func (h *handler) handleWebsiteExport(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	aw, err := h.d.Service.GetWebsite(r.Context(), p, websiteID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	params := parseAnalyticsQuery(r)
	f := params.toFilter(websiteID)
	f.Limit = 1000

	stats, err := h.d.Service.GetWebsiteStats(r.Context(), p, f)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	series, err := h.d.Service.GetWebsitePageviews(r.Context(), p, f)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	tables := []export.Table{
		{
			Filename: "summary.csv",
			Headers:  []string{"visitors", "visits", "pageviews", "bounces", "totaltime"},
			Rows: [][]string{{
				strconv.FormatInt(stats.Visitors, 10),
				strconv.FormatInt(stats.Visits, 10),
				strconv.FormatInt(stats.Pageviews, 10),
				strconv.FormatInt(stats.Bounces, 10),
				strconv.FormatInt(stats.TotalTime, 10),
			}},
		},
	}

	pvRows := make([][]string, 0, len(series.Pageviews))
	sessByX := make(map[string]int64, len(series.Sessions))
	for _, s := range series.Sessions {
		sessByX[s.X] = s.Y
	}
	for _, pv := range series.Pageviews {
		pvRows = append(pvRows, []string{
			pv.X,
			strconv.FormatInt(sessByX[pv.X], 10),
			strconv.FormatInt(pv.Y, 10),
		})
	}
	tables = append(tables, export.Table{
		Filename: "timeseries.csv",
		Headers:  []string{"timestamp", "visitors", "pageviews"},
		Rows:     pvRows,
	})

	for _, dim := range []struct {
		file       string
		metricType string
	}{
		{"pages.csv", "path"},
		{"referrers.csv", "referrer"},
		{"countries.csv", "country"},
		{"browsers.csv", "browser"},
		{"channels.csv", "channel"},
		{"events.csv", "event"},
	} {
		rows, mErr := h.d.Service.GetWebsiteExpandedMetrics(r.Context(), p, dim.metricType, f)
		if mErr != nil {
			h.writeServiceHTTPError(w, r, p, mErr)
			return
		}
		csvRows := make([][]string, 0, len(rows))
		for _, row := range rows {
			csvRows = append(csvRows, []string{
				row.Name,
				strconv.FormatInt(row.Visitors, 10),
				strconv.FormatInt(row.Visits, 10),
				strconv.FormatInt(row.Pageviews, 10),
				strconv.FormatInt(row.Bounces, 10),
				strconv.FormatInt(row.TotalTime, 10),
			})
		}
		tables = append(tables, export.Table{
			Filename: dim.file,
			Headers:  []string{"name", "visitors", "visits", "pageviews", "bounces", "totaltime"},
			Rows:     csvRows,
		})
	}

	var buf bytes.Buffer
	if err := export.WriteZIP(&buf, tables); err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	safeDom := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, aw.Website.Domain)
	if safeDom == "" {
		safeDom = "website"
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="fathom-%s-%s.zip"`, safeDom, params.Range))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = buf.WriteTo(w)
}

func (h *handler) handleWebsiteSegmentsGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	switch r.URL.Query().Get("notice") {
	case "created":
		flashMsg = i18n.T(loc, "segments.created")
	case "deleted":
		flashMsg = i18n.T(loc, "segments.deleted")
	}
	h.renderWebsiteSegmentsPage(w, r, p, websiteID, http.StatusOK, websiteSegmentsPageData{
		FlashMessage: flashMsg,
	})
}

func (h *handler) renderWebsiteSegmentsPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	websiteID uuid.UUID,
	status int,
	form websiteSegmentsPageData,
) {
	_, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	search := strings.TrimSpace(r.URL.Query().Get("q"))
	segs, _, err := h.d.Service.ListSegments(r.Context(), p, websiteID, search, 1, 100)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	cohs, _, err := h.d.Service.ListCohorts(r.Context(), p, websiteID, search, 1, 100)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	baseOverview := "/websites/" + websiteID.String()
	segViews := make([]segmentViewItem, 0, len(segs))
	for _, s := range segs {
		segViews = append(segViews, segmentViewItem{
			Segment:   s,
			ApplyHref: baseOverview + "?segmentId=" + s.ID.String(),
		})
	}
	cohViews := make([]cohortViewItem, 0, len(cohs))
	for _, c := range cohs {
		cohViews = append(cohViews, cohortViewItem{
			Cohort:    c,
			ApplyHref: baseOverview + "?cohortId=" + c.ID.String(),
		})
	}

	if form.FormKind == "" {
		form.FormKind = "segment"
	}
	if form.FormMatch == "" {
		form.FormMatch = "all"
	}
	if form.FormRange == "" {
		form.FormRange = "30d"
	}
	if form.FormAction == "" {
		form.FormAction = "path"
	}

	form.chromeData = chrome
	form.Site = current
	form.Item = current
	form.Website = current.Website
	form.SubTabs = buildWebsiteSubTabs(loc, websiteID, "segments")
	form.Segments = segViews
	form.Cohorts = cohViews
	form.SearchQuery = search
	form.FilterFields = analyticsFilterFields(loc)
	form.FilterOps = analyticsFilterOps(loc)

	renderPage(w, status, "website_segments", form)
}

func (h *handler) handleWebsiteSegmentsPost(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)

	kind := strings.TrimSpace(r.FormValue("kind"))
	if kind != "cohort" {
		kind = "segment"
	}
	name := strings.TrimSpace(r.FormValue("name"))
	match := strings.TrimSpace(r.FormValue("match"))
	if match != "any" {
		match = "all"
	}
	field := strings.TrimSpace(r.FormValue("field"))
	op := strings.TrimSpace(r.FormValue("operator"))
	val := strings.TrimSpace(r.FormValue("value"))
	dateRange := strings.TrimSpace(r.FormValue("dateRange"))
	actionType := strings.TrimSpace(r.FormValue("actionType"))
	actionValue := strings.TrimSpace(r.FormValue("actionValue"))

	formState := websiteSegmentsPageData{
		FormKind:   kind,
		FormName:   name,
		FormMatch:  match,
		FormField:  field,
		FormOp:     op,
		FormVal:    val,
		FormRange:  dateRange,
		FormAction: actionType,
		FormActVal: actionValue,
	}

	var filters []domain.FilterRule
	filterOp := store.FilterOperator(op)
	if field != "" || val != "" {
		if !store.IsValidFilterField(field) || !isAllowedAnalyticsColumnOp(filterOp) || (val == "" && filterOp != store.OpSet && filterOp != store.OpNotSet) {
			formState.ErrorMessage = i18n.T(loc, "err.validation")
			h.renderWebsiteSegmentsPage(w, r, p, websiteID, http.StatusBadRequest, formState)
			return
		}
		filters = append(filters, domain.FilterRule{
			Name:     field,
			Operator: op,
			Value:    val,
		})
	}

	if kind == "cohort" {
		if dateRange == "" {
			dateRange = "30d"
		}
		if actionType != "event" {
			actionType = "path"
		}
		def := domain.CohortDefinition{
			Filters:   filters,
			Match:     match,
			DateRange: dateRange,
			Action: domain.CohortAction{
				Type:  actionType,
				Value: actionValue,
			},
		}
		if _, err := h.d.Service.CreateCohort(r.Context(), p, websiteID, name, def); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				NotFoundHandler(w, r)
				return
			}
			if errors.Is(err, domain.ErrForbidden) {
				h.renderForbidden(w, r, p)
				return
			}
			formState.ErrorMessage = friendlyServiceErr(loc, err)
			h.renderWebsiteSegmentsPage(w, r, p, websiteID, httpStatusForServiceErr(err), formState)
			return
		}
	} else {
		params := domain.SegmentParameters{
			Filters: filters,
			Match:   match,
		}
		if _, err := h.d.Service.CreateSegment(r.Context(), p, websiteID, name, params); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				NotFoundHandler(w, r)
				return
			}
			if errors.Is(err, domain.ErrForbidden) {
				h.renderForbidden(w, r, p)
				return
			}
			formState.ErrorMessage = friendlyServiceErr(loc, err)
			h.renderWebsiteSegmentsPage(w, r, p, websiteID, httpStatusForServiceErr(err), formState)
			return
		}
	}

	http.Redirect(w, r, "/websites/"+websiteID.String()+"/segments?notice=created", http.StatusSeeOther)
}

func (h *handler) handleWebsiteSegmentDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	segmentID, err := uuid.Parse(r.PathValue("segmentId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	if err := h.d.Service.DeleteSegment(r.Context(), p, websiteID, segmentID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	http.Redirect(w, r, "/websites/"+websiteID.String()+"/segments?notice=deleted", http.StatusSeeOther)
}

func (h *handler) handleWebsiteCohortDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	cohortID, err := uuid.Parse(r.PathValue("cohortId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	if err := h.d.Service.DeleteCohort(r.Context(), p, websiteID, cohortID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	http.Redirect(w, r, "/websites/"+websiteID.String()+"/segments?notice=deleted", http.StatusSeeOther)
}

func (h *handler) handleWebsiteAnnotationsGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	switch r.URL.Query().Get("notice") {
	case "created":
		flashMsg = i18n.T(loc, "annotations.created")
	case "deleted":
		flashMsg = i18n.T(loc, "annotations.deleted")
	}
	h.renderWebsiteAnnotationsPage(w, r, p, websiteID, http.StatusOK, websiteAnnotationsPageData{
		FormAllDay:   true,
		FlashMessage: flashMsg,
	})
}

func requestTimezone(r *http.Request) (string, *time.Location) {
	raw := strings.TrimSpace(r.URL.Query().Get("tz"))
	if raw == "" && r.Method == http.MethodPost {
		raw = strings.TrimSpace(r.FormValue("tz"))
	}
	return store.ValidateTimezone(raw)
}

func (h *handler) renderWebsiteAnnotationsPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	websiteID uuid.UUID,
	status int,
	form websiteAnnotationsPageData,
) {
	_, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	tzName, tzLoc := requestTimezone(r)
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	anns, _, err := h.d.Service.ListAnnotations(r.Context(), p, websiteID, nil, nil, search, 1, 100)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	if form.FormDate == "" {
		form.FormDate = time.Now().In(tzLoc).Format("2006-01-02")
	}

	form.chromeData = chrome
	form.Site = current
	form.Item = current
	form.Website = current.Website
	form.SubTabs = buildWebsiteSubTabs(loc, websiteID, "annotations")
	form.Timezone = tzName
	form.Annotations = anns
	form.SearchQuery = search

	renderPage(w, status, "website_annotations", form)
}

func (h *handler) handleWebsiteAnnotationsPost(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	tzName, tzLoc := requestTimezone(r)

	rawDate := strings.TrimSpace(r.FormValue("date"))
	allDay := parseCheckbox(r.FormValue("allDay"))
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = strings.TrimSpace(r.FormValue("note"))
	}
	desc := strings.TrimSpace(r.FormValue("description"))

	formState := websiteAnnotationsPageData{
		Timezone:   tzName,
		FormDate:   rawDate,
		FormAllDay: allDay,
		FormTitle:  title,
		FormDesc:   desc,
	}

	parsedDate, ok := parseAnnotationDate(rawDate, tzLoc)
	if !ok {
		formState.ErrorMessage = i18n.T(loc, "err.validation")
		h.renderWebsiteAnnotationsPage(w, r, p, websiteID, http.StatusBadRequest, formState)
		return
	}

	if _, err := h.d.Service.CreateAnnotation(r.Context(), p, websiteID, parsedDate, allDay, title, desc); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		formState.ErrorMessage = friendlyServiceErr(loc, err)
		h.renderWebsiteAnnotationsPage(w, r, p, websiteID, httpStatusForServiceErr(err), formState)
		return
	}

	redirectURL := "/websites/" + websiteID.String() + "/annotations?notice=created"
	if tzName != "" && tzName != "UTC" {
		redirectURL += "&tz=" + url.QueryEscape(tzName)
	}
	http.Redirect(w, r, redirectURL, http.StatusSeeOther)
}

func parseAnnotationDate(raw string, loc *time.Location) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if loc == nil {
		loc = time.UTC
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts.UTC(), true
	}
	for _, layout := range []string{
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02",
	} {
		if ts, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return ts.UTC(), true
		}
	}
	return time.Time{}, false
}

func (h *handler) handleWebsiteAnnotationDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	annID, err := uuid.Parse(r.PathValue("annotationId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	tzName, _ := requestTimezone(r)

	if err := h.d.Service.DeleteAnnotation(r.Context(), p, websiteID, annID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	redirectURL := "/websites/" + websiteID.String() + "/annotations?notice=deleted"
	if tzName != "" && tzName != "UTC" {
		redirectURL += "&tz=" + url.QueryEscape(tzName)
	}
	http.Redirect(w, r, redirectURL, http.StatusSeeOther)
}

func (h *handler) handleWebsiteSettingsGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	switch r.URL.Query().Get("notice") {
	case "updated":
		flashMsg = i18n.T(loc, "websites.updatedNotice")
	case "reset":
		flashMsg = i18n.T(loc, "websites.resetNotice")
	case "transferred":
		flashMsg = i18n.T(loc, "websites.transferredNotice")
	case "recorder_saved":
		flashMsg = i18n.T(loc, "settings.recorder.saved")
	}
	h.renderWebsiteSettingsPage(w, r, p, websiteID, http.StatusOK, flashMsg, "")
}

func (h *handler) renderWebsiteSettingsPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	websiteID uuid.UUID,
	status int,
	flashMsg, errMsg string,
) {
	aw, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	baseURL := strings.TrimRight(h.d.Config.BaseURL, "/")
	if baseURL == "" {
		baseURL = "http://localhost:8080"
	}
	scriptURL := buildTrackerScriptURL(baseURL, h.d.Config.TrackerScriptNames)
	recorderScriptURL := baseURL + "/recorder.js"

	replayCfg := aw.Website.ReplayConfig
	if replayCfg == (domain.ReplayConfig{}) {
		replayCfg = domain.DefaultReplayConfig()
	} else {
		replayCfg = replayCfg.Normalize()
	}

	var transferOpts []TransferOption
	if current.CanManage {
		transferOpts = h.buildTransferOptions(r.Context(), p, loc, aw.Website)
	}

	data := websiteSettingsPageData{
		chromeData:           chrome,
		Site:                 current,
		Item:                 current,
		Website:              current.Website,
		SubTabs:              buildWebsiteSubTabs(loc, websiteID, "settings"),
		BaseURL:              baseURL,
		ScriptURL:            scriptURL,
		RecorderScriptURL:    recorderScriptURL,
		RecorderEnabled:      aw.Website.RecorderEnabled,
		ReplayConfig:         replayCfg,
		SampleRatePct:        formatRatePercent(replayCfg.SampleRate),
		HeatmapSampleRatePct: formatRatePercent(replayCfg.HeatmapSampleRate),
		MCPEnabled:           h.d.Config.MCPEnabled,
		MCPEndpointURL:       baseURL + "/mcp",
		TransferOptions:      transferOpts,
		FlashMessage:         flashMsg,
		ErrorMessage:         errMsg,
	}
	renderPage(w, status, "website_settings", data)
}
