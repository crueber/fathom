package web

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/i18n"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

const eventsSessionsPageSize = 25
const eventsSessionsMaxResults = 1000
const maxSSRPage = 100000

type eventTypeOption struct {
	Key    string
	Label  string
	Href   string
	Active bool
}

type eventTableRow struct {
	ID          uuid.UUID
	CreatedAt   time.Time
	EventType   int16
	TypeLabel   string
	PillClass   string
	EventName   string
	URLPath     string
	URLQuery    string
	DisplayMain string
	DisplaySub  string
	Country     string
	CountryName string
	Client      string
	HasData     bool
	InspectHref string
	IsInspected bool
}

type eventPropertySummaryRow struct {
	EventName    string
	PropertyName string
	DataType     int16
	TypeLabel    string
	Total        int64
	InspectHref  string
	Active       bool
}

type decodedDataProperty struct {
	Key       string
	DataType  int16
	TypeLabel string
	Value     string
	CreatedAt time.Time
}

type eventNumericInspector struct {
	EventName    string
	PropertyName string
	Stats        domain.NumericStats
}

type websiteEventsPageData struct {
	chromeData
	Site              SiteItem
	Item              SiteItem
	Website           domain.Website
	SubTabs           []websiteSubTab
	Range             string
	Compare           string
	Timezone          string
	SearchQuery       string
	EventType         string
	Ranges            []rangeOption
	EventTypes        []eventTypeOption
	KPIs              []kpiCardData
	EventsSeriesSVG   template.HTML
	EventsLegend      []eventSeriesLegendItem
	PropertySummaries []eventPropertySummaryRow
	SelectedEvent     string
	SelectedProperty  string
	NumericInspector  *eventNumericInspector
	InspectedEventID  string
	InspectedEvent    string
	InspectedItems    []decodedDataProperty
	Events            []eventTableRow
	Page              int
	TotalPages        int
	TotalCount        int
	IsCapped          bool
	PrevHref          string
	NextHref          string
	ClearFiltersHref  string
	ClearInspectHref  string
	ClearPropertyHref string
}

type sessionTableRow struct {
	ID          uuid.UUID
	ShortID     string
	DetailHref  string
	Hostname    string
	Country     string
	CountryName string
	City        string
	Client      string
	Visits      int64
	Views       int64
	Events      int64
	FirstAt     time.Time
	LastAt      time.Time
}

type sessionPropertySummaryRow struct {
	PropertyName string
	DataType     int16
	TypeLabel    string
	Total        int64
}

type websiteSessionsPageData struct {
	chromeData
	Site              SiteItem
	Item              SiteItem
	Website           domain.Website
	SubTabs           []websiteSubTab
	Range             string
	Timezone          string
	SearchQuery       string
	Ranges            []rangeOption
	KPIs              []kpiCardData
	WeeklyHeatmapSVG  template.HTML
	HeatmapMatrix     [7][24]int64
	SessionProperties []sessionPropertySummaryRow
	Sessions          []sessionTableRow
	Page              int
	TotalPages        int
	TotalCount        int
	IsCapped          bool
	PrevHref          string
	NextHref          string
	ClearFiltersHref  string
	FlashMessage      string
}

type sessionActivityViewRow struct {
	CreatedAt      time.Time
	EventID        uuid.UUID
	VisitID        uuid.UUID
	EventType      int16
	TypeLabel      string
	PillClass      string
	EventName      string
	URLPath        string
	URLQuery       string
	DisplayMain    string
	ReferrerDomain string
	Hostname       string
	HasData        bool
	InspectHref    string
	IsInspected    bool
}

type websiteSessionDetailPageData struct {
	chromeData
	Site             SiteItem
	Item             SiteItem
	Website          domain.Website
	SubTabs          []websiteSubTab
	Detail           domain.WebsiteSessionDetail
	CountryName      string
	LocationLabel    string
	ClientSummary    string
	IsStitched       bool
	HasCollision     bool
	Activity         []sessionActivityViewRow
	Properties       []decodedDataProperty
	InspectedEventID string
	InspectedItems   []decodedDataProperty
	ClearInspectHref string
	BackHref         string
	DeleteAction     string
}

func (h *handler) handleWebsiteEvents(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	var inspectID uuid.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("inspect")); raw != "" {
		if parsed, pErr := uuid.Parse(raw); pErr == nil {
			inspectID = parsed
		}
	}
	h.renderWebsiteEventsPage(w, r, p, websiteID, inspectID)
}

func (h *handler) handleWebsiteEventDetail(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	eventID, err := uuid.Parse(r.PathValue("eventId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	h.renderWebsiteEventsPage(w, r, p, websiteID, eventID)
}

func (h *handler) renderWebsiteEventsPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	websiteID, inspectID uuid.UUID,
) {
	_, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	params := parseAnalyticsQuery(r)
	q := r.URL.Query()
	searchQuery := strings.TrimSpace(q.Get("q"))
	eventType := strings.TrimSpace(q.Get("eventType"))
	if eventType != "1" && eventType != "2" {
		eventType = ""
	}
	page := parsePositiveIntParam(q.Get("page"), 1)
	selectedProp := strings.TrimSpace(q.Get("property"))
	selectedEvent := strings.TrimSpace(q.Get("event"))
	selectedDataType, _ := strconv.Atoi(strings.TrimSpace(q.Get("dataType")))

	basePath := "/websites/" + websiteID.String() + "/events"
	buildEventsURL := func(override func(*url.Values)) string {
		return params.buildURL(basePath, func(v *url.Values) {
			if searchQuery != "" {
				v.Set("q", searchQuery)
			}
			if eventType != "" {
				v.Set("eventType", eventType)
			}
			if page > 1 {
				v.Set("page", strconv.Itoa(page))
			}
			if selectedProp != "" {
				v.Set("property", selectedProp)
			}
			if selectedEvent != "" {
				v.Set("event", selectedEvent)
			}
			if selectedDataType > 0 {
				v.Set("dataType", strconv.Itoa(selectedDataType))
			}
			if inspectID != uuid.Nil {
				v.Set("inspect", inspectID.String())
			}
			if override != nil {
				override(v)
			}
		})
	}

	baseFilter := params.toFilter(websiteID)
	baseFilter.Search = searchQuery

	listFilter := baseFilter
	if eventType != "" {
		listFilter.Predicates = append(append([]store.FilterPredicate(nil), listFilter.Predicates...), store.FilterPredicate{
			Field:    "eventType",
			Operator: store.OpEq,
			Value:    eventType,
		})
	}

	stats, err := h.d.Service.GetWebsiteEventStats(r.Context(), p, baseFilter)
	if err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	series, err := h.d.Service.GetEventsSeries(r.Context(), p, baseFilter)
	if err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	events, totalCount, isCapped, err := h.d.Service.ListWebsiteEvents(
		r.Context(), p, listFilter, page, eventsSessionsPageSize, eventsSessionsMaxResults,
	)
	if err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	propRows, err := h.d.Service.GetEventDataProperties(r.Context(), p, baseFilter)
	if err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	var inspectedItems []decodedDataProperty
	var inspectedEventName string
	if inspectID != uuid.Nil {
		rawItems, iErr := h.d.Service.GetEventDataByID(r.Context(), p, websiteID, inspectID)
		if iErr != nil {
			h.handleServiceError(w, r, p, iErr)
			return
		}
		inspectedItems = make([]decodedDataProperty, 0, len(rawItems))
		for _, item := range rawItems {
			if inspectedEventName == "" && item.EventName != "" {
				inspectedEventName = item.EventName
			}
			inspectedItems = append(inspectedItems, decodedDataProperty{
				Key:       item.DataKey,
				DataType:  item.DataType,
				TypeLabel: formatDataTypeLabel(item.DataType),
				Value:     decodeEventDataValue(item),
				CreatedAt: item.CreatedAt,
			})
		}
	}

	var numericInspector *eventNumericInspector
	if selectedProp != "" {
		inferredType := int16(selectedDataType)
		if inferredType == 0 {
			for _, pr := range propRows {
				if pr.PropertyName == selectedProp && (selectedEvent == "" || pr.EventName == selectedEvent) {
					inferredType = pr.DataType
					break
				}
			}
		}
		if inferredType == store.DataTypeNumber || inferredType == 0 {
			numStats, nErr := h.d.Service.GetEventDataNumericStats(r.Context(), p, baseFilter, store.PivotQuery{
				EventName:    selectedEvent,
				PropertyName: selectedProp,
			})
			if nErr == nil && (inferredType == store.DataTypeNumber || numStats.Total != 0 || numStats.Average != 0 || numStats.Median != 0 || numStats.Max != 0 || numStats.Min != 0) {
				numericInspector = &eventNumericInspector{
					EventName:    selectedEvent,
					PropertyName: selectedProp,
					Stats:        numStats,
				}
			}
		}
	}

	subLabel := comparisonSubLabel(loc, params.Compare)
	showCmp := params.Compare != ""
	kpis := []kpiCardData{
		buildCountKPI("events", i18n.T(loc, "events.kpi.total"), stats.Events, stats.Comparison.Events, showCmp, true, subLabel),
		buildCountKPI("visitors", i18n.T(loc, "events.kpi.visitors"), stats.Visitors, stats.Comparison.Visitors, showCmp, true, subLabel),
		buildCountKPI("visits", i18n.T(loc, "events.kpi.visits"), stats.Visits, stats.Comparison.Visits, showCmp, true, subLabel),
		buildCountKPI("unique", i18n.T(loc, "events.kpi.unique"), stats.UniqueEvents, stats.Comparison.UniqueEvents, showCmp, true, subLabel),
	}

	seriesSVG, legend := BuildEventsSeriesSVG(loc, series)

	ranges := []rangeOption{
		{Key: "24h", Label: i18n.T(loc, "analytics.range.24h"), Href: buildEventsURL(func(v *url.Values) { v.Set("range", "24h"); v.Del("page") }), Active: params.Range == "24h"},
		{Key: "7d", Label: i18n.T(loc, "analytics.range.7d"), Href: buildEventsURL(func(v *url.Values) { v.Set("range", "7d"); v.Del("page") }), Active: params.Range == "7d"},
		{Key: "30d", Label: i18n.T(loc, "analytics.range.30d"), Href: buildEventsURL(func(v *url.Values) { v.Set("range", "30d"); v.Del("page") }), Active: params.Range == "30d"},
		{Key: "90d", Label: i18n.T(loc, "analytics.range.90d"), Href: buildEventsURL(func(v *url.Values) { v.Set("range", "90d"); v.Del("page") }), Active: params.Range == "90d"},
	}

	eventTypes := []eventTypeOption{
		{Key: "", Label: i18n.T(loc, "events.allTypes"), Href: buildEventsURL(func(v *url.Values) { v.Del("eventType"); v.Del("page") }), Active: eventType == ""},
		{Key: "1", Label: i18n.T(loc, "events.typePageview"), Href: buildEventsURL(func(v *url.Values) { v.Set("eventType", "1"); v.Del("page") }), Active: eventType == "1"},
		{Key: "2", Label: i18n.T(loc, "events.typeCustom"), Href: buildEventsURL(func(v *url.Values) { v.Set("eventType", "2"); v.Del("page") }), Active: eventType == "2"},
	}

	propSummaries := make([]eventPropertySummaryRow, 0, len(propRows))
	for _, pr := range propRows {
		evName := pr.EventName
		propName := pr.PropertyName
		dt := pr.DataType
		propSummaries = append(propSummaries, eventPropertySummaryRow{
			EventName:    evName,
			PropertyName: propName,
			DataType:     dt,
			TypeLabel:    formatDataTypeLabel(dt),
			Total:        pr.Total,
			Active:       selectedProp == propName && (selectedEvent == "" || selectedEvent == evName),
			InspectHref: buildEventsURL(func(v *url.Values) {
				v.Set("property", propName)
				if evName != "" {
					v.Set("event", evName)
				} else {
					v.Del("event")
				}
				v.Set("dataType", strconv.Itoa(int(dt)))
			}),
		})
	}

	eventRows := make([]eventTableRow, 0, len(events))
	for _, ev := range events {
		typeLbl := i18n.T(loc, "events.typePageview")
		pillCls := "oidc"
		mainDisp := ev.URLPath
		if ev.URLQuery != "" {
			mainDisp += "?" + ev.URLQuery
		}
		if mainDisp == "" {
			mainDisp = "/"
		}
		subDisp := ev.PageTitle

		if ev.EventType == 2 {
			typeLbl = i18n.T(loc, "events.typeCustom")
			pillCls = "active"
			mainDisp = ev.EventName
			if mainDisp == "" {
				mainDisp = "(event)"
			}
			subDisp = ev.URLPath
			if ev.URLQuery != "" {
				subDisp += "?" + ev.URLQuery
			}
		}

		evIDStr := ev.ID.String()
		inspectHref := ""
		if ev.HasData {
			inspectHref = buildEventsURL(func(v *url.Values) {
				v.Set("inspect", evIDStr)
			})
		}

		eventRows = append(eventRows, eventTableRow{
			ID:          ev.ID,
			CreatedAt:   ev.CreatedAt,
			EventType:   ev.EventType,
			TypeLabel:   typeLbl,
			PillClass:   pillCls,
			EventName:   ev.EventName,
			URLPath:     ev.URLPath,
			URLQuery:    ev.URLQuery,
			DisplayMain: mainDisp,
			DisplaySub:  subDisp,
			Country:     ev.Country,
			CountryName: countryLabel(loc, ev.Country),
			Client:      formatClientSummary(ev.Browser, ev.OS, ev.Device),
			HasData:     ev.HasData,
			InspectHref: inspectHref,
			IsInspected: inspectID != uuid.Nil && ev.ID == inspectID,
		})
	}

	totalPages := calcTotalPages(totalCount, eventsSessionsPageSize)
	var prevHref, nextHref string
	if page > 1 {
		prevPage := page - 1
		prevHref = buildEventsURL(func(v *url.Values) {
			if prevPage <= 1 {
				v.Del("page")
			} else {
				v.Set("page", strconv.Itoa(prevPage))
			}
		})
	}
	if page < totalPages {
		nextPage := page + 1
		nextHref = buildEventsURL(func(v *url.Values) {
			v.Set("page", strconv.Itoa(nextPage))
		})
	}

	inspectedIDStr := ""
	if inspectID != uuid.Nil {
		inspectedIDStr = inspectID.String()
	}

	data := websiteEventsPageData{
		chromeData:        chrome,
		Site:              current,
		Item:              current,
		Website:           current.Website,
		SubTabs:           buildWebsiteSubTabs(loc, websiteID, "events"),
		Range:             params.Range,
		Compare:           params.Compare,
		Timezone:          params.Timezone,
		SearchQuery:       searchQuery,
		EventType:         eventType,
		Ranges:            ranges,
		EventTypes:        eventTypes,
		KPIs:              kpis,
		EventsSeriesSVG:   seriesSVG,
		EventsLegend:      legend,
		PropertySummaries: propSummaries,
		SelectedEvent:     selectedEvent,
		SelectedProperty:  selectedProp,
		NumericInspector:  numericInspector,
		InspectedEventID:  inspectedIDStr,
		InspectedEvent:    inspectedEventName,
		InspectedItems:    inspectedItems,
		Events:            eventRows,
		Page:              page,
		TotalPages:        totalPages,
		TotalCount:        totalCount,
		IsCapped:          isCapped,
		PrevHref:          prevHref,
		NextHref:          nextHref,
		ClearFiltersHref:  basePath + "?range=" + url.QueryEscape(params.Range),
		ClearInspectHref:  buildEventsURL(func(v *url.Values) { v.Del("inspect") }),
		ClearPropertyHref: buildEventsURL(func(v *url.Values) { v.Del("property"); v.Del("event"); v.Del("dataType") }),
	}
	renderPage(w, http.StatusOK, "website_events", data)
}

func (h *handler) handleWebsiteSessions(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	_, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	params := parseAnalyticsQuery(r)
	q := r.URL.Query()
	searchQuery := strings.TrimSpace(q.Get("q"))
	page := parsePositiveIntParam(q.Get("page"), 1)

	var flashMsg string
	if q.Get("notice") == "deleted" {
		flashMsg = i18n.T(loc, "sessions.deleted")
	}

	basePath := "/websites/" + websiteID.String() + "/sessions"
	buildSessionsURL := func(override func(*url.Values)) string {
		return params.buildURL(basePath, func(v *url.Values) {
			v.Del("compare")
			if searchQuery != "" {
				v.Set("q", searchQuery)
			}
			if page > 1 {
				v.Set("page", strconv.Itoa(page))
			}
			if override != nil {
				override(v)
			}
		})
	}

	f := params.toFilter(websiteID)
	f.Search = searchQuery

	stats, err := h.d.Service.GetWebsiteSessionStats(r.Context(), p, f)
	if err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	weekly, err := h.d.Service.GetWebsiteWeeklyTraffic(r.Context(), p, f)
	if err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	sessions, totalCount, isCapped, err := h.d.Service.ListWebsiteSessions(
		r.Context(), p, f, page, eventsSessionsPageSize, eventsSessionsMaxResults,
	)
	if err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	propFields, err := h.d.Service.GetSessionDataProperties(r.Context(), p, f, "")
	if err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	kpis := []kpiCardData{
		{Key: "visitors", Label: i18n.T(loc, "sessions.kpi.visitors"), Value: formatInt64(stats.Visitors)},
		{Key: "visits", Label: i18n.T(loc, "sessions.kpi.visits"), Value: formatInt64(stats.Visits)},
		{Key: "pageviews", Label: i18n.T(loc, "sessions.kpi.pageviews"), Value: formatInt64(stats.Pageviews)},
		{Key: "countries", Label: i18n.T(loc, "sessions.kpi.countries"), Value: formatInt64(stats.Countries)},
		{Key: "events", Label: i18n.T(loc, "sessions.kpi.events"), Value: formatInt64(stats.Events)},
	}

	ranges := []rangeOption{
		{Key: "24h", Label: i18n.T(loc, "analytics.range.24h"), Href: buildSessionsURL(func(v *url.Values) { v.Set("range", "24h"); v.Del("page") }), Active: params.Range == "24h"},
		{Key: "7d", Label: i18n.T(loc, "analytics.range.7d"), Href: buildSessionsURL(func(v *url.Values) { v.Set("range", "7d"); v.Del("page") }), Active: params.Range == "7d"},
		{Key: "30d", Label: i18n.T(loc, "analytics.range.30d"), Href: buildSessionsURL(func(v *url.Values) { v.Set("range", "30d"); v.Del("page") }), Active: params.Range == "30d"},
		{Key: "90d", Label: i18n.T(loc, "analytics.range.90d"), Href: buildSessionsURL(func(v *url.Values) { v.Set("range", "90d"); v.Del("page") }), Active: params.Range == "90d"},
	}

	sessionRows := make([]sessionTableRow, 0, len(sessions))
	for _, s := range sessions {
		idStr := s.ID.String()
		shortID := idStr
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		sessionRows = append(sessionRows, sessionTableRow{
			ID:          s.ID,
			ShortID:     shortID,
			DetailHref:  "/websites/" + websiteID.String() + "/sessions/" + idStr,
			Hostname:    s.Hostname,
			Country:     s.Country,
			CountryName: countryLabel(loc, s.Country),
			City:        s.City,
			Client:      formatClientSummary(s.Browser, s.OS, s.Device),
			Visits:      s.Visits,
			Views:       s.Views,
			Events:      s.Events,
			FirstAt:     s.FirstAt,
			LastAt:      s.LastAt,
		})
	}

	propSummaries := make([]sessionPropertySummaryRow, 0, len(propFields))
	for _, pf := range propFields {
		propSummaries = append(propSummaries, sessionPropertySummaryRow{
			PropertyName: pf.PropertyName,
			DataType:     pf.DataType,
			TypeLabel:    formatDataTypeLabel(pf.DataType),
			Total:        pf.Total,
		})
	}

	totalPages := calcTotalPages(totalCount, eventsSessionsPageSize)
	var prevHref, nextHref string
	if page > 1 {
		prevPage := page - 1
		prevHref = buildSessionsURL(func(v *url.Values) {
			if prevPage <= 1 {
				v.Del("page")
			} else {
				v.Set("page", strconv.Itoa(prevPage))
			}
		})
	}
	if page < totalPages {
		nextPage := page + 1
		nextHref = buildSessionsURL(func(v *url.Values) {
			v.Set("page", strconv.Itoa(nextPage))
		})
	}

	data := websiteSessionsPageData{
		chromeData:        chrome,
		Site:              current,
		Item:              current,
		Website:           current.Website,
		SubTabs:           buildWebsiteSubTabs(loc, websiteID, "sessions"),
		Range:             params.Range,
		Timezone:          params.Timezone,
		SearchQuery:       searchQuery,
		Ranges:            ranges,
		KPIs:              kpis,
		WeeklyHeatmapSVG:  BuildWeeklyHeatmapSVG(loc, weekly),
		HeatmapMatrix:     weekly,
		SessionProperties: propSummaries,
		Sessions:          sessionRows,
		Page:              page,
		TotalPages:        totalPages,
		TotalCount:        totalCount,
		IsCapped:          isCapped,
		PrevHref:          prevHref,
		NextHref:          nextHref,
		ClearFiltersHref:  basePath + "?range=" + url.QueryEscape(params.Range),
		FlashMessage:      flashMsg,
	}
	renderPage(w, http.StatusOK, "website_sessions", data)
}

func (h *handler) handleWebsiteSessionDetail(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	sessionID, err := uuid.Parse(r.PathValue("sessionId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	_, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	detail, err := h.d.Service.GetWebsiteSession(r.Context(), p, websiteID, sessionID)
	if err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	tzName, _ := store.ValidateTimezone(r.URL.Query().Get("tz"))
	now := time.Now().UTC()
	startAt := detail.FirstAt.Add(-90 * 24 * time.Hour)
	if detail.FirstAt.IsZero() {
		startAt = now.Add(-90 * 24 * time.Hour)
	}
	endAt := detail.LastAt.Add(24 * time.Hour)
	if now.After(endAt) {
		endAt = now.Add(time.Hour)
	}

	activity, err := h.d.Service.GetSessionActivity(
		r.Context(), p, websiteID, sessionID, startAt, endAt, tzName, detail.DistinctID,
	)
	if err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	// Present timeline chronologically (oldest -> newest).
	sort.SliceStable(activity, func(i, j int) bool {
		if !activity[i].CreatedAt.Equal(activity[j].CreatedAt) {
			return activity[i].CreatedAt.Before(activity[j].CreatedAt)
		}
		return activity[i].EventID.String() < activity[j].EventID.String()
	})

	sessProps, err := h.d.Service.GetSessionProperties(r.Context(), p, websiteID, sessionID)
	if err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	var inspectID uuid.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("inspect")); raw != "" {
		if parsed, pErr := uuid.Parse(raw); pErr == nil {
			inspectID = parsed
		}
	}

	var inspectedItems []decodedDataProperty
	if inspectID != uuid.Nil {
		rawItems, iErr := h.d.Service.GetEventDataByID(r.Context(), p, websiteID, inspectID)
		if iErr != nil {
			h.handleServiceError(w, r, p, iErr)
			return
		}
		inspectedItems = make([]decodedDataProperty, 0, len(rawItems))
		for _, item := range rawItems {
			inspectedItems = append(inspectedItems, decodedDataProperty{
				Key:       item.DataKey,
				DataType:  item.DataType,
				TypeLabel: formatDataTypeLabel(item.DataType),
				Value:     decodeEventDataValue(item),
				CreatedAt: item.CreatedAt,
			})
		}
	}

	detailPath := "/websites/" + websiteID.String() + "/sessions/" + sessionID.String()
	activityRows := make([]sessionActivityViewRow, 0, len(activity))
	for _, act := range activity {
		typeLbl := i18n.T(loc, "events.typePageview")
		pillCls := "oidc"
		mainDisp := act.URLPath
		if act.URLQuery != "" {
			mainDisp += "?" + act.URLQuery
		}
		if mainDisp == "" {
			mainDisp = "/"
		}
		if act.EventType == 2 {
			typeLbl = i18n.T(loc, "events.typeCustom")
			pillCls = "active"
			if act.EventName != "" {
				if act.URLPath != "" {
					mainDisp = act.EventName + " (" + act.URLPath + ")"
				} else {
					mainDisp = act.EventName
				}
			}
		}

		inspectHref := ""
		if act.HasData {
			inspectHref = detailPath + "?inspect=" + url.QueryEscape(act.EventID.String())
		}

		activityRows = append(activityRows, sessionActivityViewRow{
			CreatedAt:      act.CreatedAt,
			EventID:        act.EventID,
			VisitID:        act.VisitID,
			EventType:      act.EventType,
			TypeLabel:      typeLbl,
			PillClass:      pillCls,
			EventName:      act.EventName,
			URLPath:        act.URLPath,
			URLQuery:       act.URLQuery,
			DisplayMain:    mainDisp,
			ReferrerDomain: act.ReferrerDomain,
			Hostname:       act.Hostname,
			HasData:        act.HasData,
			InspectHref:    inspectHref,
			IsInspected:    inspectID != uuid.Nil && act.EventID == inspectID,
		})
	}

	propRows := make([]decodedDataProperty, 0, len(sessProps))
	for _, sp := range sessProps {
		propRows = append(propRows, decodedDataProperty{
			Key:       sp.DataKey,
			DataType:  sp.DataType,
			TypeLabel: formatDataTypeLabel(sp.DataType),
			Value:     decodeSessionDataValue(sp),
			CreatedAt: sp.CreatedAt,
		})
	}

	ctryName := countryLabel(loc, detail.Country)
	locLabel := ctryName
	if detail.City != "" {
		if locLabel != "" {
			locLabel += " · " + detail.City
		} else {
			locLabel = detail.City
		}
	}
	if locLabel == "" {
		locLabel = "-"
	}

	hasCollision := len(detail.DistinctIDs) > 1
	isStitched := !hasCollision && (detail.StitchedSessionCount > 1 || detail.DistinctID != "" || len(detail.DistinctIDs) == 1)

	inspectedIDStr := ""
	if inspectID != uuid.Nil {
		inspectedIDStr = inspectID.String()
	}

	data := websiteSessionDetailPageData{
		chromeData:       chrome,
		Site:             current,
		Item:             current,
		Website:          current.Website,
		SubTabs:          buildWebsiteSubTabs(loc, websiteID, "sessions"),
		Detail:           detail,
		CountryName:      ctryName,
		LocationLabel:    locLabel,
		ClientSummary:    formatClientSummary(detail.Browser, detail.OS, detail.Device),
		IsStitched:       isStitched,
		HasCollision:     hasCollision,
		Activity:         activityRows,
		Properties:       propRows,
		InspectedEventID: inspectedIDStr,
		InspectedItems:   inspectedItems,
		ClearInspectHref: detailPath,
		BackHref:         "/websites/" + websiteID.String() + "/sessions",
		DeleteAction:     detailPath + "/delete",
	}
	renderPage(w, http.StatusOK, "website_session_detail", data)
}

func (h *handler) handleWebsiteSessionDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	sessionID, err := uuid.Parse(r.PathValue("sessionId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	if err := h.d.Service.DeleteWebsiteSession(r.Context(), p, websiteID, sessionID); err != nil {
		h.handleServiceError(w, r, p, err)
		return
	}

	http.Redirect(w, r, "/websites/"+websiteID.String()+"/sessions?notice=deleted", http.StatusSeeOther)
}

func (h *handler) handleServiceError(w http.ResponseWriter, r *http.Request, p domain.Principal, err error) {
	h.writeServiceHTTPError(w, r, p, err)
}

func comparisonSubLabel(loc, compare string) string {
	switch compare {
	case "prev":
		return i18n.T(loc, "analytics.vsPrevious")
	case "yoy":
		return i18n.T(loc, "analytics.vsLastYear")
	default:
		return ""
	}
}

func parsePositiveIntParam(raw string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		if errors.Is(err, strconv.ErrRange) && n > 0 {
			return maxSSRPage
		}
		return fallback
	}
	if n < 1 {
		return fallback
	}
	if n > maxSSRPage {
		return maxSSRPage
	}
	return n
}

func calcTotalPages(totalCount, pageSize int) int {
	if totalCount <= 0 || pageSize <= 0 {
		return 1
	}
	return (totalCount + pageSize - 1) / pageSize
}

func formatClientSummary(browser, osName, device string) string {
	parts := make([]string, 0, 3)
	for _, s := range []string{browser, osName, device} {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " · ")
}

func decodeEventDataValue(item domain.EventDataItem) string {
	return decodeTypedDataValue(item.DataType, item.StringValue, item.NumberValue, item.DateValue)
}

func decodeSessionDataValue(item domain.SessionDataPropertyRow) string {
	return decodeTypedDataValue(item.DataType, item.StringValue, item.NumberValue, item.DateValue)
}

func decodeTypedDataValue(dataType int16, strVal *string, numVal *float64, dateVal *time.Time) string {
	switch dataType {
	case store.DataTypeNumber:
		if numVal != nil {
			return formatFloat(*numVal)
		}
		if strVal != nil {
			return strings.ReplaceAll(*strVal, ".0000", "")
		}
	case store.DataTypeDate:
		if dateVal != nil && !dateVal.IsZero() {
			return dateVal.UTC().Format("2006-01-02 15:04:05 UTC")
		}
		if strVal != nil {
			return *strVal
		}
	default:
		if strVal != nil {
			return *strVal
		}
		if numVal != nil {
			return formatFloat(*numVal)
		}
		if dateVal != nil && !dateVal.IsZero() {
			return dateVal.UTC().Format("2006-01-02 15:04:05 UTC")
		}
	}
	return ""
}
