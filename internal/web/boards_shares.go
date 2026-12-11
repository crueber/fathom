package web

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/i18n"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type boardEntityTargetOption struct {
	Value string
	Label string
}

type boardListRow struct {
	Board         domain.Board
	TypeLabel     string
	WorkspaceKey  string
	WorkspaceName string
	RoleLabel     string
	ViewOnly      bool
	CanWrite      bool
	CanManage     bool
}

type boardsPageData struct {
	chromeData
	Boards            []boardListRow
	WritableTeams     []domain.TeamWithRole
	CanCreatePersonal bool
	CanCreateAny      bool
	EntityTargets     []boardEntityTargetOption
	FormName          string
	FormType          string
	FormDescription   string
	FormTeamID        string
	FormEntityTarget  string
	FlashMessage      string
	ErrorMessage      string
	FieldErrors       map[string]string
}

type boardWidgetView struct {
	Title           string
	Description     string
	EntityTypeLabel string
	EntityName      string
	EntityHref      string
	SizeClass       string
	HasStats        bool
	Stats           domain.StatsSummary
}

type boardRowView struct {
	Columns []boardWidgetView
}

type boardDetailPageData struct {
	chromeData
	Board                domain.Board
	TypeLabel            string
	Item                 entityContextMeta
	CanClone             bool
	Range                string
	Ranges               []rangeOption
	Rows                 []boardRowView
	Shares               []shareRowView
	ShareFormName        string
	ShareFormSlug        string
	ShareFormTheme       string
	ShareFormAllowFilter bool
	FlashMessage         string
	ErrorMessage         string
	FieldErrors          map[string]string
}

type shareRowView struct {
	Share         domain.Share
	PublicURL     string
	ThemeLabel    string
	SectionLabels []string
}

type shareSectionOption struct {
	Key     string
	Label   string
	Checked bool
}

type websiteSharesPageData struct {
	chromeData
	Site            SiteItem
	Item            SiteItem
	Website         domain.Website
	SubTabs         []websiteSubTab
	Shares          []shareRowView
	SectionOptions  []shareSectionOption
	FormName        string
	FormSlug        string
	FormTheme       string
	FormAllowFilter bool
	FlashMessage    string
	ErrorMessage    string
	FieldErrors     map[string]string
}

type sharePublicPageData struct {
	chromeData
	Share             domain.Share
	EntityName        string
	EntityTypeLabel   string
	AllowFilter       bool
	Range             string
	Ranges            []rangeOption
	IsWebsite         bool
	IsEntity          bool
	IsBoard           bool
	ShowOverview      bool
	ShowRealtime      bool
	ShowBreakdown     bool
	ShowEventsSummary bool
	ActiveVisitors    int64
	KPIs              []kpiCardData
	EntityStats       domain.StatsSummary
	HitsLabel         string
	TrajectorySVG     template.HTML
	TrajectoryJSON    string
	MetricCards       []entityMetricCard
	MaxMetric         int64
	EventRows         []entityMetricRow
	BoardRows         []boardRowView
}

func formatBoardTypeLabel(loc, boardType string) string {
	switch boardType {
	case domain.BoardTypeWebsite:
		return i18n.T(loc, "boards.typeWebsite")
	case domain.BoardTypeLink:
		return i18n.T(loc, "boards.typeLink")
	case domain.BoardTypePixel:
		return i18n.T(loc, "boards.typePixel")
	default:
		return i18n.T(loc, "boards.typeMixed")
	}
}

func formatShareThemeLabel(loc, theme string) string {
	switch theme {
	case "dark":
		return i18n.T(loc, "shares.themeDark")
	case "light":
		return i18n.T(loc, "shares.themeLight")
	default:
		return i18n.T(loc, "shares.themeAuto")
	}
}

func formatShareEntityTypeLabel(loc string, et domain.ShareEntityType) string {
	switch et {
	case domain.ShareEntityWebsite:
		return i18n.T(loc, "boards.typeWebsite")
	case domain.ShareEntityLink:
		return i18n.T(loc, "boards.typeLink")
	case domain.ShareEntityPixel:
		return i18n.T(loc, "boards.typePixel")
	case domain.ShareEntityBoard:
		return i18n.T(loc, "nav.boards")
	default:
		return string(et)
	}
}

func formatShareSectionLabel(loc, sec string) string {
	switch sec {
	case "overview", "realtime", "events", "sessions", "reports":
		return i18n.T(loc, "tabs."+sec)
	case "breakdown", "goals", "funnels", "journeys", "retention", "attribution", "utm", "revenue", "performance":
		return i18n.T(loc, "reports."+sec)
	case "compare":
		return i18n.T(loc, "analytics.compare.label")
	default:
		return sec
	}
}

func boardColSizeClass(size int) string {
	switch {
	case size >= 1 && size <= 4:
		return "size-4"
	case size >= 5 && size <= 6:
		return "size-6"
	case size >= 7 && size <= 8:
		return "size-8"
	default:
		return "size-12"
	}
}

func (h *handler) loadShareRowViews(
	ctx context.Context,
	p domain.Principal,
	loc string,
	entityType domain.ShareEntityType,
	entityID uuid.UUID,
) ([]shareRowView, error) {
	shares, err := h.d.Service.ListShares(ctx, p, entityType, entityID)
	if err != nil {
		return nil, err
	}
	baseURL := h.baseURL()
	out := make([]shareRowView, 0, len(shares))
	for _, sh := range shares {
		var secLabels []string
		for _, sec := range domain.WebsiteShareSections {
			if sh.Parameters.Sections[sec] {
				secLabels = append(secLabels, formatShareSectionLabel(loc, sec))
			}
		}
		if len(secLabels) == 0 && entityType == domain.ShareEntityWebsite {
			secLabels = append(secLabels, i18n.T(loc, "common.all"))
		}
		out = append(out, shareRowView{
			Share:         sh,
			PublicURL:     baseURL + "/share/" + sh.Slug,
			ThemeLabel:    formatShareThemeLabel(loc, sh.Parameters.Theme),
			SectionLabels: secLabels,
		})
	}
	return out, nil
}

func (h *handler) buildBoardTargetOptions(ctx context.Context, p domain.Principal, loc string) []boardEntityTargetOption {
	var opts []boardEntityTargetOption
	if websites, err := h.d.Service.ListAccessibleWebsites(ctx, p); err == nil {
		for _, w := range websites {
			opts = append(opts, boardEntityTargetOption{
				Value: "website:" + w.Website.ID.String(),
				Label: i18n.T(loc, "boards.typeWebsite") + " · " + w.Website.Domain,
			})
		}
	}
	if links, err := h.d.Service.ListAccessibleLinks(ctx, p); err == nil {
		for _, l := range links {
			opts = append(opts, boardEntityTargetOption{
				Value: "link:" + l.ID.String(),
				Label: i18n.T(loc, "boards.typeLink") + " · " + l.Name,
			})
		}
	}
	if pixels, err := h.d.Service.ListAccessiblePixels(ctx, p); err == nil {
		for _, px := range pixels {
			opts = append(opts, boardEntityTargetOption{
				Value: "pixel:" + px.ID.String(),
				Label: i18n.T(loc, "boards.typePixel") + " · " + px.Name,
			})
		}
	}
	return opts
}

func parseBoardEntityTarget(raw string) (kind string, id *uuid.UUID, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil, nil
	}
	parts := strings.SplitN(trimmed, ":", 2)
	if len(parts) != 2 {
		return "", nil, domain.ErrValidation
	}
	parsed, pErr := uuid.Parse(strings.TrimSpace(parts[1]))
	if pErr != nil || parsed == uuid.Nil {
		return "", nil, domain.ErrValidation
	}
	switch parts[0] {
	case "website", "link", "pixel":
		return parts[0], &parsed, nil
	default:
		return "", nil, domain.ErrValidation
	}
}

func (h *handler) buildBoardRowViews(
	ctx context.Context,
	loc string,
	board domain.Board,
	startAt, endAt time.Time,
	fetchWebsite func(id uuid.UUID) (string, domain.StatsSummary, bool),
	fetchLink func(id uuid.UUID) (string, domain.StatsSummary, bool),
	fetchPixel func(id uuid.UUID) (string, domain.StatsSummary, bool),
	linkHref bool,
) []boardRowView {
	rows := make([]boardRowView, 0, len(board.Parameters.Rows))
	componentCount := 0
	for _, r := range board.Parameters.Rows {
		if componentCount >= domain.MaxBoardComponents {
			break
		}
		cols := make([]boardWidgetView, 0, len(r.Columns))
		for _, col := range r.Columns {
			if col.Component == nil {
				continue
			}
			if componentCount >= domain.MaxBoardComponents {
				break
			}
			componentCount++
			comp := col.Component
			entityType := strings.TrimSpace(comp.EntityType)
			var targetID uuid.UUID
			if comp.WebsiteID != nil && *comp.WebsiteID != uuid.Nil {
				targetID = *comp.WebsiteID
				if entityType == "" {
					entityType = "website"
				}
			} else if comp.EntityID != nil && *comp.EntityID != uuid.Nil {
				targetID = *comp.EntityID
			}
			if entityType == "" {
				switch board.Type {
				case domain.BoardTypeWebsite:
					entityType = "website"
					if targetID == uuid.Nil && board.Parameters.WebsiteID != nil {
						targetID = *board.Parameters.WebsiteID
					}
				case domain.BoardTypeLink:
					entityType = "link"
					if targetID == uuid.Nil && board.Parameters.LinkID != nil {
						targetID = *board.Parameters.LinkID
					}
				case domain.BoardTypePixel:
					entityType = "pixel"
					if targetID == uuid.Nil && board.Parameters.PixelID != nil {
						targetID = *board.Parameters.PixelID
					}
				}
			}

			var entityName, href string
			var stats domain.StatsSummary
			var hasStats bool
			if targetID != uuid.Nil {
				switch entityType {
				case "website":
					entityName, stats, hasStats = fetchWebsite(targetID)
					if linkHref {
						href = "/websites/" + targetID.String()
					}
				case "link":
					entityName, stats, hasStats = fetchLink(targetID)
					if linkHref {
						href = "/links/" + targetID.String()
					}
				case "pixel":
					entityName, stats, hasStats = fetchPixel(targetID)
					if linkHref {
						href = "/pixels/" + targetID.String()
					}
				}
			}

			title := strings.TrimSpace(comp.Title)
			if title == "" {
				if entityName != "" {
					title = entityName
				} else {
					title = formatBoardTypeLabel(loc, entityType)
				}
			}
			cols = append(cols, boardWidgetView{
				Title:           title,
				Description:     comp.Description,
				EntityTypeLabel: formatBoardTypeLabel(loc, entityType),
				EntityName:      entityName,
				EntityHref:      href,
				SizeClass:       boardColSizeClass(col.Size),
				HasStats:        hasStats,
				Stats:           stats,
			})
		}
		if len(cols) > 0 {
			rows = append(rows, boardRowView{Columns: cols})
		}
	}

	// Fallback single summary card when board has top-level websiteId/linkId/pixelId without explicit rows.
	if len(rows) == 0 {
		var entityType, entityName, href string
		var stats domain.StatsSummary
		var hasStats bool
		switch {
		case board.Parameters.WebsiteID != nil && *board.Parameters.WebsiteID != uuid.Nil:
			entityType = "website"
			entityName, stats, hasStats = fetchWebsite(*board.Parameters.WebsiteID)
			if linkHref {
				href = "/websites/" + board.Parameters.WebsiteID.String()
			}
		case board.Parameters.LinkID != nil && *board.Parameters.LinkID != uuid.Nil:
			entityType = "link"
			entityName, stats, hasStats = fetchLink(*board.Parameters.LinkID)
			if linkHref {
				href = "/links/" + board.Parameters.LinkID.String()
			}
		case board.Parameters.PixelID != nil && *board.Parameters.PixelID != uuid.Nil:
			entityType = "pixel"
			entityName, stats, hasStats = fetchPixel(*board.Parameters.PixelID)
			if linkHref {
				href = "/pixels/" + board.Parameters.PixelID.String()
			}
		}
		if entityType != "" && hasStats {
			rows = append(rows, boardRowView{
				Columns: []boardWidgetView{{
					Title:           entityName,
					EntityTypeLabel: formatBoardTypeLabel(loc, entityType),
					EntityName:      entityName,
					EntityHref:      href,
					SizeClass:       "size-12",
					HasStats:        true,
					Stats:           stats,
				}},
			})
		}
	}
	_ = ctx
	_ = startAt
	_ = endAt
	return rows
}

// --- Boards Handlers ---

func (h *handler) handleBoardsList(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	switch r.URL.Query().Get("notice") {
	case "deleted":
		flashMsg = i18n.T(loc, "boards.deleted")
	case "cloned":
		flashMsg = i18n.T(loc, "boards.cloned")
	}
	h.renderBoardsPage(w, r, p, http.StatusOK, "", domain.BoardTypeMixed, "", "", "", flashMsg, "", nil)
}

func (h *handler) renderBoardsPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	status int,
	formName, formType, formDesc, formTeamID, formTarget, flashMsg, errMsg string,
	fieldErrors map[string]string,
) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "boards", i18n.T(loc, "boards.title"), false, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	rawBoards, err := h.d.Service.ListAccessibleBoards(r.Context(), p)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	writableTeams, canCreatePersonal, err := h.writableTeamsForUser(r.Context(), p)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	rows := make([]boardListRow, 0, len(rawBoards))
	for _, ab := range rawBoards {
		if ab.Type == domain.BoardTypeDashboard {
			continue
		}
		meta := buildEntityContextMeta(loc, ab.WorkspaceType, ab.TeamName, ab.EffectiveRole, ab.CanWrite, ab.CanManage)
		rows = append(rows, boardListRow{
			Board:         ab.Board,
			TypeLabel:     formatBoardTypeLabel(loc, ab.Type),
			WorkspaceKey:  meta.WorkspaceKey,
			WorkspaceName: meta.WorkspaceName,
			RoleLabel:     meta.RoleLabel,
			ViewOnly:      meta.ViewOnly,
			CanWrite:      ab.CanWrite,
			CanManage:     ab.CanManage,
		})
	}

	data := boardsPageData{
		chromeData:        chrome,
		Boards:            rows,
		WritableTeams:     writableTeams,
		CanCreatePersonal: canCreatePersonal,
		CanCreateAny:      canCreatePersonal || len(writableTeams) > 0,
		EntityTargets:     h.buildBoardTargetOptions(r.Context(), p, loc),
		FormName:          formName,
		FormType:          formType,
		FormDescription:   formDesc,
		FormTeamID:        formTeamID,
		FormEntityTarget:  formTarget,
		FlashMessage:      flashMsg,
		ErrorMessage:      errMsg,
		FieldErrors:       fieldErrors,
	}
	renderPage(w, status, "boards", data)
}

func classifyBoardServiceErr(loc string, err error, isDashboard, hasTarget bool) (map[string]string, string) {
	fields := make(map[string]string)
	if errors.Is(err, domain.ErrNotFound) {
		if isDashboard {
			fields["layout"] = i18n.T(loc, "err.fieldLayout")
		} else if hasTarget {
			fields["entityTarget"] = i18n.T(loc, "err.fieldEntityTarget")
		} else {
			fields["teamId"] = i18n.T(loc, "err.fieldTeam")
		}
		return fields, friendlyServiceErr(loc, err)
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "board name"):
		fields["name"] = i18n.T(loc, "err.fieldName")
	case strings.Contains(msg, "board description"):
		fields["description"] = i18n.T(loc, "err.fieldDescription")
	case strings.Contains(msg, "board type"):
		fields["type"] = i18n.T(loc, "err.fieldBoardType")
	case strings.Contains(msg, "dashboard boards must be personal"), strings.Contains(msg, "teamId"):
		fields["teamId"] = i18n.T(loc, "err.fieldTeam")
	case isDashboard:
		fields["layout"] = i18n.T(loc, "err.fieldLayout")
	case strings.Contains(msg, "component"), strings.Contains(msg, "entityType"), strings.Contains(msg, "entityId"), strings.Contains(msg, "websiteId"), strings.Contains(msg, "pixelId"), strings.Contains(msg, "linkId"):
		fields["entityTarget"] = i18n.T(loc, "err.fieldEntityTarget")
	}
	return fields, friendlyServiceErr(loc, err)
}

func (h *handler) handleBoardCreate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	boardType := strings.TrimSpace(r.FormValue("type"))
	if boardType == "" {
		boardType = domain.BoardTypeMixed
	}
	desc := strings.TrimSpace(r.FormValue("description"))
	teamRaw := strings.TrimSpace(r.FormValue("teamId"))
	targetRaw := strings.TrimSpace(r.FormValue("entityTarget"))

	teamID, err := parseOptionalTeamID(teamRaw)
	if err != nil {
		h.renderBoardsPage(w, r, p, http.StatusBadRequest, name, boardType, desc, teamRaw, targetRaw, "", i18n.T(loc, "err.validation"), map[string]string{
			"teamId": i18n.T(loc, "err.fieldTeam"),
		})
		return
	}

	params := domain.BoardParameters{Rows: []domain.BoardRow{}}
	if kind, targetID, tErr := parseBoardEntityTarget(targetRaw); tErr != nil {
		h.renderBoardsPage(w, r, p, http.StatusBadRequest, name, boardType, desc, teamRaw, targetRaw, "", i18n.T(loc, "err.validation"), map[string]string{
			"entityTarget": i18n.T(loc, "err.fieldEntityTarget"),
		})
		return
	} else if targetID != nil {
		comp := &domain.BoardComponent{
			Type:       "stats",
			EntityType: kind,
			EntityID:   targetID,
		}
		if kind == "website" {
			comp.WebsiteID = targetID
		}
		params.Rows = []domain.BoardRow{{
			ID: "row-1",
			Columns: []domain.BoardColumn{{
				ID:        "col-1",
				Size:      6,
				Component: comp,
			}},
		}}
	}

	created, err := h.d.Service.CreateBoard(r.Context(), p, boardType, name, desc, params, teamID)
	if err != nil {
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		fields, banner := classifyBoardServiceErr(loc, err, false, targetRaw != "")
		h.renderBoardsPage(w, r, p, httpStatusForServiceErr(err), name, boardType, desc, teamRaw, targetRaw, "", banner, fields)
		return
	}
	http.Redirect(w, r, "/boards/"+created.ID.String()+"?notice=created", http.StatusSeeOther)
}

func (h *handler) handleBoardDetail(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	boardID, err := uuid.Parse(r.PathValue("boardId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	switch r.URL.Query().Get("notice") {
	case "created":
		flashMsg = i18n.T(loc, "boards.created")
	case "cloned":
		flashMsg = i18n.T(loc, "boards.cloned")
	case "share_created":
		flashMsg = i18n.T(loc, "shares.created")
	case "share_deleted":
		flashMsg = i18n.T(loc, "shares.deleted")
	}
	h.renderBoardDetailPage(w, r, p, boardID, http.StatusOK, flashMsg, "", shareFormState{AllowFilter: true}, nil)
}

func (h *handler) renderBoardDetailPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	boardID uuid.UUID,
	status int,
	flashMsg, errMsg string,
	sf shareFormState,
	fieldErrors map[string]string,
) {
	ab, err := h.d.Service.GetBoard(r.Context(), p, boardID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "boards", ab.Name, false, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	tzName, tzLoc := requestTimezone(r)
	rangeKey, startAt, endAt, _ := resolveRangeWindowInZone(r.URL.Query().Get("range"), tzLoc)
	rows := h.buildBoardRowViews(
		r.Context(),
		loc,
		ab.Board,
		startAt,
		endAt,
		func(id uuid.UUID) (string, domain.StatsSummary, bool) {
			aw, wErr := h.d.Service.GetWebsite(r.Context(), p, id)
			if wErr != nil {
				return "", domain.StatsSummary{}, false
			}
			st, sErr := h.d.Service.GetWebsiteStats(r.Context(), p, store.AnalyticsFilter{
				WebsiteID: id,
				StartAt:   startAt,
				EndAt:     endAt,
				Timezone:  tzName,
			})
			if sErr != nil {
				return aw.Website.Domain, domain.StatsSummary{}, false
			}
			return aw.Website.Domain, st.StatsSummary, true
		},
		func(id uuid.UUID) (string, domain.StatsSummary, bool) {
			al, lErr := h.d.Service.GetLink(r.Context(), p, id)
			if lErr != nil {
				return "", domain.StatsSummary{}, false
			}
			st, sErr := h.d.Service.GetLinkStats(r.Context(), p, id, startAt, endAt, "prev")
			if sErr != nil {
				return al.Name, domain.StatsSummary{}, false
			}
			return al.Name, st.StatsSummary, true
		},
		func(id uuid.UUID) (string, domain.StatsSummary, bool) {
			ap, pErr := h.d.Service.GetPixel(r.Context(), p, id)
			if pErr != nil {
				return "", domain.StatsSummary{}, false
			}
			st, sErr := h.d.Service.GetPixelStats(r.Context(), p, id, startAt, endAt, "prev")
			if sErr != nil {
				return ap.Name, domain.StatsSummary{}, false
			}
			return ap.Name, st.StatsSummary, true
		},
		true,
	)

	shares, err := h.loadShareRowViews(r.Context(), p, loc, domain.ShareEntityBoard, boardID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	writableTeams, canCreatePersonal, _ := h.writableTeamsForUser(r.Context(), p)
	canClone := ab.Type != domain.BoardTypeDashboard && (canCreatePersonal || len(writableTeams) > 0)

	data := boardDetailPageData{
		chromeData:           chrome,
		Board:                ab.Board,
		TypeLabel:            formatBoardTypeLabel(loc, ab.Type),
		Item:                 buildEntityContextMeta(loc, ab.WorkspaceType, ab.TeamName, ab.EffectiveRole, ab.CanWrite, ab.CanManage),
		CanClone:             canClone,
		Range:                rangeKey,
		Ranges:               buildSimpleRangeOptionsWithTZ(loc, "/boards/"+boardID.String(), rangeKey, "", tzName),
		Rows:                 rows,
		Shares:               shares,
		ShareFormName:        sf.Name,
		ShareFormSlug:        sf.Slug,
		ShareFormTheme:       sf.Theme,
		ShareFormAllowFilter: sf.AllowFilter,
		FlashMessage:         flashMsg,
		ErrorMessage:         errMsg,
		FieldErrors:          fieldErrors,
	}
	renderPage(w, status, "board_detail", data)
}

func (h *handler) handleBoardClone(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	boardID, err := uuid.Parse(r.PathValue("boardId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	teamID, tErr := parseOptionalTeamID(r.FormValue("teamId"))
	if tErr != nil {
		h.renderBoardDetailPage(w, r, p, boardID, http.StatusBadRequest, "", i18n.T(loc, "err.validation"), shareFormState{AllowFilter: true}, map[string]string{
			"cloneTeamId": i18n.T(loc, "err.fieldTeam"),
		})
		return
	}
	if teamID == nil && !service.CanCreatePersonalWebsite(p) {
		if ab, gErr := h.d.Service.GetBoard(r.Context(), p, boardID); gErr == nil && ab.TeamID != nil {
			teamID = ab.TeamID
		}
	}

	cloned, err := h.d.Service.CloneBoard(r.Context(), p, boardID, "", "", nil, teamID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		var fields map[string]string
		if strings.Contains(err.Error(), "teamId") {
			fields = map[string]string{"cloneTeamId": i18n.T(loc, "err.fieldTeam")}
		}
		h.renderBoardDetailPage(w, r, p, boardID, httpStatusForServiceErr(err), "", friendlyServiceErr(loc, err), shareFormState{AllowFilter: true}, fields)
		return
	}
	http.Redirect(w, r, "/boards/"+cloned.ID.String()+"?notice=cloned", http.StatusSeeOther)
}

func (h *handler) handleBoardDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	boardID, err := uuid.Parse(r.PathValue("boardId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	if err := h.d.Service.DeleteBoard(r.Context(), p, boardID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	http.Redirect(w, r, "/boards?notice=deleted", http.StatusSeeOther)
}

// --- Shares CRUD Handlers (Websites, Links, Pixels, Boards) ---

func buildWebsiteShareSectionOptions(loc string, selected map[string]bool) []shareSectionOption {
	opts := make([]shareSectionOption, 0, len(domain.WebsiteShareSections))
	for _, sec := range domain.WebsiteShareSections {
		checked := true
		if selected != nil {
			checked = selected[sec]
		}
		opts = append(opts, shareSectionOption{
			Key:     sec,
			Label:   formatShareSectionLabel(loc, sec),
			Checked: checked,
		})
	}
	return opts
}

func parseShareForm(r *http.Request, allowSections bool) (name, slug string, params domain.ShareParameters, fieldKey string, err error) {
	_ = r.ParseForm()
	name = strings.TrimSpace(r.FormValue("name"))
	slug = strings.TrimSpace(r.FormValue("slug"))
	theme := strings.ToLower(strings.TrimSpace(r.FormValue("theme")))
	allowFilter := parseCheckbox(r.FormValue("allowFilter"))
	params = domain.ShareParameters{
		AllowFilter: &allowFilter,
		Theme:       theme,
	}
	if allowSections {
		secMap := make(map[string]bool, len(domain.WebsiteShareSections))
		for _, sec := range domain.WebsiteShareSections {
			secMap[sec] = false
		}
		for _, s := range r.Form["sections"] {
			s = strings.TrimSpace(s)
			if !domain.IsValidWebsiteShareSection(s) {
				if err == nil {
					fieldKey = "sections"
					err = domain.ErrValidation
				}
				continue
			}
			secMap[s] = true
		}
		params.Sections = secMap
	}
	if theme != "" && theme != "dark" && theme != "light" {
		if err == nil {
			fieldKey = "theme"
			err = domain.ErrValidation
		}
	}
	return name, slug, params, fieldKey, err
}

func shareFieldMessage(loc, fieldKey string) string {
	switch fieldKey {
	case "name", "shareName":
		return i18n.T(loc, "err.fieldName")
	case "slug", "shareSlug":
		return i18n.T(loc, "err.fieldSlug")
	case "theme", "shareTheme":
		return i18n.T(loc, "err.fieldTheme")
	case "sections":
		return i18n.T(loc, "err.fieldSections")
	default:
		return i18n.T(loc, "err.validation")
	}
}

func classifyShareServiceErr(loc string, err error, prefixShare bool) (map[string]string, string) {
	nameKey := "name"
	slugKey := "slug"
	themeKey := "theme"
	if prefixShare {
		nameKey = "shareName"
		slugKey = "shareSlug"
		themeKey = "shareTheme"
	}
	fields := make(map[string]string)
	if errors.Is(err, domain.ErrConflict) {
		msg := i18n.T(loc, "err.fieldSlugConflict")
		fields[slugKey] = msg
		return fields, msg
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "share name"):
		fields[nameKey] = i18n.T(loc, "err.fieldName")
	case strings.Contains(msg, "slug"):
		fields[slugKey] = i18n.T(loc, "err.fieldSlug")
	case strings.Contains(msg, "theme"):
		fields[themeKey] = i18n.T(loc, "err.fieldTheme")
	case strings.Contains(msg, "section") && !prefixShare:
		fields["sections"] = i18n.T(loc, "err.fieldSections")
	}
	return fields, friendlyServiceErr(loc, err)
}

func (h *handler) handleWebsiteSharesGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	var flashMsg string
	switch r.URL.Query().Get("notice") {
	case "created":
		flashMsg = i18n.T(loc, "shares.created")
	case "deleted":
		flashMsg = i18n.T(loc, "shares.deleted")
	}
	h.renderWebsiteSharesPage(w, r, p, websiteID, http.StatusOK, websiteSharesPageData{
		FormAllowFilter: true,
		FlashMessage:    flashMsg,
	})
}

func (h *handler) renderWebsiteSharesPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	websiteID uuid.UUID,
	status int,
	form websiteSharesPageData,
) {
	_, current, loc, chrome, ok := h.loadWebsiteContext(w, r, p, websiteID)
	if !ok {
		return
	}

	shares, err := h.loadShareRowViews(r.Context(), p, loc, domain.ShareEntityWebsite, websiteID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	form.chromeData = chrome
	form.Site = current
	form.Item = current
	form.Website = current.Website
	form.SubTabs = buildWebsiteSubTabs(loc, websiteID, "shares")
	form.Shares = shares
	if len(form.SectionOptions) == 0 {
		form.SectionOptions = buildWebsiteShareSectionOptions(loc, nil)
	}
	renderPage(w, status, "website_shares", form)
}

func (h *handler) handleWebsiteShareCreate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name, slug, params, badField, pErr := parseShareForm(r, true)
	formState := websiteSharesPageData{
		FormName:        name,
		FormSlug:        slug,
		FormTheme:       params.Theme,
		FormAllowFilter: params.IsFilterAllowed(),
		SectionOptions:  buildWebsiteShareSectionOptions(loc, params.Sections),
	}
	if pErr != nil {
		formState.ErrorMessage = i18n.T(loc, "err.validation")
		if badField != "" {
			formState.FieldErrors = map[string]string{badField: shareFieldMessage(loc, badField)}
		}
		h.renderWebsiteSharesPage(w, r, p, websiteID, http.StatusBadRequest, formState)
		return
	}

	if _, err := h.d.Service.CreateShare(r.Context(), p, domain.ShareEntityWebsite, websiteID, name, slug, params); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		fields, banner := classifyShareServiceErr(loc, err, false)
		formState.FieldErrors = fields
		formState.ErrorMessage = banner
		h.renderWebsiteSharesPage(w, r, p, websiteID, httpStatusForServiceErr(err), formState)
		return
	}
	http.Redirect(w, r, "/websites/"+websiteID.String()+"/shares?notice=created", http.StatusSeeOther)
}

func (h *handler) handleWebsiteShareDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	h.handleEntityShareDelete(w, r, p, domain.ShareEntityWebsite, "websiteId", "/websites/", "/shares?notice=deleted")
}

func (h *handler) handleLinkShareCreate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	h.handleEntityShareCreate(w, r, p, domain.ShareEntityLink, "linkId", "/links/", func(id uuid.UUID, status int, errMsg string, sf shareFormState, fields map[string]string) {
		h.renderLinkDetailPage(w, r, p, id, status, "", errMsg, sf, fields)
	})
}

func (h *handler) handleLinkShareDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	h.handleEntityShareDelete(w, r, p, domain.ShareEntityLink, "linkId", "/links/", "?notice=share_deleted")
}

func (h *handler) handlePixelShareCreate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	h.handleEntityShareCreate(w, r, p, domain.ShareEntityPixel, "pixelId", "/pixels/", func(id uuid.UUID, status int, errMsg string, sf shareFormState, fields map[string]string) {
		h.renderPixelDetailPage(w, r, p, id, status, "", errMsg, sf, fields)
	})
}

func (h *handler) handlePixelShareDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	h.handleEntityShareDelete(w, r, p, domain.ShareEntityPixel, "pixelId", "/pixels/", "?notice=share_deleted")
}

func (h *handler) handleBoardShareCreate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	h.handleEntityShareCreate(w, r, p, domain.ShareEntityBoard, "boardId", "/boards/", func(id uuid.UUID, status int, errMsg string, sf shareFormState, fields map[string]string) {
		h.renderBoardDetailPage(w, r, p, id, status, "", errMsg, sf, fields)
	})
}

func (h *handler) handleBoardShareDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	h.handleEntityShareDelete(w, r, p, domain.ShareEntityBoard, "boardId", "/boards/", "?notice=share_deleted")
}

func (h *handler) handleEntityShareCreate(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	entityType domain.ShareEntityType,
	pathParam, basePrefix string,
	onErr func(entityID uuid.UUID, status int, errMsg string, sf shareFormState, fields map[string]string),
) {
	entityID, err := uuid.Parse(r.PathValue(pathParam))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name, slug, params, badField, pErr := parseShareForm(r, false)
	sf := shareFormState{
		Name:        name,
		Slug:        slug,
		Theme:       params.Theme,
		AllowFilter: params.IsFilterAllowed(),
	}
	if pErr != nil {
		var fields map[string]string
		if badField == "theme" {
			fields = map[string]string{"shareTheme": shareFieldMessage(loc, "shareTheme")}
		}
		onErr(entityID, http.StatusBadRequest, i18n.T(loc, "err.validation"), sf, fields)
		return
	}
	if _, err := h.d.Service.CreateShare(r.Context(), p, entityType, entityID, name, slug, params); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		fields, banner := classifyShareServiceErr(loc, err, true)
		onErr(entityID, httpStatusForServiceErr(err), banner, sf, fields)
		return
	}
	http.Redirect(w, r, basePrefix+entityID.String()+"?notice=share_created", http.StatusSeeOther)
}

func (h *handler) handleEntityShareDelete(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	entityType domain.ShareEntityType,
	pathParam, basePrefix, redirectSuffix string,
) {
	entityID, err := uuid.Parse(r.PathValue(pathParam))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	shareID, err := uuid.Parse(r.PathValue("shareId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	sh, err := h.d.Service.GetShare(r.Context(), p, shareID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	if sh.EntityType != entityType || sh.EntityID != entityID {
		NotFoundHandler(w, r)
		return
	}
	if err := h.d.Service.DeleteShare(r.Context(), p, shareID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	http.Redirect(w, r, basePrefix+entityID.String()+redirectSuffix, http.StatusSeeOther)
}

// --- Unauthenticated Public Share View (/share/{slug}) ---

func buildPublicLocaleLinks(basePath, rangeKey string, allowFilter bool, activeLoc, tzName string) []PublicLocaleOption {
	langs := []struct {
		Code  string
		Label string
		IsLTR bool
	}{
		{Code: "en-US", Label: "en-US", IsLTR: true},
		{Code: "ja-JP", Label: "日本語", IsLTR: false},
		{Code: "he-IL", Label: "עברית", IsLTR: false},
	}
	out := make([]PublicLocaleOption, 0, len(langs))
	for _, l := range langs {
		v := url.Values{}
		if allowFilter && rangeKey != "" {
			v.Set("range", rangeKey)
		}
		if tzName != "" && tzName != "UTC" {
			v.Set("tz", tzName)
		}
		v.Set("lang", l.Code)
		out = append(out, PublicLocaleOption{
			Code:   l.Code,
			Locale: l.Code,
			Label:  l.Label,
			Href:   basePath + "?" + v.Encode(),
			Active: activeLoc == l.Code,
			IsLTR:  l.IsLTR,
		})
	}
	return out
}

func (h *handler) handlePublicShare(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")

	if h.publicShareLimiter != nil {
		if allowed, retryAfter := h.publicShareLimiter.Allow(h.clientIP(r)); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			loc := resolveAnonLocale(r, h.d.Config.DefaultLocale)
			theme := resolveAnonTheme(r)
			data := errorPageData{
				chromeData: chromeData{
					Locale:     loc,
					Dir:        i18n.Dir(loc),
					Theme:      theme,
					Title:      i18n.T(loc, "err.rateLimitedTitle"),
					PublicView: true,
				},
				StatusCode:   http.StatusTooManyRequests,
				ErrorTitle:   i18n.T(loc, "err.rateLimitedTitle"),
				ErrorMessage: i18n.T(loc, "err.rateLimitedMessage"),
				BackHref:     safeCurrentPath(r),
				BackLabel:    i18n.T(loc, "err.tryAgain"),
			}
			renderPage(w, http.StatusTooManyRequests, "error", data)
			return
		}
	}

	slug := strings.TrimSpace(r.PathValue("slug"))
	if slug == "" || h.d.Service == nil {
		NotFoundHandler(w, r)
		return
	}

	sh, tok, _, err := h.d.Service.ResolvePublicShare(r.Context(), slug)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrValidation) {
			NotFoundHandler(w, r)
			return
		}
		h.writeHTTPError(w, r, domain.Principal{}, httpStatusForServiceErr(err), err)
		return
	}

	loc := resolveAnonLocale(r, h.d.Config.DefaultLocale)
	theme := resolveAnonTheme(r)
	if sh.Parameters.Theme == "dark" || sh.Parameters.Theme == "light" {
		theme = sh.Parameters.Theme
	}

	entityName, entitySub, err := h.d.Service.GetSharedEntityName(r.Context(), sh.EntityType, sh.EntityID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		h.writeHTTPError(w, r, domain.Principal{}, httpStatusForServiceErr(err), err)
		return
	}
	displayEntity := entityName
	if entitySub != "" && entitySub != entityName {
		displayEntity = fmt.Sprintf("%s (%s)", entityName, entitySub)
	}

	tzName, tzLoc := requestTimezone(r)
	allowFilter := sh.Parameters.IsFilterAllowed()
	rawRange := ""
	if allowFilter {
		rawRange = r.URL.Query().Get("range")
	}
	rangeKey, startAt, endAt, unit := resolveRangeWindowInZone(rawRange, tzLoc)
	basePath := "/share/" + url.PathEscape(sh.Slug)
	extraLang := strings.TrimSpace(r.URL.Query().Get("lang"))

	data := sharePublicPageData{
		chromeData: chromeData{
			Locale:            loc,
			Dir:               i18n.Dir(loc),
			Theme:             theme,
			Title:             sh.Name,
			Authenticated:     false,
			PublicView:        true,
			PublicLocaleLinks: buildPublicLocaleLinks(basePath, rangeKey, allowFilter, loc, tzName),
			CurrentPath:       basePath,
		},
		Share:           sh,
		EntityName:      displayEntity,
		EntityTypeLabel: formatShareEntityTypeLabel(loc, sh.EntityType),
		AllowFilter:     allowFilter,
		Range:           rangeKey,
		Ranges:          buildSimpleRangeOptionsWithTZ(loc, basePath, rangeKey, extraLang, tzName),
	}

	switch sh.EntityType {
	case domain.ShareEntityWebsite:
		data.IsWebsite = true
		data.ShowOverview = service.IsSharedSectionAllowed(tok, "overview")
		data.ShowRealtime = service.IsSharedSectionAllowed(tok, "realtime")
		data.ShowBreakdown = service.IsSharedSectionAllowed(tok, "overview") || service.IsSharedSectionAllowed(tok, "breakdown")
		data.ShowEventsSummary = service.IsSharedSectionAllowed(tok, "events")

		f := store.AnalyticsFilter{
			StartAt:  startAt,
			EndAt:    endAt,
			Timezone: tzName,
			Unit:     unit,
		}
		if data.ShowOverview {
			stats, sErr := h.d.Service.GetSharedStats(r.Context(), tok, uuid.Nil, f)
			if sErr != nil && !errors.Is(sErr, domain.ErrForbidden) {
				h.writeHTTPError(w, r, domain.Principal{}, httpStatusForServiceErr(sErr), sErr)
				return
			}
			if sErr == nil {
				avgDur := int64(0)
				bouncePct := 0.0
				if stats.Visits > 0 {
					avgDur = stats.TotalTime / stats.Visits
					bouncePct = (float64(stats.Bounces) / float64(stats.Visits)) * 100.0
				}
				data.KPIs = []kpiCardData{
					buildCountKPI("visitors", i18n.T(loc, "analytics.kpi.visitors"), stats.Visitors, 0, false, true, ""),
					buildCountKPI("visits", i18n.T(loc, "analytics.kpi.visits"), stats.Visits, 0, false, true, ""),
					buildCountKPI("pageviews", i18n.T(loc, "analytics.kpi.pageviews"), stats.Pageviews, 0, false, true, ""),
					buildFloatPctKPI("bounceRate", i18n.T(loc, "analytics.kpi.bounceRate"), bouncePct, 0, false, false, ""),
					buildDurationKPI("avgDuration", i18n.T(loc, "analytics.kpi.avgDuration"), avgDur, 0, false, ""),
				}
			}

			series, pErr := h.d.Service.GetSharedPageviews(r.Context(), tok, uuid.Nil, f)
			if pErr == nil {
				data.TrajectorySVG, data.TrajectoryJSON = BuildTrajectorySVGInZone(loc, series, nil, "visitors", tzLoc)
			}
		}

		if data.ShowRealtime {
			active, rtErr := h.d.Service.GetSharedRealtime(r.Context(), tok, uuid.Nil)
			if rtErr == nil {
				data.ActiveVisitors = active
			}
		}

		if data.ShowBreakdown {
			metricFilter := f
			metricFilter.Limit = 10
			cards, maxMetric, mErr := buildMetricCardGroup(loc, websitePublicMetricSpecs, func(metricType string) ([]domain.MetricRow, error) {
				return h.d.Service.GetSharedMetrics(r.Context(), tok, uuid.Nil, metricType, metricFilter)
			})
			if mErr == nil {
				data.MetricCards = cards
				data.MaxMetric = maxMetric
			}
		}

		if data.ShowEventsSummary {
			evFilter := f
			evFilter.Limit = 10
			evRows, eErr := h.d.Service.GetSharedMetrics(r.Context(), tok, uuid.Nil, "event", evFilter)
			if eErr == nil {
				for _, row := range evRows {
					data.EventRows = append(data.EventRows, entityMetricRow{
						Label: row.X,
						Y:     row.Y,
						IsLTR: true,
					})
				}
			}
		}

	case domain.ShareEntityLink, domain.ShareEntityPixel:
		data.IsEntity = true
		if sh.EntityType == domain.ShareEntityLink {
			data.HitsLabel = i18n.T(loc, "links.clicks")
		} else {
			data.HitsLabel = i18n.T(loc, "pixels.hits")
		}

		f := store.AnalyticsFilter{
			StartAt:  startAt,
			EndAt:    endAt,
			Timezone: tzName,
			Unit:     unit,
		}
		stats, sErr := h.d.Service.GetSharedStats(r.Context(), tok, uuid.Nil, f)
		if sErr != nil {
			h.writeHTTPError(w, r, domain.Principal{}, httpStatusForServiceErr(sErr), sErr)
			return
		}
		data.EntityStats = stats.StatsSummary

		series, pErr := h.d.Service.GetSharedPageviews(r.Context(), tok, uuid.Nil, f)
		if pErr == nil {
			data.TrajectorySVG, data.TrajectoryJSON = BuildTrajectorySVGInZone(loc, series, nil, "pageviews", tzLoc)
		}

		metricFilter := f
		metricFilter.Limit = 15
		cards, maxMetric, mErr := buildMetricCardGroup(loc, entityDetailMetricSpecs, func(metricType string) ([]domain.MetricRow, error) {
			return h.d.Service.GetSharedMetrics(r.Context(), tok, uuid.Nil, metricType, metricFilter)
		})
		if mErr == nil {
			data.MetricCards = cards
			data.MaxMetric = maxMetric
		}

	case domain.ShareEntityBoard:
		data.IsBoard = true
		board, bErr := h.d.Service.GetSharedBoard(r.Context(), tok)
		if bErr != nil {
			h.writeHTTPError(w, r, domain.Principal{}, httpStatusForServiceErr(bErr), bErr)
			return
		}
		f := store.AnalyticsFilter{
			StartAt:  startAt,
			EndAt:    endAt,
			Timezone: tzName,
		}
		fetchShared := func(kind domain.ShareEntityType, id uuid.UUID) (string, domain.StatsSummary, bool) {
			name, sub, nErr := h.d.Service.GetSharedEntityName(r.Context(), kind, id)
			if nErr != nil {
				return "", domain.StatsSummary{}, false
			}
			label := name
			if kind == domain.ShareEntityWebsite && sub != "" {
				label = sub
			}
			st, sErr := h.d.Service.GetSharedStats(r.Context(), tok, id, f)
			if sErr != nil {
				return label, domain.StatsSummary{}, false
			}
			return label, st.StatsSummary, true
		}
		data.BoardRows = h.buildBoardRowViews(
			r.Context(),
			loc,
			board,
			startAt,
			endAt,
			func(id uuid.UUID) (string, domain.StatsSummary, bool) {
				return fetchShared(domain.ShareEntityWebsite, id)
			},
			func(id uuid.UUID) (string, domain.StatsSummary, bool) {
				return fetchShared(domain.ShareEntityLink, id)
			},
			func(id uuid.UUID) (string, domain.StatsSummary, bool) {
				return fetchShared(domain.ShareEntityPixel, id)
			},
			false,
		)
	}

	renderPage(w, http.StatusOK, "share_public", data)
}
