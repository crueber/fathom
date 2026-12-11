package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/i18n"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type dashboardPortfolioRow struct {
	Website       domain.Website
	WorkspaceKey  string
	WorkspaceName string
	RoleLabel     string
	ViewOnly      bool
	Visitors      int64
	Pageviews     int64
	Active        int64
}

type dashboardPageData struct {
	chromeData
	Summary              domain.DashboardSummary
	Portfolio            []dashboardPortfolioRow
	Range                string
	RangeLabel           string
	Timezone             string
	Ranges               []rangeOption
	DashboardName        string
	DashboardDescription string
	LayoutJSON           string
	FlashMessage         string
	ErrorMessage         string
	FieldErrors          map[string]string
}

type linkListRow struct {
	Link          domain.Link
	WorkspaceKey  string
	WorkspaceName string
	RoleLabel     string
	ViewOnly      bool
	CanWrite      bool
	CanManage     bool
	ShortURL      string
	Clicks        int64
	Visitors      int64
	SparklineSVG  template.HTML
}

type linksPageData struct {
	chromeData
	Links             []linkListRow
	WritableTeams     []domain.TeamWithRole
	CanCreatePersonal bool
	CanCreateAny      bool
	FormName          string
	FormURL           string
	FormSlug          string
	FormTeamID        string
	FlashMessage      string
	ErrorMessage      string
	FieldErrors       map[string]string
}

type entityMetricRow struct {
	Label string
	Y     int64
	IsLTR bool
}

type entityMetricCard struct {
	Title string
	Rows  []entityMetricRow
}

type entityContextMeta struct {
	WorkspaceKey  string
	WorkspaceName string
	RoleLabel     string
	ViewOnly      bool
	CanWrite      bool
	CanManage     bool
}

type linkDetailPageData struct {
	chromeData
	Link                 domain.Link
	Item                 entityContextMeta
	ShortURL             string
	Range                string
	Ranges               []rangeOption
	Stats                domain.StatsWithComparison
	TrajectorySVG        template.HTML
	TrajectoryJSON       string
	MetricCards          []entityMetricCard
	MaxMetric            int64
	Shares               []shareRowView
	ShareFormName        string
	ShareFormSlug        string
	ShareFormTheme       string
	ShareFormAllowFilter bool
	FlashMessage         string
	ErrorMessage         string
	FieldErrors          map[string]string
}

type pixelListRow struct {
	Pixel         domain.Pixel
	WorkspaceKey  string
	WorkspaceName string
	RoleLabel     string
	ViewOnly      bool
	CanWrite      bool
	CanManage     bool
	PixelURL      string
	Hits          int64
	Visitors      int64
	SparklineSVG  template.HTML
}

type pixelsPageData struct {
	chromeData
	Pixels            []pixelListRow
	WritableTeams     []domain.TeamWithRole
	CanCreatePersonal bool
	CanCreateAny      bool
	FormName          string
	FormSlug          string
	FormTeamID        string
	FlashMessage      string
	ErrorMessage      string
	FieldErrors       map[string]string
}

type pixelDetailPageData struct {
	chromeData
	Pixel                domain.Pixel
	Item                 entityContextMeta
	PixelURL             string
	Range                string
	Ranges               []rangeOption
	Stats                domain.StatsWithComparison
	TrajectorySVG        template.HTML
	TrajectoryJSON       string
	MetricCards          []entityMetricCard
	MaxMetric            int64
	Shares               []shareRowView
	ShareFormName        string
	ShareFormSlug        string
	ShareFormTheme       string
	ShareFormAllowFilter bool
	FlashMessage         string
	ErrorMessage         string
	FieldErrors          map[string]string
}

type shareFormState struct {
	Name        string
	Slug        string
	Theme       string
	AllowFilter bool
}

func (h *handler) baseURL() string {
	u := strings.TrimRight(h.d.Config.BaseURL, "/")
	if u == "" {
		return "http://localhost:8080"
	}
	return u
}

func (h *handler) writableTeamsForUser(ctx context.Context, p domain.Principal) ([]domain.TeamWithRole, bool, error) {
	teams, err := h.d.Service.ListMyTeams(ctx, p)
	if err != nil {
		return nil, false, err
	}
	var writable []domain.TeamWithRole
	for _, tm := range teams {
		if service.IsAdmin(p) || tm.Role == domain.TeamRoleOwner || tm.Role == domain.TeamRoleManager || tm.Role == domain.TeamRoleMember {
			writable = append(writable, tm)
		}
	}
	return writable, service.CanCreatePersonalWebsite(p), nil
}

func buildEntityContextMeta(loc, wsType, teamName, role string, canWrite, canManage bool) entityContextMeta {
	wsKey := "ws-personal"
	wsName := i18n.T(loc, "websites.personal")
	if wsType != "personal" {
		wsKey = "ws-teal"
		if teamName != "" {
			wsName = teamName
		}
	}
	viewOnly := role == string(domain.RoleViewOnly) || role == string(domain.TeamRoleViewOnly)
	return entityContextMeta{
		WorkspaceKey:  wsKey,
		WorkspaceName: wsName,
		RoleLabel:     formatRoleLabel(loc, role),
		ViewOnly:      viewOnly,
		CanWrite:      canWrite,
		CanManage:     canManage,
	}
}

func parseOptionalTeamID(raw string) (*uuid.UUID, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := uuid.Parse(trimmed)
	if err != nil || parsed == uuid.Nil {
		return nil, domain.ErrValidation
	}
	return &parsed, nil
}

func resolveRangeWindow(rawRange string) (rangeKey string, startAt, endAt time.Time, unit string) {
	return resolveRangeWindowInZone(rawRange, time.UTC)
}

func resolveRangeWindowInZone(rawRange string, tzLoc *time.Location) (rangeKey string, startAt, endAt time.Time, unit string) {
	if tzLoc == nil {
		tzLoc = time.UTC
	}
	switch strings.TrimSpace(rawRange) {
	case "24h", "7d", "30d", "90d":
		rangeKey = strings.TrimSpace(rawRange)
	default:
		rangeKey = "30d"
	}
	now := time.Now().UTC()
	startAt, endAt, ok := store.ParsePeriod(rangeKey, now, tzLoc)
	if !ok {
		rangeKey = "30d"
		startAt, endAt, _ = store.ParsePeriod(rangeKey, now, tzLoc)
	}
	unit = store.UnitDay
	if rangeKey == "24h" {
		unit = store.UnitHour
	}
	unit = store.ResolveUnit(startAt, endAt, unit)
	return rangeKey, startAt, endAt, unit
}

func buildSimpleRangeOptions(loc, basePath, activeRange, extraLang string) []rangeOption {
	return buildSimpleRangeOptionsWithTZ(loc, basePath, activeRange, extraLang, "")
}

func buildSimpleRangeOptionsWithTZ(loc, basePath, activeRange, extraLang, tzName string) []rangeOption {
	keys := []string{"24h", "7d", "30d", "90d"}
	opts := make([]rangeOption, 0, len(keys))
	for _, k := range keys {
		v := url.Values{}
		v.Set("range", k)
		if extraLang != "" {
			v.Set("lang", extraLang)
		}
		if tzName != "" && tzName != "UTC" {
			v.Set("tz", tzName)
		}
		opts = append(opts, rangeOption{
			Key:    k,
			Label:  i18n.T(loc, "analytics.range."+k),
			Href:   basePath + "?" + v.Encode(),
			Active: activeRange == k,
		})
	}
	return opts
}

func buildMiniSparklineSVG(values []int64) template.HTML {
	if len(values) == 0 {
		return ""
	}
	var maxV int64
	for _, v := range values {
		if v > maxV {
			maxV = v
		}
	}
	if maxV <= 0 {
		return ""
	}

	const (
		w = 112.0
		h = 28.0
	)
	n := len(values)
	var pts strings.Builder
	for i, val := range values {
		x := 2.0
		if n > 1 {
			x = 2.0 + (float64(i)/float64(n-1))*(w-4.0)
		}
		y := (h - 3.0) - (float64(val)/float64(maxV))*(h-6.0)
		if i > 0 {
			pts.WriteByte(' ')
		}
		fmt.Fprintf(&pts, "%.1f,%.1f", x, y)
	}
	svg := fmt.Sprintf(
		`<svg class="mini-spark-svg" viewBox="0 0 %.0f %.0f" aria-hidden="true"><polyline fill="none" stroke="var(--gold-strong)" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" points="%s"/></svg>`,
		w, h, pts.String(),
	)
	return template.HTML(svg)
}

type metricCardSpec struct {
	MetricType string
	TitleKey   string
}

var entityDetailMetricSpecs = []metricCardSpec{
	{MetricType: "referrer", TitleKey: "analytics.breakdown.referrers"},
	{MetricType: "channel", TitleKey: "analytics.breakdown.channels"},
	{MetricType: "country", TitleKey: "analytics.breakdown.countries"},
	{MetricType: "browser", TitleKey: "analytics.breakdown.browsers"},
}

var websitePublicMetricSpecs = []metricCardSpec{
	{MetricType: "path", TitleKey: "analytics.breakdown.pages"},
	{MetricType: "referrer", TitleKey: "analytics.breakdown.referrers"},
	{MetricType: "country", TitleKey: "analytics.breakdown.countries"},
	{MetricType: "browser", TitleKey: "analytics.breakdown.browsers"},
}

func buildMetricCardGroup(
	loc string,
	specs []metricCardSpec,
	fetch func(metricType string) ([]domain.MetricRow, error),
) ([]entityMetricCard, int64, error) {
	cards := make([]entityMetricCard, 0, len(specs))
	var maxMetric int64 = 1
	for _, sp := range specs {
		rows, err := fetch(sp.MetricType)
		if err != nil {
			return nil, 0, err
		}
		viewRows := make([]entityMetricRow, 0, len(rows))
		for _, row := range rows {
			lbl := row.X
			isLTR := true
			switch sp.MetricType {
			case "channel":
				key := "analytics.channel." + row.X
				if tr := i18n.T(loc, key); tr != key {
					lbl = tr
					isLTR = false
				}
			case "country":
				lbl = countryLabel(loc, row.X)
				isLTR = false
			}
			if row.Y > maxMetric {
				maxMetric = row.Y
			}
			viewRows = append(viewRows, entityMetricRow{
				Label: lbl,
				Y:     row.Y,
				IsLTR: isLTR,
			})
		}
		cards = append(cards, entityMetricCard{
			Title: i18n.T(loc, sp.TitleKey),
			Rows:  viewRows,
		})
	}
	return cards, maxMetric, nil
}

// --- Dashboard Handlers ---

func (h *handler) handleDashboardGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	if r.URL.Query().Get("notice") == "saved" {
		flashMsg = i18n.T(loc, "dashboard.layoutSaved")
	}
	h.renderDashboardPage(w, r, p, http.StatusOK, "", "", "", flashMsg, "", nil)
}

func (h *handler) renderDashboardPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	status int,
	formName, formDesc, formLayout, flashMsg, errMsg string,
	fieldErrors map[string]string,
) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "dashboard", i18n.T(loc, "dashboard.title"), false, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	tzName, tzLoc := requestTimezone(r)
	rawRange := strings.TrimSpace(r.URL.Query().Get("range"))
	if rawRange == "" && r.Method == http.MethodPost {
		rawRange = strings.TrimSpace(r.FormValue("range"))
	}
	rangeKey, startAt, endAt, _ := resolveRangeWindowInZone(rawRange, tzLoc)
	dashBoard, summary, err := h.d.Service.GetDashboard(r.Context(), p, startAt, endAt)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	sites, err := h.buildSiteItems(r.Context(), p, loc)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}
	siteByID := make(map[uuid.UUID]SiteItem, len(sites))
	for _, s := range sites {
		siteByID[s.Website.ID] = s
	}

	portfolio := make([]dashboardPortfolioRow, 0, len(summary.Portfolio))
	for _, item := range summary.Portfolio {
		si, ok := siteByID[item.Website.Website.ID]
		if !ok {
			wsKey := "ws-teal"
			if item.Website.WorkspaceType == "personal" {
				wsKey = "ws-personal"
			}
			si = toSiteItem(item.Website, loc, wsKey)
		}
		portfolio = append(portfolio, dashboardPortfolioRow{
			Website:       item.Website.Website,
			WorkspaceKey:  si.WorkspaceKey,
			WorkspaceName: si.WorkspaceName,
			RoleLabel:     si.RoleLabel,
			ViewOnly:      si.ViewOnly,
			Visitors:      item.Stats.Visitors,
			Pageviews:     item.Stats.Pageviews,
			Active:        item.Active,
		})
	}

	dashName := formName
	dashDesc := formDesc
	layoutJSON := formLayout
	if dashName == "" {
		if dashBoard != nil && dashBoard.Name != "" {
			dashName = dashBoard.Name
		} else {
			dashName = i18n.T(loc, "dashboard.title")
		}
	}
	if dashDesc == "" && dashBoard != nil {
		dashDesc = dashBoard.Description
	}
	if layoutJSON == "" {
		params := domain.BoardParameters{Rows: []domain.BoardRow{}}
		if dashBoard != nil {
			params = dashBoard.Parameters
		}
		if raw, mErr := json.MarshalIndent(params, "", "  "); mErr == nil {
			layoutJSON = string(raw)
		} else {
			layoutJSON = `{"rows":[]}`
		}
	}

	data := dashboardPageData{
		chromeData:           chrome,
		Summary:              summary,
		Portfolio:            portfolio,
		Range:                rangeKey,
		RangeLabel:           i18n.T(loc, "analytics.range."+rangeKey),
		Timezone:             tzName,
		Ranges:               buildSimpleRangeOptionsWithTZ(loc, "/dashboard", rangeKey, "", tzName),
		DashboardName:        dashName,
		DashboardDescription: dashDesc,
		LayoutJSON:           layoutJSON,
		FlashMessage:         flashMsg,
		ErrorMessage:         errMsg,
		FieldErrors:          fieldErrors,
	}
	renderPage(w, status, "dashboard", data)
}

func (h *handler) handleDashboardPost(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	desc := strings.TrimSpace(r.FormValue("description"))
	rawLayout := strings.TrimSpace(r.FormValue("layout"))

	if len(rawLayout) > 64<<10 {
		h.renderDashboardPage(w, r, p, http.StatusBadRequest, name, desc, rawLayout, "", i18n.T(loc, "err.validation"), map[string]string{
			"layout": i18n.T(loc, "err.fieldLayout"),
		})
		return
	}

	params := domain.BoardParameters{Rows: []domain.BoardRow{}}
	if rawLayout != "" {
		if err := json.Unmarshal([]byte(rawLayout), &params); err != nil {
			h.renderDashboardPage(w, r, p, http.StatusBadRequest, name, desc, rawLayout, "", i18n.T(loc, "err.validation"), map[string]string{
				"layout": i18n.T(loc, "err.fieldLayout"),
			})
			return
		}
	}

	if _, err := h.d.Service.SaveDashboard(r.Context(), p, name, desc, params); err != nil {
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		fields, banner := classifyBoardServiceErr(loc, err, true, false)
		h.renderDashboardPage(w, r, p, httpStatusForServiceErr(err), name, desc, rawLayout, "", banner, fields)
		return
	}
	redirectURL := "/dashboard?notice=saved"
	rawRange := strings.TrimSpace(r.URL.Query().Get("range"))
	if rawRange == "" {
		rawRange = strings.TrimSpace(r.FormValue("range"))
	}
	switch rawRange {
	case "24h", "7d", "30d", "90d":
		redirectURL += "&range=" + rawRange
	}
	if tzName, _ := requestTimezone(r); tzName != "" && tzName != "UTC" {
		redirectURL += "&tz=" + url.QueryEscape(tzName)
	}
	http.Redirect(w, r, redirectURL, http.StatusSeeOther)
}

// --- Links Handlers ---

func (h *handler) handleLinksList(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	if r.URL.Query().Get("notice") == "deleted" {
		flashMsg = i18n.T(loc, "links.deleted")
	}
	h.renderLinksPage(w, r, p, http.StatusOK, "", "", "", "", flashMsg, "", nil)
}

func (h *handler) renderLinksPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	status int,
	formName, formURL, formSlug, formTeamID, flashMsg, errMsg string,
	fieldErrors map[string]string,
) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "links", i18n.T(loc, "links.title"), false, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	rawLinks, err := h.d.Service.ListAccessibleLinks(r.Context(), p)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	writableTeams, canCreatePersonal, err := h.writableTeamsForUser(r.Context(), p)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	tzName, _ := requestTimezone(r)
	now := time.Now().UTC()
	start30 := now.Add(-30 * 24 * time.Hour)
	ids := make([]uuid.UUID, 0, len(rawLinks))
	for _, l := range rawLinks {
		ids = append(ids, l.ID)
	}
	charts, err := h.d.Service.GetLinkCharts(r.Context(), p, ids, start30, now, tzName)
	if err != nil {
		charts = map[uuid.UUID]domain.EntityListChart{}
	}

	baseURL := h.baseURL()
	rows := make([]linkListRow, 0, len(rawLinks))
	for _, al := range rawLinks {
		meta := buildEntityContextMeta(loc, al.WorkspaceType, al.TeamName, al.EffectiveRole, al.CanWrite, al.CanManage)
		ch := charts[al.ID]
		clicks := ch.Total
		var visitors int64
		if st, sErr := h.d.Service.GetLinkStats(r.Context(), p, al.ID, start30, now, "prev"); sErr == nil {
			clicks = st.Pageviews
			visitors = st.Visitors
		}
		rows = append(rows, linkListRow{
			Link:          al.Link,
			WorkspaceKey:  meta.WorkspaceKey,
			WorkspaceName: meta.WorkspaceName,
			RoleLabel:     meta.RoleLabel,
			ViewOnly:      meta.ViewOnly,
			CanWrite:      al.CanWrite,
			CanManage:     al.CanManage,
			ShortURL:      baseURL + "/q/" + al.Slug,
			Clicks:        clicks,
			Visitors:      visitors,
			SparklineSVG:  buildMiniSparklineSVG(ch.Values),
		})
	}

	data := linksPageData{
		chromeData:        chrome,
		Links:             rows,
		WritableTeams:     writableTeams,
		CanCreatePersonal: canCreatePersonal,
		CanCreateAny:      canCreatePersonal || len(writableTeams) > 0,
		FormName:          formName,
		FormURL:           formURL,
		FormSlug:          formSlug,
		FormTeamID:        formTeamID,
		FlashMessage:      flashMsg,
		ErrorMessage:      errMsg,
		FieldErrors:       fieldErrors,
	}
	renderPage(w, status, "links", data)
}

func classifyLinkServiceErr(loc string, err error) (map[string]string, string) {
	fields := make(map[string]string)
	if errors.Is(err, domain.ErrConflict) {
		msg := i18n.T(loc, "err.fieldSlugConflict")
		fields["slug"] = msg
		return fields, msg
	}
	if errors.Is(err, domain.ErrNotFound) {
		fields["teamId"] = i18n.T(loc, "err.fieldTeam")
		return fields, friendlyServiceErr(loc, err)
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "link name"):
		fields["name"] = i18n.T(loc, "err.fieldName")
	case strings.Contains(msg, "URL"):
		fields["url"] = i18n.T(loc, "err.fieldUrl")
	case strings.Contains(msg, "slug"):
		fields["slug"] = i18n.T(loc, "err.fieldSlug")
	case strings.Contains(msg, "teamId"):
		fields["teamId"] = i18n.T(loc, "err.fieldTeam")
	}
	return fields, friendlyServiceErr(loc, err)
}

func (h *handler) handleLinkCreate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	targetURL := strings.TrimSpace(r.FormValue("url"))
	slug := strings.TrimSpace(r.FormValue("slug"))
	teamRaw := strings.TrimSpace(r.FormValue("teamId"))

	teamID, err := parseOptionalTeamID(teamRaw)
	if err != nil {
		h.renderLinksPage(w, r, p, http.StatusBadRequest, name, targetURL, slug, teamRaw, "", i18n.T(loc, "err.validation"), map[string]string{
			"teamId": i18n.T(loc, "err.fieldTeam"),
		})
		return
	}

	created, err := h.d.Service.CreateLink(r.Context(), p, name, targetURL, slug, teamID)
	if err != nil {
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		fields, banner := classifyLinkServiceErr(loc, err)
		h.renderLinksPage(w, r, p, httpStatusForServiceErr(err), name, targetURL, slug, teamRaw, "", banner, fields)
		return
	}
	http.Redirect(w, r, "/links/"+created.ID.String()+"?notice=created", http.StatusSeeOther)
}

func (h *handler) handleLinkDetail(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	linkID, err := uuid.Parse(r.PathValue("linkId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	switch r.URL.Query().Get("notice") {
	case "created":
		flashMsg = i18n.T(loc, "links.created")
	case "updated":
		flashMsg = i18n.T(loc, "links.save")
	case "share_created":
		flashMsg = i18n.T(loc, "shares.created")
	case "share_deleted":
		flashMsg = i18n.T(loc, "shares.deleted")
	}
	h.renderLinkDetailPage(w, r, p, linkID, http.StatusOK, flashMsg, "", shareFormState{AllowFilter: true}, nil)
}

func (h *handler) renderLinkDetailPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	linkID uuid.UUID,
	status int,
	flashMsg, errMsg string,
	sf shareFormState,
	fieldErrors map[string]string,
) {
	al, err := h.d.Service.GetLink(r.Context(), p, linkID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "links", al.Name, false, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	tzName, tzLoc := requestTimezone(r)
	rangeKey, startAt, endAt, unit := resolveRangeWindowInZone(r.URL.Query().Get("range"), tzLoc)
	stats, err := h.d.Service.GetLinkStats(r.Context(), p, linkID, startAt, endAt, "prev")
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	series, err := h.d.Service.GetLinkPageviews(r.Context(), p, linkID, startAt, endAt, tzName, unit, "prev")
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	trajSVG, trajJSON := BuildTrajectorySVGInZone(loc, series, nil, "pageviews", tzLoc)

	cards, maxMetric, err := buildMetricCardGroup(loc, entityDetailMetricSpecs, func(metricType string) ([]domain.MetricRow, error) {
		return h.d.Service.GetLinkMetrics(r.Context(), p, linkID, metricType, startAt, endAt, 15, 0)
	})
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	shares, err := h.loadShareRowViews(r.Context(), p, loc, domain.ShareEntityLink, linkID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	basePath := "/links/" + linkID.String()
	data := linkDetailPageData{
		chromeData:           chrome,
		Link:                 al.Link,
		Item:                 buildEntityContextMeta(loc, al.WorkspaceType, al.TeamName, al.EffectiveRole, al.CanWrite, al.CanManage),
		ShortURL:             h.baseURL() + "/q/" + al.Slug,
		Range:                rangeKey,
		Ranges:               buildSimpleRangeOptionsWithTZ(loc, basePath, rangeKey, "", tzName),
		Stats:                stats,
		TrajectorySVG:        trajSVG,
		TrajectoryJSON:       trajJSON,
		MetricCards:          cards,
		MaxMetric:            maxMetric,
		Shares:               shares,
		ShareFormName:        sf.Name,
		ShareFormSlug:        sf.Slug,
		ShareFormTheme:       sf.Theme,
		ShareFormAllowFilter: sf.AllowFilter,
		FlashMessage:         flashMsg,
		ErrorMessage:         errMsg,
		FieldErrors:          fieldErrors,
	}
	renderPage(w, status, "link_detail", data)
}

func (h *handler) handleLinkUpdate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	linkID, err := uuid.Parse(r.PathValue("linkId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	targetURL := strings.TrimSpace(r.FormValue("url"))
	slug := strings.TrimSpace(r.FormValue("slug"))

	if _, err := h.d.Service.UpdateLink(r.Context(), p, linkID, name, targetURL, slug); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		fields, banner := classifyLinkServiceErr(loc, err)
		delete(fields, "teamId")
		h.renderLinkDetailPage(w, r, p, linkID, httpStatusForServiceErr(err), "", banner, shareFormState{AllowFilter: true}, fields)
		return
	}
	http.Redirect(w, r, "/links/"+linkID.String()+"?notice=updated", http.StatusSeeOther)
}

func (h *handler) handleLinkDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	linkID, err := uuid.Parse(r.PathValue("linkId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	if err := h.d.Service.DeleteLink(r.Context(), p, linkID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	http.Redirect(w, r, "/links?notice=deleted", http.StatusSeeOther)
}

// --- Pixels Handlers ---

func (h *handler) handlePixelsList(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	if r.URL.Query().Get("notice") == "deleted" {
		flashMsg = i18n.T(loc, "pixels.deleted")
	}
	h.renderPixelsPage(w, r, p, http.StatusOK, "", "", "", flashMsg, "", nil)
}

func (h *handler) renderPixelsPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	status int,
	formName, formSlug, formTeamID, flashMsg, errMsg string,
	fieldErrors map[string]string,
) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "pixels", i18n.T(loc, "pixels.title"), false, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	rawPixels, err := h.d.Service.ListAccessiblePixels(r.Context(), p)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	writableTeams, canCreatePersonal, err := h.writableTeamsForUser(r.Context(), p)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	tzName, _ := requestTimezone(r)
	now := time.Now().UTC()
	start30 := now.Add(-30 * 24 * time.Hour)
	ids := make([]uuid.UUID, 0, len(rawPixels))
	for _, px := range rawPixels {
		ids = append(ids, px.ID)
	}
	charts, err := h.d.Service.GetPixelCharts(r.Context(), p, ids, start30, now, tzName)
	if err != nil {
		charts = map[uuid.UUID]domain.EntityListChart{}
	}

	baseURL := h.baseURL()
	rows := make([]pixelListRow, 0, len(rawPixels))
	for _, ap := range rawPixels {
		meta := buildEntityContextMeta(loc, ap.WorkspaceType, ap.TeamName, ap.EffectiveRole, ap.CanWrite, ap.CanManage)
		ch := charts[ap.ID]
		hits := ch.Total
		var visitors int64
		if st, sErr := h.d.Service.GetPixelStats(r.Context(), p, ap.ID, start30, now, "prev"); sErr == nil {
			hits = st.Pageviews
			visitors = st.Visitors
		}
		rows = append(rows, pixelListRow{
			Pixel:         ap.Pixel,
			WorkspaceKey:  meta.WorkspaceKey,
			WorkspaceName: meta.WorkspaceName,
			RoleLabel:     meta.RoleLabel,
			ViewOnly:      meta.ViewOnly,
			CanWrite:      ap.CanWrite,
			CanManage:     ap.CanManage,
			PixelURL:      baseURL + "/p/" + ap.Slug,
			Hits:          hits,
			Visitors:      visitors,
			SparklineSVG:  buildMiniSparklineSVG(ch.Values),
		})
	}

	data := pixelsPageData{
		chromeData:        chrome,
		Pixels:            rows,
		WritableTeams:     writableTeams,
		CanCreatePersonal: canCreatePersonal,
		CanCreateAny:      canCreatePersonal || len(writableTeams) > 0,
		FormName:          formName,
		FormSlug:          formSlug,
		FormTeamID:        formTeamID,
		FlashMessage:      flashMsg,
		ErrorMessage:      errMsg,
		FieldErrors:       fieldErrors,
	}
	renderPage(w, status, "pixels", data)
}

func classifyPixelServiceErr(loc string, err error) (map[string]string, string) {
	fields := make(map[string]string)
	if errors.Is(err, domain.ErrConflict) {
		msg := i18n.T(loc, "err.fieldSlugConflict")
		fields["slug"] = msg
		return fields, msg
	}
	if errors.Is(err, domain.ErrNotFound) {
		fields["teamId"] = i18n.T(loc, "err.fieldTeam")
		return fields, friendlyServiceErr(loc, err)
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "pixel name"):
		fields["name"] = i18n.T(loc, "err.fieldName")
	case strings.Contains(msg, "slug"):
		fields["slug"] = i18n.T(loc, "err.fieldSlug")
	case strings.Contains(msg, "teamId"):
		fields["teamId"] = i18n.T(loc, "err.fieldTeam")
	}
	return fields, friendlyServiceErr(loc, err)
}

func (h *handler) handlePixelCreate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	slug := strings.TrimSpace(r.FormValue("slug"))
	teamRaw := strings.TrimSpace(r.FormValue("teamId"))

	teamID, err := parseOptionalTeamID(teamRaw)
	if err != nil {
		h.renderPixelsPage(w, r, p, http.StatusBadRequest, name, slug, teamRaw, "", i18n.T(loc, "err.validation"), map[string]string{
			"teamId": i18n.T(loc, "err.fieldTeam"),
		})
		return
	}

	created, err := h.d.Service.CreatePixel(r.Context(), p, name, slug, teamID)
	if err != nil {
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		fields, banner := classifyPixelServiceErr(loc, err)
		h.renderPixelsPage(w, r, p, httpStatusForServiceErr(err), name, slug, teamRaw, "", banner, fields)
		return
	}
	http.Redirect(w, r, "/pixels/"+created.ID.String()+"?notice=created", http.StatusSeeOther)
}

func (h *handler) handlePixelDetail(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	pixelID, err := uuid.Parse(r.PathValue("pixelId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	switch r.URL.Query().Get("notice") {
	case "created":
		flashMsg = i18n.T(loc, "pixels.created")
	case "updated":
		flashMsg = i18n.T(loc, "pixels.save")
	case "share_created":
		flashMsg = i18n.T(loc, "shares.created")
	case "share_deleted":
		flashMsg = i18n.T(loc, "shares.deleted")
	}
	h.renderPixelDetailPage(w, r, p, pixelID, http.StatusOK, flashMsg, "", shareFormState{AllowFilter: true}, nil)
}

func (h *handler) renderPixelDetailPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	pixelID uuid.UUID,
	status int,
	flashMsg, errMsg string,
	sf shareFormState,
	fieldErrors map[string]string,
) {
	ap, err := h.d.Service.GetPixel(r.Context(), p, pixelID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "pixels", ap.Name, false, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	tzName, tzLoc := requestTimezone(r)
	rangeKey, startAt, endAt, unit := resolveRangeWindowInZone(r.URL.Query().Get("range"), tzLoc)
	stats, err := h.d.Service.GetPixelStats(r.Context(), p, pixelID, startAt, endAt, "prev")
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	series, err := h.d.Service.GetPixelPageviews(r.Context(), p, pixelID, startAt, endAt, tzName, unit, "prev")
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	trajSVG, trajJSON := BuildTrajectorySVGInZone(loc, series, nil, "pageviews", tzLoc)

	cards, maxMetric, err := buildMetricCardGroup(loc, entityDetailMetricSpecs, func(metricType string) ([]domain.MetricRow, error) {
		return h.d.Service.GetPixelMetrics(r.Context(), p, pixelID, metricType, startAt, endAt, 15, 0)
	})
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	shares, err := h.loadShareRowViews(r.Context(), p, loc, domain.ShareEntityPixel, pixelID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	basePath := "/pixels/" + pixelID.String()
	data := pixelDetailPageData{
		chromeData:           chrome,
		Pixel:                ap.Pixel,
		Item:                 buildEntityContextMeta(loc, ap.WorkspaceType, ap.TeamName, ap.EffectiveRole, ap.CanWrite, ap.CanManage),
		PixelURL:             h.baseURL() + "/p/" + ap.Slug,
		Range:                rangeKey,
		Ranges:               buildSimpleRangeOptionsWithTZ(loc, basePath, rangeKey, "", tzName),
		Stats:                stats,
		TrajectorySVG:        trajSVG,
		TrajectoryJSON:       trajJSON,
		MetricCards:          cards,
		MaxMetric:            maxMetric,
		Shares:               shares,
		ShareFormName:        sf.Name,
		ShareFormSlug:        sf.Slug,
		ShareFormTheme:       sf.Theme,
		ShareFormAllowFilter: sf.AllowFilter,
		FlashMessage:         flashMsg,
		ErrorMessage:         errMsg,
		FieldErrors:          fieldErrors,
	}
	renderPage(w, status, "pixel_detail", data)
}

func (h *handler) handlePixelUpdate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	pixelID, err := uuid.Parse(r.PathValue("pixelId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	slug := strings.TrimSpace(r.FormValue("slug"))

	if _, err := h.d.Service.UpdatePixel(r.Context(), p, pixelID, name, slug); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		fields, banner := classifyPixelServiceErr(loc, err)
		delete(fields, "teamId")
		h.renderPixelDetailPage(w, r, p, pixelID, httpStatusForServiceErr(err), "", banner, shareFormState{AllowFilter: true}, fields)
		return
	}
	http.Redirect(w, r, "/pixels/"+pixelID.String()+"?notice=updated", http.StatusSeeOther)
}

func (h *handler) handlePixelDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	pixelID, err := uuid.Parse(r.PathValue("pixelId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	if err := h.d.Service.DeletePixel(r.Context(), p, pixelID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	http.Redirect(w, r, "/pixels?notice=deleted", http.StatusSeeOther)
}
