package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/i18n"
	"github.com/crueber/fathom/internal/service"
	"github.com/google/uuid"
)

type replayTableRow struct {
	ReplayID        uuid.UUID
	VisitID         uuid.UUID
	ShortID         string
	DetailHref      string
	DeleteAction    string
	EntryPage       string
	Client          string
	Country         string
	CountryName     string
	EventCount      int
	DurationSeconds int64
	StartedAt       time.Time
	IsSaved         bool
	SavedName       string
	SavedNotes      string
}

type replaySavedFilterOption struct {
	Key    string
	Label  string
	Href   string
	Active bool
}

type replayDeviceOption struct {
	Value    string
	Label    string
	Selected bool
}

type replayEventPreviewRow struct {
	Index    int
	Offset   string
	Type     string
	Target   string
	Viewport string
}

type websiteReplaysPageData struct {
	chromeData
	Site             SiteItem
	Item             SiteItem
	Website          domain.Website
	SubTabs          []websiteSubTab
	Range            string
	Timezone         string
	Device           string
	SavedOnly        bool
	SearchQuery      string
	RecorderEnabled  bool
	Ranges           []rangeOption
	SavedFilters     []replaySavedFilterOption
	DeviceOptions    []replayDeviceOption
	Replays          []replayTableRow
	Page             int
	TotalPages       int
	TotalCount       int
	PrevHref         string
	NextHref         string
	ClearFiltersHref string
	SettingsHref     string
	FlashMessage     string
	ErrorMessage     string
}

type websiteReplayDetailPageData struct {
	chromeData
	Site          SiteItem
	Item          SiteItem
	Website       domain.Website
	SubTabs       []websiteSubTab
	Detail        domain.ReplayDetail
	ShortID       string
	ClientSummary string
	CountryName   string
	EventsJSON    string
	EventCount    int
	EventSteps    []replayEventPreviewRow
	BackHref      string
	SaveAction    string
	UnsaveAction  string
	DeleteAction  string
	FormName      string
	FormNotes     string
	FlashMessage  string
	ErrorMessage  string
}

type heatmapModeOption struct {
	Key    string
	Label  string
	Href   string
	Active bool
}

type heatmapPageOption struct {
	URLPath  string
	Clicks   int64
	Scrolls  int64
	Selected bool
}

type heatmapGridCell struct {
	Col       int
	Row       int
	XStart    int
	XEnd      int
	YStart    int
	YEnd      int
	Count     int64
	TierClass string
	AriaLabel string
}

type heatmapGridRow struct {
	YLabel string
	Cells  []heatmapGridCell
}

type heatmapScrollBandRow struct {
	Band  string
	Label string
	Count int64
	Pct   float64
}

type websiteHeatmapsPageData struct {
	chromeData
	Site             SiteItem
	Item             SiteItem
	Website          domain.Website
	SubTabs          []websiteSubTab
	Range            string
	Timezone         string
	Mode             string
	Device           string
	SelectedPath     string
	Ranges           []rangeOption
	ModeOptions      []heatmapModeOption
	DeviceOptions    []replayDeviceOption
	Pages            []heatmapPageOption
	Summary          domain.HeatmapSummary
	HasData          bool
	GridRows         []heatmapGridRow
	GridXLabels      []string
	TopBuckets       []domain.HeatmapBucket
	ScrollBandRows   []heatmapScrollBandRow
	ScrollFunnelSVG  template.HTML
	ClearFiltersHref string
}

type errorStatusFilterTab struct {
	Key    string
	Label  string
	Href   string
	Active bool
}

type errorIssueRow struct {
	ID          uuid.UUID
	DetailHref  string
	ErrorType   string
	Message     string
	Status      string
	StatusLabel string
	PillClass   string
	Occurrences int
	FirstSeenAt time.Time
	LastSeenAt  time.Time
}

type errorOccurrenceRow struct {
	ID          uuid.UUID
	CreatedAt   time.Time
	URLPath     string
	Client      string
	Country     string
	CountryName string
	Release     string
	Environment string
	Severity    string
	Message     string
}

type websiteErrorsPageData struct {
	chromeData
	Site             SiteItem
	Item             SiteItem
	Website          domain.Website
	SubTabs          []websiteSubTab
	Range            string
	Timezone         string
	Status           string
	SearchQuery      string
	Ranges           []rangeOption
	StatusTabs       []errorStatusFilterTab
	KPIs             []kpiCardData
	ErrorSeriesSVG   template.HTML
	Issues           []errorIssueRow
	Page             int
	TotalPages       int
	TotalCount       int
	PrevHref         string
	NextHref         string
	ClearFiltersHref string
	FlashMessage     string
}

type websiteErrorDetailPageData struct {
	chromeData
	Site            SiteItem
	Item            SiteItem
	Website         domain.Website
	SubTabs         []websiteSubTab
	Issue           domain.ErrorIssue
	StatusLabel     string
	StatusPillClass string
	ParsedFrames    []domain.ErrorFrame
	Occurrences     []errorOccurrenceRow
	Page            int
	TotalPages      int
	TotalCount      int
	PrevHref        string
	NextHref        string
	BackHref        string
	StatusAction    string
	DeleteAction    string
	FlashMessage    string
	ErrorMessage    string
}

func formatRatePercent(rate float64) string {
	pct := rate * 100.0
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	rounded := math.Round(pct*100) / 100
	if math.Abs(rounded-math.Round(rounded)) < 1e-9 {
		return strconv.Itoa(int(math.Round(rounded)))
	}
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

func parseSampleRateInput(raw string, fallback float64) (float64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback, true
	}
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
		return 0, false
	}
	return v / 100.0, true
}

func normalizeRecorderDevice(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "desktop", "mobile", "tablet":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func buildReplayDeviceOptions(loc, selected string) []replayDeviceOption {
	return []replayDeviceOption{
		{Value: "", Label: i18n.T(loc, "replays.filter.allDevices"), Selected: selected == ""},
		{Value: "desktop", Label: i18n.T(loc, "replays.filter.desktop"), Selected: selected == "desktop"},
		{Value: "mobile", Label: i18n.T(loc, "replays.filter.mobile"), Selected: selected == "mobile"},
		{Value: "tablet", Label: i18n.T(loc, "replays.filter.tablet"), Selected: selected == "tablet"},
	}
}

func (h *handler) renderWebsiteSettingsWithRecorderForm(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	websiteID uuid.UUID,
	status int,
	errMsg string,
	recorderEnabled bool,
	replayCfg domain.ReplayConfig,
	sampleRatePct, heatmapSampleRatePct string,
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
		RecorderEnabled:      recorderEnabled,
		ReplayConfig:         replayCfg,
		SampleRatePct:        sampleRatePct,
		HeatmapSampleRatePct: heatmapSampleRatePct,
		MCPEnabled:           h.d.Config.MCPEnabled,
		MCPEndpointURL:       baseURL + "/mcp",
		TransferOptions:      transferOpts,
		ErrorMessage:         errMsg,
	}
	renderPage(w, status, "website_settings", data)
}

func (h *handler) handleWebsiteRecorderSettingsPost(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)

	recorderEnabled := parseCheckbox(r.FormValue("recorderEnabled"))
	replayEnabled := parseCheckbox(r.FormValue("replayEnabled"))
	heatmapEnabled := parseCheckbox(r.FormValue("heatmapEnabled"))
	rawSampleRate := strings.TrimSpace(r.FormValue("sampleRate"))
	rawHeatmapSampleRate := strings.TrimSpace(r.FormValue("heatmapSampleRate"))
	maskLevel := strings.ToLower(strings.TrimSpace(r.FormValue("maskLevel")))
	blockSelector := strings.TrimSpace(r.FormValue("blockSelector"))

	sampleRate, okSample := parseSampleRateInput(rawSampleRate, 1.0)
	heatmapSampleRate, okHeatmap := parseSampleRateInput(rawHeatmapSampleRate, 1.0)

	displaySampleRate := rawSampleRate
	if displaySampleRate == "" && okSample {
		displaySampleRate = formatRatePercent(sampleRate)
	}
	displayHeatmapSampleRate := rawHeatmapSampleRate
	if displayHeatmapSampleRate == "" && okHeatmap {
		displayHeatmapSampleRate = formatRatePercent(heatmapSampleRate)
	}

	maxDuration := domain.DefaultReplayMaxDuration
	var durErr error
	if rawDur := strings.TrimSpace(r.FormValue("maxDuration")); rawDur != "" {
		parsedDur, dErr := strconv.Atoi(rawDur)
		if dErr != nil {
			durErr = dErr
		} else {
			maxDuration = parsedDur
		}
	}

	cfg := domain.ReplayConfig{
		ReplayEnabled:     replayEnabled,
		HeatmapEnabled:    heatmapEnabled,
		SampleRate:        sampleRate,
		HeatmapSampleRate: heatmapSampleRate,
		MaskLevel:         maskLevel,
		MaxDuration:       maxDuration,
		BlockSelector:     blockSelector,
	}

	if !okSample || !okHeatmap || durErr != nil {
		h.renderWebsiteSettingsWithRecorderForm(
			w, r, p, websiteID, http.StatusUnprocessableEntity, i18n.T(loc, "err.validation"),
			recorderEnabled, cfg, displaySampleRate, displayHeatmapSampleRate,
		)
		return
	}

	if _, err := h.d.Service.UpdateWebsiteRecorderConfig(r.Context(), p, websiteID, recorderEnabled, cfg); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		status := httpStatusForServiceErr(err)
		if errors.Is(err, domain.ErrValidation) {
			status = http.StatusUnprocessableEntity
		}
		h.renderWebsiteSettingsWithRecorderForm(
			w, r, p, websiteID, status, friendlyServiceErr(loc, err),
			recorderEnabled, cfg, displaySampleRate, displayHeatmapSampleRate,
		)
		return
	}

	http.Redirect(w, r, "/websites/"+websiteID.String()+"/settings?notice=recorder_saved", http.StatusSeeOther)
}

func (h *handler) handleWebsiteReplays(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	aw, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	params := parseAnalyticsQuery(r)
	q := r.URL.Query()
	device := normalizeRecorderDevice(q.Get("device"))
	savedOnly := parseCheckbox(q.Get("saved"))
	searchQuery := strings.TrimSpace(q.Get("q"))
	page := parsePositiveIntParam(q.Get("page"), 1)

	var flashMsg string
	switch q.Get("notice") {
	case "deleted":
		flashMsg = i18n.T(loc, "replays.deletedNotice")
	case "saved":
		flashMsg = i18n.T(loc, "replays.savedNotice")
	case "unsaved":
		flashMsg = i18n.T(loc, "replays.unsavedNotice")
	}

	basePath := "/websites/" + websiteID.String() + "/replays"
	buildReplaysURL := func(override func(*url.Values)) string {
		v := url.Values{}
		v.Set("range", params.Range)
		if params.Timezone != "" && params.Timezone != "UTC" {
			v.Set("tz", params.Timezone)
		}
		if device != "" {
			v.Set("device", device)
		}
		if savedOnly {
			v.Set("saved", "1")
		}
		if searchQuery != "" {
			v.Set("q", searchQuery)
		}
		if page > 1 {
			v.Set("page", strconv.Itoa(page))
		}
		if override != nil {
			override(&v)
		}
		return basePath + "?" + v.Encode()
	}

	startAt := params.StartAt
	endAt := params.EndAt
	res, err := h.d.Service.ListReplays(r.Context(), p, websiteID, domain.ReplayListQuery{
		StartAt:   &startAt,
		EndAt:     &endAt,
		Device:    device,
		SavedOnly: savedOnly,
		Search:    searchQuery,
		Page:      page,
		PageSize:  eventsSessionsPageSize,
	})
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	rows := make([]replayTableRow, 0, len(res.Data))
	for _, item := range res.Data {
		visitStr := item.VisitID.String()
		shortID := visitStr
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		entryPage := strings.TrimSpace(item.EntryPage)
		if entryPage == "" {
			entryPage = "/"
		}
		rows = append(rows, replayTableRow{
			ReplayID:        item.ReplayID,
			VisitID:         item.VisitID,
			ShortID:         shortID,
			DetailHref:      basePath + "/" + visitStr,
			DeleteAction:    basePath + "/" + visitStr + "/delete",
			EntryPage:       entryPage,
			Client:          formatClientSummary(item.Browser, item.OS, item.Device),
			Country:         item.Country,
			CountryName:     countryLabel(loc, item.Country),
			EventCount:      item.EventCount,
			DurationSeconds: item.DurationSeconds,
			StartedAt:       item.StartedAt,
			IsSaved:         item.IsSaved,
			SavedName:       item.SavedName,
			SavedNotes:      item.SavedNotes,
		})
	}

	ranges := []rangeOption{
		{Key: "24h", Label: i18n.T(loc, "analytics.range.24h"), Href: buildReplaysURL(func(v *url.Values) { v.Set("range", "24h"); v.Del("page") }), Active: params.Range == "24h"},
		{Key: "7d", Label: i18n.T(loc, "analytics.range.7d"), Href: buildReplaysURL(func(v *url.Values) { v.Set("range", "7d"); v.Del("page") }), Active: params.Range == "7d"},
		{Key: "30d", Label: i18n.T(loc, "analytics.range.30d"), Href: buildReplaysURL(func(v *url.Values) { v.Set("range", "30d"); v.Del("page") }), Active: params.Range == "30d"},
		{Key: "90d", Label: i18n.T(loc, "analytics.range.90d"), Href: buildReplaysURL(func(v *url.Values) { v.Set("range", "90d"); v.Del("page") }), Active: params.Range == "90d"},
	}

	savedFilters := []replaySavedFilterOption{
		{Key: "all", Label: i18n.T(loc, "replays.filter.all"), Href: buildReplaysURL(func(v *url.Values) { v.Del("saved"); v.Del("page") }), Active: !savedOnly},
		{Key: "saved", Label: i18n.T(loc, "replays.filter.savedOnly"), Href: buildReplaysURL(func(v *url.Values) { v.Set("saved", "1"); v.Del("page") }), Active: savedOnly},
	}

	totalPages := calcTotalPages(res.Total, eventsSessionsPageSize)
	var prevHref, nextHref string
	if page > 1 {
		prevPage := page - 1
		prevHref = buildReplaysURL(func(v *url.Values) {
			if prevPage <= 1 {
				v.Del("page")
			} else {
				v.Set("page", strconv.Itoa(prevPage))
			}
		})
	}
	if page < totalPages {
		nextPage := page + 1
		nextHref = buildReplaysURL(func(v *url.Values) {
			v.Set("page", strconv.Itoa(nextPage))
		})
	}

	data := websiteReplaysPageData{
		chromeData:       chrome,
		Site:             current,
		Item:             current,
		Website:          current.Website,
		SubTabs:          buildWebsiteSubTabs(loc, websiteID, "replays"),
		Range:            params.Range,
		Timezone:         params.Timezone,
		Device:           device,
		SavedOnly:        savedOnly,
		SearchQuery:      searchQuery,
		RecorderEnabled:  aw.Website.RecorderEnabled,
		Ranges:           ranges,
		SavedFilters:     savedFilters,
		DeviceOptions:    buildReplayDeviceOptions(loc, device),
		Replays:          rows,
		Page:             page,
		TotalPages:       totalPages,
		TotalCount:       res.Total,
		PrevHref:         prevHref,
		NextHref:         nextHref,
		ClearFiltersHref: basePath + "?range=" + url.QueryEscape(params.Range),
		SettingsHref:     "/websites/" + websiteID.String() + "/settings",
		FlashMessage:     flashMsg,
	}
	renderPage(w, http.StatusOK, "website_replays", data)
}

func (h *handler) handleWebsiteReplayDetail(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	replayID, err := uuid.Parse(r.PathValue("replayId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	switch r.URL.Query().Get("notice") {
	case "saved":
		flashMsg = i18n.T(loc, "replays.savedNotice")
	case "unsaved":
		flashMsg = i18n.T(loc, "replays.unsavedNotice")
	}
	h.renderWebsiteReplayDetailPage(w, r, p, websiteID, replayID, http.StatusOK, "", "", false, flashMsg, "")
}

func (h *handler) renderWebsiteReplayDetailPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	websiteID, replayID uuid.UUID,
	status int,
	formName, formNotes string,
	preserveForm bool,
	flashMsg, errMsg string,
) {
	_, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	detail, err := h.d.Service.GetReplay(r.Context(), p, websiteID, replayID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	eventsBytes, err := json.Marshal(detail.Events)
	if err != nil || string(eventsBytes) == "null" {
		eventsBytes = []byte("[]")
	}

	steps := extractReplayEventPreview(detail.Events)

	visitStr := detail.Summary.VisitID.String()
	shortID := visitStr
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}

	if !preserveForm {
		formName = detail.Summary.SavedName
		formNotes = detail.Summary.SavedNotes
	}

	detailBase := "/websites/" + websiteID.String() + "/replays/" + visitStr
	data := websiteReplayDetailPageData{
		chromeData:    chrome,
		Site:          current,
		Item:          current,
		Website:       current.Website,
		SubTabs:       buildWebsiteSubTabs(loc, websiteID, "replays"),
		Detail:        detail,
		ShortID:       shortID,
		ClientSummary: formatClientSummary(detail.Summary.Browser, detail.Summary.OS, detail.Summary.Device),
		CountryName:   countryLabel(loc, detail.Summary.Country),
		EventsJSON:    string(eventsBytes),
		EventCount:    len(detail.Events),
		EventSteps:    steps,
		BackHref:      "/websites/" + websiteID.String() + "/replays",
		SaveAction:    detailBase + "/save",
		UnsaveAction:  detailBase + "/unsave",
		DeleteAction:  detailBase + "/delete",
		FormName:      formName,
		FormNotes:     formNotes,
		FlashMessage:  flashMsg,
		ErrorMessage:  errMsg,
	}
	renderPage(w, status, "website_replay_detail", data)
}

func extractReplayEventPreview(rawEvents []json.RawMessage) []replayEventPreviewRow {
	if len(rawEvents) == 0 {
		return nil
	}
	type rawEvent struct {
		Type      string `json:"type"`
		Timestamp int64  `json:"timestamp"`
		URL       string `json:"url"`
		Selector  string `json:"selector"`
		ViewportW int    `json:"viewportW"`
		ViewportH int    `json:"viewportH"`
	}
	var firstTS int64
	out := make([]replayEventPreviewRow, 0, min(len(rawEvents), 100))
	for idx, raw := range rawEvents {
		if idx >= 100 {
			break
		}
		var ev rawEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			out = append(out, replayEventPreviewRow{
				Index:  idx + 1,
				Offset: "0s",
				Type:   "event",
			})
			continue
		}
		if idx == 0 && ev.Timestamp > 0 {
			firstTS = ev.Timestamp
		}
		offsetStr := "0s"
		if firstTS > 0 && ev.Timestamp >= firstTS {
			sec := (ev.Timestamp - firstTS) / 1000
			offsetStr = formatDurationSec(sec)
		}
		evType := strings.TrimSpace(ev.Type)
		if evType == "" {
			evType = "event"
		}
		target := strings.TrimSpace(ev.Selector)
		if target == "" {
			target = strings.TrimSpace(ev.URL)
		}
		vp := ""
		if ev.ViewportW > 0 && ev.ViewportH > 0 {
			vp = fmt.Sprintf("%dx%d", ev.ViewportW, ev.ViewportH)
		}
		out = append(out, replayEventPreviewRow{
			Index:    idx + 1,
			Offset:   offsetStr,
			Type:     evType,
			Target:   target,
			Viewport: vp,
		})
	}
	return out
}

func (h *handler) handleWebsiteReplaySave(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	replayID, err := uuid.Parse(r.PathValue("replayId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	notes := strings.TrimSpace(r.FormValue("notes"))

	if _, err := h.d.Service.SaveReplay(r.Context(), p, websiteID, replayID, name, notes); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		h.renderWebsiteReplayDetailPage(w, r, p, websiteID, replayID, httpStatusForServiceErr(err), name, notes, true, "", friendlyServiceErr(loc, err))
		return
	}

	http.Redirect(w, r, "/websites/"+websiteID.String()+"/replays/"+replayID.String()+"?notice=saved", http.StatusSeeOther)
}

func (h *handler) handleWebsiteReplayUnsave(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	replayID, err := uuid.Parse(r.PathValue("replayId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	if err := h.d.Service.UnsaveReplay(r.Context(), p, websiteID, replayID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	http.Redirect(w, r, "/websites/"+websiteID.String()+"/replays/"+replayID.String()+"?notice=unsaved", http.StatusSeeOther)
}

func (h *handler) handleWebsiteReplayDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	replayID, err := uuid.Parse(r.PathValue("replayId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	if err := h.d.Service.DeleteReplay(r.Context(), p, websiteID, replayID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	http.Redirect(w, r, "/websites/"+websiteID.String()+"/replays?notice=deleted", http.StatusSeeOther)
}

func (h *handler) handleWebsiteHeatmaps(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
	device := normalizeRecorderDevice(q.Get("device"))
	mode := strings.ToLower(strings.TrimSpace(q.Get("mode")))
	if mode != "scroll" {
		mode = "click"
	}
	selectedPath := strings.TrimSpace(q.Get("path"))
	if selectedPath == "" {
		selectedPath = strings.TrimSpace(q.Get("urlPath"))
	}

	pages, err := h.d.Service.ListHeatmapPages(r.Context(), p, websiteID, params.StartAt, params.EndAt, device, 50)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	if selectedPath == "" && len(pages) > 0 {
		selectedPath = pages[0].URLPath
	}

	var summary domain.HeatmapSummary
	if selectedPath != "" {
		summary, err = h.d.Service.GetHeatmapSummary(r.Context(), p, websiteID, selectedPath, params.StartAt, params.EndAt, device)
		if err != nil {
			h.writeServiceHTTPError(w, r, p, err)
			return
		}
	}

	basePath := "/websites/" + websiteID.String() + "/heatmaps"
	buildHeatmapsURL := func(override func(*url.Values)) string {
		v := url.Values{}
		v.Set("range", params.Range)
		if params.Timezone != "" && params.Timezone != "UTC" {
			v.Set("tz", params.Timezone)
		}
		if mode != "click" {
			v.Set("mode", mode)
		}
		if device != "" {
			v.Set("device", device)
		}
		if selectedPath != "" {
			v.Set("path", selectedPath)
		}
		if override != nil {
			override(&v)
		}
		return basePath + "?" + v.Encode()
	}

	ranges := []rangeOption{
		{Key: "24h", Label: i18n.T(loc, "analytics.range.24h"), Href: buildHeatmapsURL(func(v *url.Values) { v.Set("range", "24h") }), Active: params.Range == "24h"},
		{Key: "7d", Label: i18n.T(loc, "analytics.range.7d"), Href: buildHeatmapsURL(func(v *url.Values) { v.Set("range", "7d") }), Active: params.Range == "7d"},
		{Key: "30d", Label: i18n.T(loc, "analytics.range.30d"), Href: buildHeatmapsURL(func(v *url.Values) { v.Set("range", "30d") }), Active: params.Range == "30d"},
		{Key: "90d", Label: i18n.T(loc, "analytics.range.90d"), Href: buildHeatmapsURL(func(v *url.Values) { v.Set("range", "90d") }), Active: params.Range == "90d"},
	}

	modeOptions := []heatmapModeOption{
		{Key: "click", Label: i18n.T(loc, "heatmaps.mode.click"), Href: buildHeatmapsURL(func(v *url.Values) { v.Del("mode") }), Active: mode == "click"},
		{Key: "scroll", Label: i18n.T(loc, "heatmaps.mode.scroll"), Href: buildHeatmapsURL(func(v *url.Values) { v.Set("mode", "scroll") }), Active: mode == "scroll"},
	}

	pageOpts := make([]heatmapPageOption, 0, len(pages)+1)
	seenSelected := false
	for _, pg := range pages {
		isSel := pg.URLPath == selectedPath
		if isSel {
			seenSelected = true
		}
		pageOpts = append(pageOpts, heatmapPageOption{
			URLPath:  pg.URLPath,
			Clicks:   pg.Clicks,
			Scrolls:  pg.Scrolls,
			Selected: isSel,
		})
	}
	if selectedPath != "" && !seenSelected {
		pageOpts = append([]heatmapPageOption{{
			URLPath:  selectedPath,
			Selected: true,
		}}, pageOpts...)
	}

	gridRows := buildHeatmapDensityGrid(summary.Buckets)
	gridXLabels := []string{"0%", "10%", "20%", "30%", "40%", "50%", "60%", "70%", "80%", "90%"}

	topBuckets := summary.Buckets
	if len(topBuckets) > 12 {
		topBuckets = topBuckets[:12]
	}

	scrollRows := buildScrollBandRows(loc, summary.ScrollBands, summary.TotalScrolls)
	scrollSVG := BuildScrollFunnelSVG(loc, scrollRows)
	hasData := summary.TotalClicks > 0 || summary.TotalScrolls > 0 || len(summary.Buckets) > 0 || len(summary.TopSelectors) > 0

	data := websiteHeatmapsPageData{
		chromeData:       chrome,
		Site:             current,
		Item:             current,
		Website:          current.Website,
		SubTabs:          buildWebsiteSubTabs(loc, websiteID, "heatmaps"),
		Range:            params.Range,
		Timezone:         params.Timezone,
		Mode:             mode,
		Device:           device,
		SelectedPath:     selectedPath,
		Ranges:           ranges,
		ModeOptions:      modeOptions,
		DeviceOptions:    buildReplayDeviceOptions(loc, device),
		Pages:            pageOpts,
		Summary:          summary,
		HasData:          hasData,
		GridRows:         gridRows,
		GridXLabels:      gridXLabels,
		TopBuckets:       topBuckets,
		ScrollBandRows:   scrollRows,
		ScrollFunnelSVG:  scrollSVG,
		ClearFiltersHref: basePath + "?range=" + url.QueryEscape(params.Range),
	}
	renderPage(w, http.StatusOK, "website_heatmaps", data)
}

func buildHeatmapDensityGrid(buckets []domain.HeatmapBucket) []heatmapGridRow {
	var counts [10][10]int64
	var maxCnt int64
	for _, b := range buckets {
		col := b.XPct / 10
		if col < 0 {
			col = 0
		} else if col > 9 {
			col = 9
		}
		row := b.YPct / 10
		if row < 0 {
			row = 0
		} else if row > 9 {
			row = 9
		}
		counts[row][col] += b.Count
		if counts[row][col] > maxCnt {
			maxCnt = counts[row][col]
		}
	}

	rows := make([]heatmapGridRow, 10)
	for r := 0; r < 10; r++ {
		yStart := r * 10
		yEnd := yStart + 10
		cells := make([]heatmapGridCell, 10)
		for c := 0; c < 10; c++ {
			xStart := c * 10
			xEnd := xStart + 10
			cnt := counts[r][c]
			tier := "heat-tier-0"
			if cnt > 0 && maxCnt > 0 {
				ratio := float64(cnt) / float64(maxCnt)
				switch {
				case ratio >= 0.8:
					tier = "heat-tier-5"
				case ratio >= 0.6:
					tier = "heat-tier-4"
				case ratio >= 0.4:
					tier = "heat-tier-3"
				case ratio >= 0.2:
					tier = "heat-tier-2"
				default:
					tier = "heat-tier-1"
				}
			}
			cells[c] = heatmapGridCell{
				Col:       c,
				Row:       r,
				XStart:    xStart,
				XEnd:      xEnd,
				YStart:    yStart,
				YEnd:      yEnd,
				Count:     cnt,
				TierClass: tier,
				AriaLabel: fmt.Sprintf("X %d-%d%% Y %d-%d%%: %s", xStart, xEnd, yStart, yEnd, formatInt64(cnt)),
			}
		}
		rows[r] = heatmapGridRow{
			YLabel: fmt.Sprintf("%d%%", yStart),
			Cells:  cells,
		}
	}
	return rows
}

func buildScrollBandRows(loc string, bands []domain.HeatmapScrollBand, totalScrolls int64) []heatmapScrollBandRow {
	bandKeys := map[string]string{
		"0-25%":   "heatmaps.scroll.band0_25",
		"25-50%":  "heatmaps.scroll.band25_50",
		"50-75%":  "heatmaps.scroll.band50_75",
		"75-100%": "heatmaps.scroll.band75_100",
	}
	countsByBand := make(map[string]int64, 4)
	for _, b := range bands {
		countsByBand[b.Band] = b.Count
	}
	den := totalScrolls
	if den <= 0 {
		for _, c := range countsByBand {
			den += c
		}
	}
	order := []string{"0-25%", "25-50%", "50-75%", "75-100%"}
	out := make([]heatmapScrollBandRow, 0, 4)
	for _, band := range order {
		cnt := countsByBand[band]
		var pct float64
		if den > 0 {
			pct = (float64(cnt) / float64(den)) * 100.0
		}
		out = append(out, heatmapScrollBandRow{
			Band:  band,
			Label: i18n.T(loc, bandKeys[band]),
			Count: cnt,
			Pct:   pct,
		})
	}
	return out
}

// BuildScrollFunnelSVG renders an accessible 4-band scroll depth SVG bar chart.
func BuildScrollFunnelSVG(locale string, bands []heatmapScrollBandRow) template.HTML {
	var maxCnt int64 = 1
	hasPositive := false
	for _, b := range bands {
		if b.Count > 0 {
			hasPositive = true
		}
		if b.Count > maxCnt {
			maxCnt = b.Count
		}
	}
	if !hasPositive {
		return ""
	}

	const (
		W    = 620.0
		H    = 176.0
		padT = 14.0
		padE = 78.0
		padB = 14.0
		padS = 132.0
		gap  = 10.0
	)
	plotW := W - padS - padE
	plotH := H - padT - padB
	rowH := (plotH - 3*gap) / 4.0

	colors := []string{"var(--teal)", "var(--indigo)", "var(--gold)", "var(--gold-strong)"}

	var b strings.Builder
	b.Grow(2048)
	fmt.Fprintf(&b, `<svg class="chart-svg" viewBox="0 0 %.0f %.0f" role="group" aria-label="%s">`,
		W, H, template.HTMLEscapeString(i18n.T(locale, "heatmaps.scroll.title")))

	for i, band := range bands {
		if i >= 4 {
			break
		}
		y := padT + float64(i)*(rowH+gap)
		barW := (float64(band.Count) / float64(maxCnt)) * plotW
		if band.Count > 0 && barW < 6 {
			barW = 6
		}
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="end" fill="var(--text-muted)" font-size="11.5" font-weight="600">%s</text>`,
			padS-10, y+rowH/2+4, template.HTMLEscapeString(band.Label))
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="6" fill="var(--surface-subtle)" stroke="var(--border)"/>`,
			padS, y, plotW, rowH)
		if barW > 0 {
			tip := fmt.Sprintf("%s: %s (%.1f%%)", band.Label, formatInt64(band.Count), band.Pct)
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="6" fill="%s" tabindex="0" aria-label="%s"><title>%s</title></rect>`,
				padS, y, barW, rowH, colors[i%len(colors)], template.HTMLEscapeString(tip), template.HTMLEscapeString(tip))
		}
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="start" fill="var(--text)" font-size="11" class="num">%s (%.1f%%)</text>`,
			padS+plotW+8, y+rowH/2+4, formatInt64(band.Count), band.Pct)
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func errorStatusMeta(loc, status string) (string, string) {
	switch status {
	case domain.ErrorStatusResolved:
		return i18n.T(loc, "errors.status.resolved"), "resolved"
	case domain.ErrorStatusIgnored:
		return i18n.T(loc, "errors.status.ignored"), "ignored"
	default:
		return i18n.T(loc, "errors.status.unresolved"), "inactive"
	}
}

func (h *handler) handleWebsiteErrors(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
	status := strings.ToLower(strings.TrimSpace(q.Get("status")))
	if status != "" && !domain.IsValidErrorStatus(status) {
		status = ""
	}
	searchQuery := strings.TrimSpace(q.Get("q"))
	page := parsePositiveIntParam(q.Get("page"), 1)

	var flashMsg string
	if q.Get("notice") == "deleted" {
		flashMsg = i18n.T(loc, "errors.deletedNotice")
	}

	stats, err := h.d.Service.GetErrorStats(r.Context(), p, websiteID, params.StartAt, params.EndAt)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	series, err := h.d.Service.GetErrorSeries(r.Context(), p, websiteID, nil, params.StartAt, params.EndAt, params.Timezone, params.Unit)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	startAt := params.StartAt
	endAt := params.EndAt
	listRes, err := h.d.Service.ListErrorIssues(r.Context(), p, websiteID, domain.ErrorListQuery{
		Status:   status,
		StartAt:  &startAt,
		EndAt:    &endAt,
		Search:   searchQuery,
		Page:     page,
		PageSize: eventsSessionsPageSize,
	})
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	basePath := "/websites/" + websiteID.String() + "/errors"
	buildErrorsURL := func(override func(*url.Values)) string {
		v := url.Values{}
		v.Set("range", params.Range)
		if params.Timezone != "" && params.Timezone != "UTC" {
			v.Set("tz", params.Timezone)
		}
		if status != "" {
			v.Set("status", status)
		}
		if searchQuery != "" {
			v.Set("q", searchQuery)
		}
		if page > 1 {
			v.Set("page", strconv.Itoa(page))
		}
		if override != nil {
			override(&v)
		}
		return basePath + "?" + v.Encode()
	}

	ranges := []rangeOption{
		{Key: "24h", Label: i18n.T(loc, "analytics.range.24h"), Href: buildErrorsURL(func(v *url.Values) { v.Set("range", "24h"); v.Del("page") }), Active: params.Range == "24h"},
		{Key: "7d", Label: i18n.T(loc, "analytics.range.7d"), Href: buildErrorsURL(func(v *url.Values) { v.Set("range", "7d"); v.Del("page") }), Active: params.Range == "7d"},
		{Key: "30d", Label: i18n.T(loc, "analytics.range.30d"), Href: buildErrorsURL(func(v *url.Values) { v.Set("range", "30d"); v.Del("page") }), Active: params.Range == "30d"},
		{Key: "90d", Label: i18n.T(loc, "analytics.range.90d"), Href: buildErrorsURL(func(v *url.Values) { v.Set("range", "90d"); v.Del("page") }), Active: params.Range == "90d"},
	}

	statusTabs := []errorStatusFilterTab{
		{Key: "", Label: i18n.T(loc, "errors.status.all"), Href: buildErrorsURL(func(v *url.Values) { v.Del("status"); v.Del("page") }), Active: status == ""},
		{Key: domain.ErrorStatusUnresolved, Label: i18n.T(loc, "errors.status.unresolved"), Href: buildErrorsURL(func(v *url.Values) { v.Set("status", domain.ErrorStatusUnresolved); v.Del("page") }), Active: status == domain.ErrorStatusUnresolved},
		{Key: domain.ErrorStatusResolved, Label: i18n.T(loc, "errors.status.resolved"), Href: buildErrorsURL(func(v *url.Values) { v.Set("status", domain.ErrorStatusResolved); v.Del("page") }), Active: status == domain.ErrorStatusResolved},
		{Key: domain.ErrorStatusIgnored, Label: i18n.T(loc, "errors.status.ignored"), Href: buildErrorsURL(func(v *url.Values) { v.Set("status", domain.ErrorStatusIgnored); v.Del("page") }), Active: status == domain.ErrorStatusIgnored},
	}

	kpis := []kpiCardData{
		{Key: "totalIssues", Label: i18n.T(loc, "errors.kpi.totalIssues"), Value: formatInt64(stats.TotalIssues)},
		{Key: "unresolved", Label: i18n.T(loc, "errors.kpi.unresolved"), Value: formatInt64(stats.UnresolvedIssues)},
		{Key: "resolved", Label: i18n.T(loc, "errors.kpi.resolved"), Value: formatInt64(stats.ResolvedIssues)},
		{Key: "ignored", Label: i18n.T(loc, "errors.kpi.ignored"), Value: formatInt64(stats.IgnoredIssues)},
		{Key: "totalEvents", Label: i18n.T(loc, "errors.kpi.totalEvents"), Value: formatInt64(stats.TotalEvents)},
		{Key: "affectedSessions", Label: i18n.T(loc, "errors.kpi.affectedSessions"), Value: formatInt64(stats.AffectedSessions)},
	}

	issues := make([]errorIssueRow, 0, len(listRes.Data))
	for _, iss := range listRes.Data {
		sLabel, sPill := errorStatusMeta(loc, iss.Status)
		issues = append(issues, errorIssueRow{
			ID:          iss.ID,
			DetailHref:  basePath + "/" + iss.ID.String(),
			ErrorType:   iss.ErrorType,
			Message:     iss.Message,
			Status:      iss.Status,
			StatusLabel: sLabel,
			PillClass:   sPill,
			Occurrences: iss.Occurrences,
			FirstSeenAt: iss.FirstSeenAt,
			LastSeenAt:  iss.LastSeenAt,
		})
	}

	totalPages := calcTotalPages(listRes.Total, eventsSessionsPageSize)
	var prevHref, nextHref string
	if page > 1 {
		prevPage := page - 1
		prevHref = buildErrorsURL(func(v *url.Values) {
			if prevPage <= 1 {
				v.Del("page")
			} else {
				v.Set("page", strconv.Itoa(prevPage))
			}
		})
	}
	if page < totalPages {
		nextPage := page + 1
		nextHref = buildErrorsURL(func(v *url.Values) {
			v.Set("page", strconv.Itoa(nextPage))
		})
	}

	data := websiteErrorsPageData{
		chromeData:       chrome,
		Site:             current,
		Item:             current,
		Website:          current.Website,
		SubTabs:          buildWebsiteSubTabs(loc, websiteID, "errors"),
		Range:            params.Range,
		Timezone:         params.Timezone,
		Status:           status,
		SearchQuery:      searchQuery,
		Ranges:           ranges,
		StatusTabs:       statusTabs,
		KPIs:             kpis,
		ErrorSeriesSVG:   BuildErrorSeriesSVG(loc, series),
		Issues:           issues,
		Page:             page,
		TotalPages:       totalPages,
		TotalCount:       listRes.Total,
		PrevHref:         prevHref,
		NextHref:         nextHref,
		ClearFiltersHref: basePath + "?range=" + url.QueryEscape(params.Range),
		FlashMessage:     flashMsg,
	}
	renderPage(w, http.StatusOK, "website_errors", data)
}

// BuildErrorSeriesSVG builds an accessible timeseries bar chart for error occurrences.
func BuildErrorSeriesSVG(locale string, points []domain.ErrorTimePoint) template.HTML {
	if len(points) == 0 {
		return ""
	}
	var maxVal int64
	hasPositive := false
	for _, pt := range points {
		if pt.Y > 0 {
			hasPositive = true
		}
		if pt.Y > maxVal {
			maxVal = pt.Y
		}
	}
	if !hasPositive {
		return ""
	}
	yMax := float64(maxVal) * 1.15
	if yMax < 4 {
		yMax = 4
	}

	const (
		W    = 640.0
		H    = 200.0
		padT = 14.0
		padE = 14.0
		padB = 28.0
		padS = 46.0
	)
	plotW := W - padS - padE
	plotH := H - padT - padB
	n := len(points)
	barStep := plotW / float64(n)
	barW := math.Min(36.0, math.Max(6.0, barStep*0.64))

	var b strings.Builder
	b.Grow(2048)
	fmt.Fprintf(&b, `<svg class="chart-svg" viewBox="0 0 %.0f %.0f" role="group" aria-label="%s">`,
		W, H, template.HTMLEscapeString(i18n.T(locale, "errors.title")))

	for _, ratio := range []float64{0, 0.25, 0.5, 0.75, 1} {
		y := padT + plotH*(1-ratio)
		val := int64(math.Round(yMax * ratio))
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="var(--border)" stroke-dasharray="3 4" stroke-width="1"/>`,
			padS, y, W-padE, y)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="end" fill="var(--text-dim)" font-size="10.5" class="num">%s</text>`,
			padS-8, y+4, formatInt64(val))
	}

	labels := make([]string, n)
	for i, pt := range points {
		labels[i] = formatSeriesTickLabel(pt.T)
	}
	for _, idx := range pickTickIndices(n, 5) {
		cx := padS + (float64(idx)+0.5)*barStep
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="var(--text-dim)" font-size="10.5" class="num">%s</text>`,
			cx, H-8, template.HTMLEscapeString(labels[idx]))
	}

	for i, pt := range points {
		if pt.Y <= 0 {
			continue
		}
		h := (float64(pt.Y) / yMax) * plotH
		if h < 3 {
			h = 3
		}
		x := padS + (float64(i)+0.5)*barStep - barW/2
		y := padT + plotH - h
		tip := fmt.Sprintf("%s: %s", labels[i], formatInt64(pt.Y))
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="2.5" fill="var(--negative)" opacity="0.88" tabindex="0" aria-label="%s"><title>%s</title></rect>`,
			x, y, barW, h, template.HTMLEscapeString(tip), template.HTMLEscapeString(tip))
	}

	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func (h *handler) handleWebsiteErrorDetail(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	issueID, err := uuid.Parse(r.PathValue("issueId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	_, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	issue, err := h.d.Service.GetErrorIssue(r.Context(), p, websiteID, issueID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	page := parsePositiveIntParam(r.URL.Query().Get("page"), 1)
	events, totalCount, err := h.d.Service.ListErrorEvents(r.Context(), p, websiteID, issueID, page, eventsSessionsPageSize)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	var parsedFrames []domain.ErrorFrame
	for _, ev := range events {
		if len(ev.Frames) > 0 {
			parsedFrames = ev.Frames
			break
		}
	}
	if len(parsedFrames) == 0 && strings.TrimSpace(issue.SampleStack) != "" {
		parsedFrames = service.ParseStackTrace(issue.SampleStack, current.Website.Domain)
	}

	occRows := make([]errorOccurrenceRow, 0, len(events))
	for _, ev := range events {
		urlPath := strings.TrimSpace(ev.URLPath)
		if urlPath == "" {
			urlPath = "/"
		}
		occRows = append(occRows, errorOccurrenceRow{
			ID:          ev.ID,
			CreatedAt:   ev.CreatedAt,
			URLPath:     urlPath,
			Client:      formatClientSummary(ev.Browser, ev.OS, ev.Device),
			Country:     ev.Country,
			CountryName: countryLabel(loc, ev.Country),
			Release:     ev.Release,
			Environment: ev.Environment,
			Severity:    ev.Severity,
			Message:     ev.Message,
		})
	}

	var flashMsg string
	switch r.URL.Query().Get("notice") {
	case "resolved":
		flashMsg = i18n.T(loc, "errors.resolvedNotice")
	case "ignored":
		flashMsg = i18n.T(loc, "errors.ignoredNotice")
	case "reopened":
		flashMsg = i18n.T(loc, "errors.reopenedNotice")
	}

	sLabel, sPill := errorStatusMeta(loc, issue.Status)
	detailBase := "/websites/" + websiteID.String() + "/errors/" + issueID.String()
	totalPages := calcTotalPages(totalCount, eventsSessionsPageSize)
	var prevHref, nextHref string
	if page > 1 {
		if page-1 <= 1 {
			prevHref = detailBase
		} else {
			prevHref = detailBase + "?page=" + strconv.Itoa(page-1)
		}
	}
	if page < totalPages {
		nextHref = detailBase + "?page=" + strconv.Itoa(page+1)
	}

	data := websiteErrorDetailPageData{
		chromeData:      chrome,
		Site:            current,
		Item:            current,
		Website:         current.Website,
		SubTabs:         buildWebsiteSubTabs(loc, websiteID, "errors"),
		Issue:           issue,
		StatusLabel:     sLabel,
		StatusPillClass: sPill,
		ParsedFrames:    parsedFrames,
		Occurrences:     occRows,
		Page:            page,
		TotalPages:      totalPages,
		TotalCount:      totalCount,
		PrevHref:        prevHref,
		NextHref:        nextHref,
		BackHref:        "/websites/" + websiteID.String() + "/errors",
		StatusAction:    detailBase + "/status",
		DeleteAction:    detailBase + "/delete",
		FlashMessage:    flashMsg,
	}
	renderPage(w, http.StatusOK, "website_error_detail", data)
}

func (h *handler) handleWebsiteErrorStatus(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	issueID, err := uuid.Parse(r.PathValue("issueId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	status := strings.ToLower(strings.TrimSpace(r.FormValue("status")))
	if _, err := h.d.Service.UpdateErrorIssueStatus(r.Context(), p, websiteID, issueID, status); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	notice := "reopened"
	switch status {
	case domain.ErrorStatusResolved:
		notice = "resolved"
	case domain.ErrorStatusIgnored:
		notice = "ignored"
	}
	http.Redirect(w, r, "/websites/"+websiteID.String()+"/errors/"+issueID.String()+"?notice="+notice, http.StatusSeeOther)
}

func (h *handler) handleWebsiteErrorDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	issueID, err := uuid.Parse(r.PathValue("issueId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	if err := h.d.Service.DeleteErrorIssue(r.Context(), p, websiteID, issueID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	http.Redirect(w, r, "/websites/"+websiteID.String()+"/errors?notice=deleted", http.StatusSeeOther)
}
