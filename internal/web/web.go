package web

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/detect"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/i18n"
	"github.com/crueber/fathom/internal/ratelimit"
	"github.com/crueber/fathom/internal/service"
	"github.com/google/uuid"
)

const (
	localeCookieName    = "fathom_locale"
	themeCookieName     = "fathom_theme"
	maxWebFormBodyBytes = 64 << 10
)

// Deps provides decoupled service, config, auth, and CSRF dependencies to the web UI handlers.
type Deps struct {
	Service   *service.Service
	Config    config.Config
	OIDCReady func(context.Context) bool
	Auth      func(*http.Request) (domain.Principal, bool)
	CheckCSRF func(*http.Request, domain.Principal) bool
}

// Register mounts all Astral Observatory server-rendered UI and static asset routes on mux.
func Register(mux *http.ServeMux, d Deps) {
	trustedProxies, err := detect.ParseTrustedProxies(d.Config.TrustedProxies)
	if err != nil {
		slog.Warn("web: invalid trusted proxies config, ignoring", "err", err)
		trustedProxies = nil
	}
	h := &handler{
		d:                  d,
		publicShareLimiter: ratelimit.NewIPLimiter(2, 120),
		trustedProxies:     trustedProxies,
	}

	fileServer := http.StripPrefix("/static/", http.FileServer(http.FS(staticSubFS)))
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		assetName := strings.TrimPrefix(r.URL.Path, "/static/")
		if hash := staticAssetHashes[assetName]; hash != "" {
			etag := `"` + hash + `"`
			w.Header().Set("ETag", etag)
			if etagMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		fileServer.ServeHTTP(w, r)
	})

	faviconBytes, err := fs.ReadFile(staticSubFS, "favicon.svg")
	if err != nil {
		panic("web: read embedded static/favicon.svg: " + err.Error())
	}
	mux.HandleFunc("GET /favicon.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(faviconBytes)
		}
	})

	const robotsTxt = "User-agent: *\nDisallow: /\n"
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(robotsTxt))
		}
	})

	mux.HandleFunc("GET /{$}", h.handleRoot)
	mux.HandleFunc("GET /login", h.handleLogin)
	mux.HandleFunc("POST /locale", h.handleLocale)

	mux.HandleFunc("GET /websites", h.requireAuth(h.handleWebsitesList))
	mux.HandleFunc("POST /websites", h.requireAuthCSRF(h.handleWebsiteCreate))
	mux.HandleFunc("POST /websites/{websiteId}/pin", h.requireAuthCSRF(h.handleWebsitePin))
	mux.HandleFunc("POST /websites/{websiteId}/update", h.requireAuthCSRF(h.handleWebsiteUpdate))
	mux.HandleFunc("POST /websites/{websiteId}/reset", h.requireAuthCSRF(h.handleWebsiteReset))
	mux.HandleFunc("POST /websites/{websiteId}/transfer", h.requireAuthCSRF(h.handleWebsiteTransfer))
	mux.HandleFunc("POST /websites/{websiteId}/delete", h.requireAuthCSRF(h.handleWebsiteDelete))
	mux.HandleFunc("GET /websites/{websiteId}/realtime", h.requireAuth(h.handleWebsiteRealtime))
	mux.HandleFunc("GET /websites/{websiteId}/events", h.requireAuth(h.handleWebsiteEvents))
	mux.HandleFunc("GET /websites/{websiteId}/events/{eventId}", h.requireAuth(h.handleWebsiteEventDetail))
	mux.HandleFunc("GET /websites/{websiteId}/sessions", h.requireAuth(h.handleWebsiteSessions))
	mux.HandleFunc("GET /websites/{websiteId}/sessions/{sessionId}", h.requireAuth(h.handleWebsiteSessionDetail))
	mux.HandleFunc("POST /websites/{websiteId}/sessions/{sessionId}/delete", h.requireAuthCSRF(h.handleWebsiteSessionDelete))
	mux.HandleFunc("GET /websites/{websiteId}/export", h.requireAuth(h.handleWebsiteExport))
	mux.HandleFunc("GET /websites/{websiteId}/reports", h.requireAuth(h.handleWebsiteReportsGet))
	mux.HandleFunc("POST /websites/{websiteId}/reports/funnels", h.requireAuthCSRF(h.handleWebsiteReportsFunnelCreate))
	mux.HandleFunc("POST /websites/{websiteId}/reports/funnels/{funnelId}/delete", h.requireAuthCSRF(h.handleWebsiteReportsFunnelDelete))
	mux.HandleFunc("POST /websites/{websiteId}/reports/goals", h.requireAuthCSRF(h.handleWebsiteReportsGoalCreate))
	mux.HandleFunc("POST /websites/{websiteId}/reports/goals/{goalId}/delete", h.requireAuthCSRF(h.handleWebsiteReportsGoalDelete))
	mux.HandleFunc("GET /websites/{websiteId}/replays", h.requireAuth(h.handleWebsiteReplays))
	mux.HandleFunc("GET /websites/{websiteId}/replays/{replayId}", h.requireAuth(h.handleWebsiteReplayDetail))
	mux.HandleFunc("POST /websites/{websiteId}/replays/{replayId}/save", h.requireAuthCSRF(h.handleWebsiteReplaySave))
	mux.HandleFunc("POST /websites/{websiteId}/replays/{replayId}/unsave", h.requireAuthCSRF(h.handleWebsiteReplayUnsave))
	mux.HandleFunc("POST /websites/{websiteId}/replays/{replayId}/delete", h.requireAuthCSRF(h.handleWebsiteReplayDelete))
	mux.HandleFunc("GET /websites/{websiteId}/heatmaps", h.requireAuth(h.handleWebsiteHeatmaps))
	mux.HandleFunc("GET /websites/{websiteId}/errors", h.requireAuth(h.handleWebsiteErrors))
	mux.HandleFunc("GET /websites/{websiteId}/errors/{issueId}", h.requireAuth(h.handleWebsiteErrorDetail))
	mux.HandleFunc("POST /websites/{websiteId}/errors/{issueId}/status", h.requireAuthCSRF(h.handleWebsiteErrorStatus))
	mux.HandleFunc("POST /websites/{websiteId}/errors/{issueId}/delete", h.requireAuthCSRF(h.handleWebsiteErrorDelete))
	mux.HandleFunc("GET /websites/{websiteId}/segments", h.requireAuth(h.handleWebsiteSegmentsGet))
	mux.HandleFunc("POST /websites/{websiteId}/segments", h.requireAuthCSRF(h.handleWebsiteSegmentsPost))
	mux.HandleFunc("POST /websites/{websiteId}/segments/{segmentId}/delete", h.requireAuthCSRF(h.handleWebsiteSegmentDelete))
	mux.HandleFunc("POST /websites/{websiteId}/cohorts/{cohortId}/delete", h.requireAuthCSRF(h.handleWebsiteCohortDelete))
	mux.HandleFunc("GET /websites/{websiteId}/annotations", h.requireAuth(h.handleWebsiteAnnotationsGet))
	mux.HandleFunc("POST /websites/{websiteId}/annotations", h.requireAuthCSRF(h.handleWebsiteAnnotationsPost))
	mux.HandleFunc("POST /websites/{websiteId}/annotations/{annotationId}/delete", h.requireAuthCSRF(h.handleWebsiteAnnotationDelete))
	mux.HandleFunc("GET /websites/{websiteId}/shares", h.requireAuth(h.handleWebsiteSharesGet))
	mux.HandleFunc("POST /websites/{websiteId}/shares", h.requireAuthCSRF(h.handleWebsiteShareCreate))
	mux.HandleFunc("POST /websites/{websiteId}/shares/{shareId}/delete", h.requireAuthCSRF(h.handleWebsiteShareDelete))
	mux.HandleFunc("GET /websites/{websiteId}/settings", h.requireAuth(h.handleWebsiteSettingsGet))
	mux.HandleFunc("POST /websites/{websiteId}/settings/recorder", h.requireAuthCSRF(h.handleWebsiteRecorderSettingsPost))
	mux.HandleFunc("GET /websites/{websiteId}", h.requireAuth(h.handleWebsiteDetail))

	mux.HandleFunc("GET /dashboard", h.requireAuth(h.handleDashboardGet))
	mux.HandleFunc("POST /dashboard", h.requireAuthCSRF(h.handleDashboardPost))

	mux.HandleFunc("GET /links", h.requireAuth(h.handleLinksList))
	mux.HandleFunc("POST /links", h.requireAuthCSRF(h.handleLinkCreate))
	mux.HandleFunc("GET /links/{linkId}", h.requireAuth(h.handleLinkDetail))
	mux.HandleFunc("POST /links/{linkId}/update", h.requireAuthCSRF(h.handleLinkUpdate))
	mux.HandleFunc("POST /links/{linkId}/delete", h.requireAuthCSRF(h.handleLinkDelete))
	mux.HandleFunc("POST /links/{linkId}/shares", h.requireAuthCSRF(h.handleLinkShareCreate))
	mux.HandleFunc("POST /links/{linkId}/shares/{shareId}/delete", h.requireAuthCSRF(h.handleLinkShareDelete))

	mux.HandleFunc("GET /pixels", h.requireAuth(h.handlePixelsList))
	mux.HandleFunc("POST /pixels", h.requireAuthCSRF(h.handlePixelCreate))
	mux.HandleFunc("GET /pixels/{pixelId}", h.requireAuth(h.handlePixelDetail))
	mux.HandleFunc("POST /pixels/{pixelId}/update", h.requireAuthCSRF(h.handlePixelUpdate))
	mux.HandleFunc("POST /pixels/{pixelId}/delete", h.requireAuthCSRF(h.handlePixelDelete))
	mux.HandleFunc("POST /pixels/{pixelId}/shares", h.requireAuthCSRF(h.handlePixelShareCreate))
	mux.HandleFunc("POST /pixels/{pixelId}/shares/{shareId}/delete", h.requireAuthCSRF(h.handlePixelShareDelete))

	mux.HandleFunc("GET /boards", h.requireAuth(h.handleBoardsList))
	mux.HandleFunc("POST /boards", h.requireAuthCSRF(h.handleBoardCreate))
	mux.HandleFunc("GET /boards/{boardId}", h.requireAuth(h.handleBoardDetail))
	mux.HandleFunc("POST /boards/{boardId}/clone", h.requireAuthCSRF(h.handleBoardClone))
	mux.HandleFunc("POST /boards/{boardId}/delete", h.requireAuthCSRF(h.handleBoardDelete))
	mux.HandleFunc("POST /boards/{boardId}/shares", h.requireAuthCSRF(h.handleBoardShareCreate))
	mux.HandleFunc("POST /boards/{boardId}/shares/{shareId}/delete", h.requireAuthCSRF(h.handleBoardShareDelete))

	mux.HandleFunc("GET /share/{slug}", h.handlePublicShare)

	mux.HandleFunc("GET /teams", h.requireAuth(h.handleTeamsList))
	mux.HandleFunc("POST /teams", h.requireAuthCSRF(h.handleTeamCreate))
	mux.HandleFunc("POST /teams/join", h.requireAuthCSRF(h.handleTeamJoin))
	mux.HandleFunc("GET /teams/{teamId}", h.requireAuth(h.handleTeamDetail))
	mux.HandleFunc("POST /teams/{teamId}/update", h.requireAuthCSRF(h.handleTeamUpdate))
	mux.HandleFunc("GET /teams/{teamId}/members/search", h.handleTeamMemberSearch)
	mux.HandleFunc("POST /teams/{teamId}/members", h.requireAuthCSRF(h.handleTeamAddMember))
	mux.HandleFunc("POST /teams/{teamId}/members/role", h.requireAuthCSRF(h.handleTeamMemberRole))
	mux.HandleFunc("POST /teams/{teamId}/members/remove", h.requireAuthCSRF(h.handleTeamMemberRemove))
	mux.HandleFunc("POST /teams/{teamId}/delete", h.requireAuthCSRF(h.handleTeamDelete))

	mux.HandleFunc("GET /settings/profile", h.requireAuth(h.handleProfileGet))
	mux.HandleFunc("POST /settings/profile", h.requireAuthCSRF(h.handleProfilePost))
	mux.HandleFunc("GET /settings/api-keys", h.requireAuth(h.handleAPIKeysGet))
	mux.HandleFunc("POST /settings/api-keys", h.requireAuthCSRF(h.handleAPIKeysPost))
	mux.HandleFunc("POST /settings/api-keys/{keyId}/delete", h.requireAuthCSRF(h.handleAPIKeyDelete))

	mux.HandleFunc("GET /admin/sso", h.requireAdmin(h.handleAdminSSOGet))
	mux.HandleFunc("POST /admin/sso", h.requireAdminCSRF(h.handleAdminSSOPost))
	mux.HandleFunc("GET /admin/users", h.requireAdmin(h.handleAdminUsersGet))
	mux.HandleFunc("POST /admin/users/{userId}/active", h.requireAdminCSRF(h.handleAdminUserActivePost))
	mux.HandleFunc("GET /admin/teams", h.requireAdmin(h.handleAdminTeamsGet))
}

// NotFoundHandler renders a branded HTTP 404 Astral Observatory page.
func NotFoundHandler(w http.ResponseWriter, r *http.Request) {
	loc := resolveAnonLocale(r, i18n.DefaultLocale)
	theme := resolveAnonTheme(r)
	data := errorPageData{
		chromeData: chromeData{
			Locale: loc,
			Dir:    i18n.Dir(loc),
			Theme:  theme,
			Title:  i18n.T(loc, "err.notFoundTitle"),
		},
		StatusCode:   http.StatusNotFound,
		ErrorTitle:   i18n.T(loc, "err.notFoundTitle"),
		ErrorMessage: i18n.T(loc, "err.notFoundMessage"),
		BackHref:     "/websites",
		BackLabel:    i18n.T(loc, "err.backHome"),
	}
	renderPage(w, http.StatusNotFound, "error", data)
}

type handler struct {
	d                  Deps
	publicShareLimiter *ratelimit.IPLimiter
	trustedProxies     []*net.IPNet
}

func (h *handler) clientIP(r *http.Request) string {
	return detect.ExtractIP(r, h.d.Config.ClientIPHeader, h.trustedProxies)
}

type PublicLocaleOption struct {
	Code   string
	Locale string
	Label  string
	Href   string
	Active bool
	IsLTR  bool
}

type chromeData struct {
	Locale             string
	Dir                string
	Theme              string
	Title              string
	Authenticated      bool
	PublicView         bool
	PublicLocaleLinks  []PublicLocaleOption
	CSRFToken          string
	ActiveNav          string
	CurrentPath        string
	User               domain.User
	IsAdmin            bool
	TotalWebsites      int
	PinnedWebsites     []SiteItem
	SwitcherGroups     []SwitcherGroup
	CurrentSite        *SiteItem
	ShowBackToWebsites bool
}

type SiteItem struct {
	Website       domain.Website
	WorkspaceType string
	WorkspaceKey  string
	WorkspaceName string
	TeamName      string
	EffectiveRole string
	RoleLabel     string
	ViewOnly      bool
	CanManage     bool
	Pinned        bool
	Initial       string
}

type SwitcherGroup struct {
	Label string
	Items []SiteItem
}

type ScopePill struct {
	Key      string
	Label    string
	DotClass string
	Count    int
}

type loginPageData struct {
	chromeData
	ErrorBanner string
	OIDCReady   bool
}

type websitesPageData struct {
	chromeData
	AllSites          []SiteItem
	FilteredSites     []SiteItem
	ScopePills        []ScopePill
	ActiveScope       string
	SearchQuery       string
	WritableTeams     []domain.TeamWithRole
	CanCreatePersonal bool
	CanCreateAny      bool
	FormName          string
	FormDomain        string
	FormTeamID        string
	FlashMessage      string
	ErrorMessage      string
}

type TransferOption struct {
	Value    string
	Label    string
	Selected bool
}

type teamListRow struct {
	Team      domain.TeamWithRole
	CanManage bool
}

type teamsPageData struct {
	chromeData
	Teams         []teamListRow
	CanCreateTeam bool
	CreateName    string
	JoinCode      string
	FlashMessage  string
	ErrorMessage  string
}

type teamDetailPageData struct {
	chromeData
	Team           domain.TeamWithRole
	Members        []domain.TeamMember
	TeamWebsites   []domain.Website
	CanManage      bool
	CanDelete      bool
	AddMemberQuery string
	AddMemberRole  string
	FlashMessage   string
	ErrorMessage   string
}

type profilePageData struct {
	chromeData
	Saved        bool
	ErrorMessage string
}

type apiKeysPageData struct {
	chromeData
	Keys         []domain.APIKey
	NewRawKey    string
	ErrorMessage string
}

type adminSSOPageData struct {
	chromeData
	Settings     domain.OIDCSettings
	Saved        bool
	ErrorMessage string
}

type adminUsersPageData struct {
	chromeData
	Users        []domain.User
	FlashMessage string
	ErrorMessage string
}

type adminTeamsPageData struct {
	chromeData
	Teams []domain.TeamWithRole
}

type errorPageData struct {
	chromeData
	StatusCode   int
	ErrorTitle   string
	ErrorMessage string
	BackHref     string
	BackLabel    string
}

type authFunc func(http.ResponseWriter, *http.Request, domain.Principal)

func (h *handler) requireAuth(next authFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := h.authenticate(r)
		if !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next(w, r, p)
	}
}

func (h *handler) requireAuthCSRF(next authFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := h.authenticate(r)
		if !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxWebFormBodyBytes)
		}
		if err := r.ParseForm(); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				h.renderRequestTooLarge(w, r, p)
				return
			}
		}
		if !h.checkCSRF(r, p) {
			h.renderForbidden(w, r, p)
			return
		}
		next(w, r, p)
	}
}

func (h *handler) requireAdmin(next authFunc) http.HandlerFunc {
	return h.requireAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		if !service.IsAdmin(p) || p.AuthMethod == domain.AuthAPIKey {
			h.renderForbidden(w, r, p)
			return
		}
		next(w, r, p)
	})
}

func (h *handler) requireAdminCSRF(next authFunc) http.HandlerFunc {
	return h.requireAuthCSRF(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		if !service.IsAdmin(p) || p.AuthMethod == domain.AuthAPIKey {
			h.renderForbidden(w, r, p)
			return
		}
		next(w, r, p)
	})
}

func (h *handler) authenticate(r *http.Request) (domain.Principal, bool) {
	if h.d.Auth == nil {
		return domain.Principal{}, false
	}
	return h.d.Auth(r)
}

func (h *handler) checkCSRF(r *http.Request, p domain.Principal) bool {
	_ = r.ParseForm()
	if h.d.CheckCSRF != nil {
		return h.d.CheckCSRF(r, p)
	}
	if p.CSRFToken == "" {
		return false
	}
	token := r.FormValue("_csrf")
	return subtle.ConstantTimeCompare([]byte(token), []byte(p.CSRFToken)) == 1
}

func (h *handler) renderForbidden(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	chrome, err := h.buildChrome(r, p, "", i18n.T(resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale), "err.forbidden"), true, nil)
	if err != nil {
		loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
		chrome = chromeData{
			Locale: loc,
			Dir:    i18n.Dir(loc),
			Theme:  normalizeTheme(p.User.Theme),
			Title:  i18n.T(loc, "err.forbidden"),
		}
	}
	data := errorPageData{
		chromeData:   chrome,
		StatusCode:   http.StatusForbidden,
		ErrorTitle:   i18n.T(chrome.Locale, "err.forbidden"),
		ErrorMessage: i18n.T(chrome.Locale, "err.forbidden"),
		BackHref:     "/websites",
		BackLabel:    i18n.T(chrome.Locale, "err.backHome"),
	}
	renderPage(w, http.StatusForbidden, "error", data)
}

func (h *handler) renderRequestTooLarge(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "", i18n.T(loc, "err.payloadTooLargeTitle"), true, nil)
	if err != nil {
		chrome = chromeData{
			Locale: loc,
			Dir:    i18n.Dir(loc),
			Theme:  normalizeTheme(p.User.Theme),
			Title:  i18n.T(loc, "err.payloadTooLargeTitle"),
		}
	}
	data := errorPageData{
		chromeData:   chrome,
		StatusCode:   http.StatusRequestEntityTooLarge,
		ErrorTitle:   i18n.T(loc, "err.payloadTooLargeTitle"),
		ErrorMessage: i18n.T(loc, "err.payloadTooLargeMessage"),
		BackHref:     "/websites",
		BackLabel:    i18n.T(loc, "err.backHome"),
	}
	renderPage(w, http.StatusRequestEntityTooLarge, "error", data)
}

func (h *handler) handleRoot(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authenticate(r); ok {
		http.Redirect(w, r, "/websites", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (h *handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authenticate(r); ok && r.URL.Query().Get("error") == "" {
		http.Redirect(w, r, "/websites", http.StatusSeeOther)
		return
	}

	loc := resolveAnonLocale(r, h.d.Config.DefaultLocale)
	theme := resolveAnonTheme(r)

	var errBanner string
	switch r.URL.Query().Get("error") {
	case "denied":
		errBanner = i18n.T(loc, "login.errorDenied")
	case "failed":
		errBanner = i18n.T(loc, "login.errorFailed")
	case "unconfigured":
		errBanner = i18n.T(loc, "login.errorUnconfigured")
	}

	oidcReady := true
	if h.d.OIDCReady != nil {
		oidcReady = h.d.OIDCReady(r.Context())
	}

	data := loginPageData{
		chromeData: chromeData{
			Locale: loc,
			Dir:    i18n.Dir(loc),
			Theme:  theme,
			Title:  i18n.T(loc, "login.title"),
		},
		ErrorBanner: errBanner,
		OIDCReady:   oidcReady,
	}
	renderPage(w, http.StatusOK, "login", data)
}

func (h *handler) handleLocale(w http.ResponseWriter, r *http.Request) {
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxWebFormBodyBytes)
	}
	if err := r.ParseForm(); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}
	}
	p, ok := h.authenticate(r)
	if ok && !h.checkCSRF(r, p) {
		h.renderForbidden(w, r, p)
		return
	}

	raw := strings.TrimSpace(r.FormValue("locale"))
	if raw == "" {
		raw = strings.TrimSpace(r.FormValue("lang"))
	}
	loc := i18n.Normalize(raw)

	if ok && h.d.Service != nil && strings.TrimSpace(p.User.DisplayName) != "" {
		theme := normalizeTheme(p.User.Theme)
		_, _ = h.d.Service.UpdateProfile(r.Context(), p, p.User.DisplayName, loc, theme)
	}

	http.SetCookie(w, &http.Cookie{
		Name:     localeCookieName,
		Value:    loc,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.d.Config.CookieSecure,
		MaxAge:   365 * 24 * 3600,
	})

	var target string
	if ok {
		target = safeRedirect(r.FormValue("redirect"), safeRedirect(refererPath(r), "/websites"))
	} else {
		target = "/login"
		if cand := safeUnauthLocaleRedirect(r.FormValue("redirect")); cand != "" {
			target = cand
		} else if ref := safeUnauthLocaleRedirect(refererPath(r)); ref != "" {
			target = ref
		}
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (h *handler) handleWebsitesList(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	h.renderWebsitesPage(w, r, p, http.StatusOK, "", "", "", "", "")
}

func (h *handler) renderWebsitesPage(
	w http.ResponseWriter,
	r *http.Request,
	p domain.Principal,
	status int,
	formName, formDomain, formTeamID, flashMsg, errMsg string,
) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "websites", i18n.T(loc, "websites.title"), false, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	allSites, err := h.buildSiteItems(r.Context(), p, loc)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	teams, err := h.d.Service.ListMyTeams(r.Context(), p)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	var writableTeams []domain.TeamWithRole
	for _, tm := range teams {
		if service.IsAdmin(p) || tm.Role == domain.TeamRoleOwner || tm.Role == domain.TeamRoleManager || tm.Role == domain.TeamRoleMember {
			writableTeams = append(writableTeams, tm)
		}
	}
	canCreatePersonal := service.CanCreatePersonalWebsite(p)

	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope == "" {
		scope = "all"
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	qLower := strings.ToLower(query)

	// Collect scope counts and distinct teams present in accessible websites.
	pinnedCount := 0
	personalCount := 0
	teamCounts := make(map[uuid.UUID]int)
	teamNames := make(map[uuid.UUID]string)
	teamDots := make(map[uuid.UUID]string)
	for _, s := range allSites {
		if s.Pinned {
			pinnedCount++
		}
		if s.WorkspaceType == "personal" {
			personalCount++
		} else if s.Website.TeamID != nil {
			tid := *s.Website.TeamID
			teamCounts[tid]++
			teamNames[tid] = s.TeamName
			teamDots[tid] = s.WorkspaceKey
		}
	}

	var teamIDs []uuid.UUID
	for tid := range teamCounts {
		teamIDs = append(teamIDs, tid)
	}
	sort.Slice(teamIDs, func(i, j int) bool {
		ni := strings.ToLower(teamNames[teamIDs[i]])
		nj := strings.ToLower(teamNames[teamIDs[j]])
		if ni != nj {
			return ni < nj
		}
		return teamIDs[i].String() < teamIDs[j].String()
	})

	pills := []ScopePill{
		{Key: "all", Label: i18n.T(loc, "websites.all"), Count: len(allSites)},
		{Key: "pinned", Label: i18n.T(loc, "websites.pinnedOnly"), Count: pinnedCount},
		{Key: "personal", Label: i18n.T(loc, "websites.personal"), DotClass: "ws-personal", Count: personalCount},
	}
	for _, tid := range teamIDs {
		pills = append(pills, ScopePill{
			Key:      "team:" + tid.String(),
			Label:    teamNames[tid],
			DotClass: teamDots[tid],
			Count:    teamCounts[tid],
		})
	}

	var filtered []SiteItem
	for _, s := range allSites {
		switch {
		case scope == "pinned":
			if !s.Pinned {
				continue
			}
		case scope == "personal":
			if s.WorkspaceType != "personal" {
				continue
			}
		case strings.HasPrefix(scope, "team:"):
			wantID := strings.TrimPrefix(scope, "team:")
			if s.Website.TeamID == nil || s.Website.TeamID.String() != wantID {
				continue
			}
		}

		if qLower != "" {
			hay := strings.ToLower(s.Website.Domain + " " + s.Website.Name + " " + s.WorkspaceName + " " + s.RoleLabel)
			if !strings.Contains(hay, qLower) {
				continue
			}
		}
		filtered = append(filtered, s)
	}

	data := websitesPageData{
		chromeData:        chrome,
		AllSites:          allSites,
		FilteredSites:     filtered,
		ScopePills:        pills,
		ActiveScope:       scope,
		SearchQuery:       query,
		WritableTeams:     writableTeams,
		CanCreatePersonal: canCreatePersonal,
		CanCreateAny:      canCreatePersonal || len(writableTeams) > 0,
		FormName:          formName,
		FormDomain:        formDomain,
		FormTeamID:        formTeamID,
		FlashMessage:      flashMsg,
		ErrorMessage:      errMsg,
	}
	renderPage(w, status, "websites", data)
}

func (h *handler) handleWebsiteCreate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	domainName := strings.TrimSpace(r.FormValue("domain"))
	teamRaw := strings.TrimSpace(r.FormValue("teamId"))

	var teamID *uuid.UUID
	if teamRaw != "" {
		parsed, err := uuid.Parse(teamRaw)
		if err != nil {
			h.renderWebsitesPage(w, r, p, http.StatusBadRequest, name, domainName, teamRaw, "", i18n.T(loc, "err.validation"))
			return
		}
		teamID = &parsed
	}

	created, err := h.d.Service.CreateWebsite(r.Context(), p, name, domainName, teamID)
	if err != nil {
		status := httpStatusForServiceErr(err)
		msg := friendlyServiceErr(loc, err)
		h.renderWebsitesPage(w, r, p, status, name, domainName, teamRaw, "", msg)
		return
	}

	http.Redirect(w, r, "/websites/"+created.ID.String(), http.StatusSeeOther)
}

func (h *handler) handleWebsitePin(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}

	rawPinned := strings.TrimSpace(strings.ToLower(r.FormValue("pinned")))
	pinned := rawPinned == "true" || rawPinned == "1" || rawPinned == "on"

	if err := h.d.Service.SetWebsitePinned(r.Context(), p, websiteID, pinned); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	target := safeRedirect(r.FormValue("redirect"), "/websites")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func websiteManageRedirectTarget(r *http.Request, websiteID uuid.UUID) (string, bool) {
	settingsPath := "/websites/" + websiteID.String() + "/settings"
	redir := safeRedirect(r.FormValue("redirect"), "")
	if redir == settingsPath {
		return settingsPath, true
	}
	if redir == "" && strings.HasSuffix(strings.TrimSuffix(refererPath(r), "/"), "/settings") {
		return settingsPath, true
	}
	return "/websites/" + websiteID.String(), false
}

func (h *handler) renderWebsiteManageError(w http.ResponseWriter, r *http.Request, p domain.Principal, websiteID uuid.UUID, fromSettings bool, status int, errMsg string) {
	if fromSettings {
		h.renderWebsiteSettingsPage(w, r, p, websiteID, status, "", errMsg)
		return
	}
	h.renderWebsiteDetailPage(w, r, p, websiteID, status, "", errMsg)
}

func (h *handler) handleWebsiteUpdate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	domainName := strings.TrimSpace(r.FormValue("domain"))
	targetBase, fromSettings := websiteManageRedirectTarget(r, websiteID)

	if _, err := h.d.Service.UpdateWebsite(r.Context(), p, websiteID, name, domainName); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		h.renderWebsiteManageError(w, r, p, websiteID, fromSettings, httpStatusForServiceErr(err), friendlyServiceErr(loc, err))
		return
	}
	http.Redirect(w, r, targetBase+"?notice=updated", http.StatusSeeOther)
}

func (h *handler) handleWebsiteReset(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	targetBase, fromSettings := websiteManageRedirectTarget(r, websiteID)
	if err := h.d.Service.ResetWebsite(r.Context(), p, websiteID); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		h.renderWebsiteManageError(w, r, p, websiteID, fromSettings, httpStatusForServiceErr(err), friendlyServiceErr(loc, err))
		return
	}
	http.Redirect(w, r, targetBase+"?notice=reset", http.StatusSeeOther)
}

func (h *handler) handleWebsiteTransfer(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	targetBase, fromSettings := websiteManageRedirectTarget(r, websiteID)

	newUserID, newTeamID, err := parseTransferTarget(r, p)
	if err != nil {
		h.renderWebsiteManageError(w, r, p, websiteID, fromSettings, http.StatusBadRequest, i18n.T(loc, "err.validation"))
		return
	}

	if _, err := h.d.Service.TransferWebsite(r.Context(), p, websiteID, newUserID, newTeamID); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		h.renderWebsiteManageError(w, r, p, websiteID, fromSettings, httpStatusForServiceErr(err), friendlyServiceErr(loc, err))
		return
	}
	http.Redirect(w, r, targetBase+"?notice=transferred", http.StatusSeeOther)
}

func parseTransferTarget(r *http.Request, p domain.Principal) (*uuid.UUID, *uuid.UUID, error) {
	if target := strings.TrimSpace(r.FormValue("target")); target != "" {
		if target == "personal" {
			uid := p.User.ID
			return &uid, nil, nil
		}
		if rawID, ok := strings.CutPrefix(target, "user:"); ok {
			uid, err := uuid.Parse(strings.TrimSpace(rawID))
			if err != nil {
				return nil, nil, domain.ErrValidation
			}
			return &uid, nil, nil
		}
		if rawID, ok := strings.CutPrefix(target, "team:"); ok {
			tid, err := uuid.Parse(strings.TrimSpace(rawID))
			if err != nil {
				return nil, nil, domain.ErrValidation
			}
			return nil, &tid, nil
		}
		return nil, nil, domain.ErrValidation
	}

	var newUserID, newTeamID *uuid.UUID
	if raw := strings.TrimSpace(r.FormValue("userId")); raw != "" {
		uid, err := uuid.Parse(raw)
		if err != nil {
			return nil, nil, domain.ErrValidation
		}
		newUserID = &uid
	}
	if raw := strings.TrimSpace(r.FormValue("teamId")); raw != "" {
		tid, err := uuid.Parse(raw)
		if err != nil {
			return nil, nil, domain.ErrValidation
		}
		newTeamID = &tid
	}
	return newUserID, newTeamID, nil
}

func (h *handler) handleWebsiteDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	websiteID, err := uuid.Parse(r.PathValue("websiteId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	if err := h.d.Service.DeleteWebsite(r.Context(), p, websiteID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	http.Redirect(w, r, "/websites", http.StatusSeeOther)
}

func (h *handler) handleWebsiteDetail(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
	}
	h.renderWebsiteDetailPage(w, r, p, websiteID, http.StatusOK, flashMsg, "")
}

func (h *handler) buildTransferOptions(ctx context.Context, p domain.Principal, loc string, w domain.Website) []TransferOption {
	var opts []TransferOption
	if service.CanCreatePersonalWebsite(p) {
		opts = append(opts, TransferOption{
			Value:    "personal",
			Label:    i18n.T(loc, "websites.personalAccount"),
			Selected: w.UserID != nil && *w.UserID == p.User.ID,
		})
	}

	var teams []domain.TeamWithRole
	if service.IsAdmin(p) && p.AuthMethod != domain.AuthAPIKey {
		teams, _ = h.d.Service.ListAllTeamsAdmin(ctx, p)
	} else {
		teams, _ = h.d.Service.ListMyTeams(ctx, p)
	}
	for _, tm := range teams {
		if !service.IsAdmin(p) && tm.Role != domain.TeamRoleOwner && tm.Role != domain.TeamRoleManager && tm.Role != domain.TeamRoleMember {
			continue
		}
		opts = append(opts, TransferOption{
			Value:    "team:" + tm.Team.ID.String(),
			Label:    i18n.T(loc, "websites.team") + " · " + tm.Team.Name,
			Selected: w.TeamID != nil && *w.TeamID == tm.Team.ID,
		})
	}
	return opts
}

func buildTrackerScriptURL(baseURL string, aliases []string) string {
	scriptPath := "/script.js"
	for _, alias := range aliases {
		trimmed := strings.TrimSpace(alias)
		if trimmed != "" {
			if !strings.HasPrefix(trimmed, "/") {
				trimmed = "/" + trimmed
			}
			scriptPath = trimmed
			break
		}
	}
	return baseURL + scriptPath
}

func (h *handler) handleTeamsList(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	h.renderTeamsPage(w, r, p, http.StatusOK, "", "", "", "")
}

func (h *handler) renderTeamsPage(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, createName, joinCode, flashMsg, errMsg string) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "teams", i18n.T(loc, "teams.title"), true, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	teams, err := h.d.Service.ListMyTeams(r.Context(), p)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	rows := make([]teamListRow, 0, len(teams))
	for _, tm := range teams {
		rows = append(rows, teamListRow{
			Team:      tm,
			CanManage: service.IsAdmin(p) || tm.Role == domain.TeamRoleOwner || tm.Role == domain.TeamRoleManager,
		})
	}

	data := teamsPageData{
		chromeData:    chrome,
		Teams:         rows,
		CanCreateTeam: service.CanCreateTeam(p),
		CreateName:    createName,
		JoinCode:      joinCode,
		FlashMessage:  flashMsg,
		ErrorMessage:  errMsg,
	}
	renderPage(w, status, "teams", data)
}

func (h *handler) handleTeamCreate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	team, err := h.d.Service.CreateTeam(r.Context(), p, name)
	if err != nil {
		h.renderTeamsPage(w, r, p, httpStatusForServiceErr(err), name, "", "", friendlyServiceErr(loc, err))
		return
	}
	http.Redirect(w, r, "/teams/"+team.ID.String(), http.StatusSeeOther)
}

func (h *handler) handleTeamJoin(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	code := strings.TrimSpace(r.FormValue("accessCode"))
	team, err := h.d.Service.JoinTeamByAccessCode(r.Context(), p, code)
	if err != nil {
		h.renderTeamsPage(w, r, p, httpStatusForServiceErr(err), "", code, "", friendlyServiceErr(loc, err))
		return
	}
	http.Redirect(w, r, "/teams/"+team.ID.String(), http.StatusSeeOther)
}

func (h *handler) handleTeamDetail(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	teamID, err := uuid.Parse(r.PathValue("teamId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	h.renderTeamDetailPage(w, r, p, teamID, http.StatusOK, "", "")
}

func (h *handler) renderTeamDetailPage(w http.ResponseWriter, r *http.Request, p domain.Principal, teamID uuid.UUID, status int, flashMsg, errMsg string) {
	h.renderTeamDetailPageWithForm(w, r, p, teamID, status, flashMsg, errMsg, "", "")
}

func (h *handler) renderTeamDetailPageWithForm(w http.ResponseWriter, r *http.Request, p domain.Principal, teamID uuid.UUID, status int, flashMsg, errMsg, addMemberQuery, addMemberRole string) {
	tm, err := h.d.Service.GetTeam(r.Context(), p, teamID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	members, err := h.d.Service.ListTeamMembers(r.Context(), p, teamID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	websites, err := h.d.Service.ListTeamWebsites(r.Context(), p, teamID)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	chrome, err := h.buildChrome(r, p, "teams", tm.Team.Name, true, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}

	canManage := service.IsAdmin(p) || tm.Role == domain.TeamRoleOwner || tm.Role == domain.TeamRoleManager
	canDelete := service.IsAdmin(p) || tm.Role == domain.TeamRoleOwner

	data := teamDetailPageData{
		chromeData:     chrome,
		Team:           tm,
		Members:        members,
		TeamWebsites:   websites,
		CanManage:      canManage,
		CanDelete:      canDelete,
		AddMemberQuery: addMemberQuery,
		AddMemberRole:  addMemberRole,
		FlashMessage:   flashMsg,
		ErrorMessage:   errMsg,
	}
	renderPage(w, status, "team_detail", data)
}

func (h *handler) handleTeamUpdate(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	teamID, err := uuid.Parse(r.PathValue("teamId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	regen := strings.TrimSpace(strings.ToLower(r.FormValue("regenerateAccessCode"))) == "true"

	if _, err := h.d.Service.UpdateTeam(r.Context(), p, teamID, name, regen); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		h.renderTeamDetailPage(w, r, p, teamID, httpStatusForServiceErr(err), "", friendlyServiceErr(loc, err))
		return
	}
	http.Redirect(w, r, "/teams/"+teamID.String(), http.StatusSeeOther)
}

type memberSearchUserDTO struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Username    string `json:"username"`
	Email       string `json:"email"`
}

func writeWebJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (h *handler) handleTeamMemberSearch(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticate(r)
	if !ok {
		writeWebJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	teamID, err := uuid.Parse(r.PathValue("teamId"))
	if err != nil {
		writeWebJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := parsePositiveIntParam(r.URL.Query().Get("limit"), 10)
	candidates, err := h.d.Service.SearchTeamMemberCandidates(r.Context(), p, teamID, q, limit)
	if err != nil {
		status := httpStatusForServiceErr(err)
		switch status {
		case http.StatusNotFound:
			writeWebJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		case http.StatusForbidden:
			writeWebJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		case http.StatusBadRequest:
			writeWebJSON(w, http.StatusBadRequest, map[string]string{"error": "validation error"})
		default:
			slog.Error("team member search failed", "teamId", teamID.String(), "err", err)
			writeWebJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		}
		return
	}

	users := make([]memberSearchUserDTO, 0, len(candidates))
	for _, c := range candidates {
		users = append(users, memberSearchUserDTO{
			ID:          c.ID.String(),
			DisplayName: c.DisplayName,
			Username:    c.Username,
			Email:       c.Email,
		})
	}
	writeWebJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (h *handler) handleTeamAddMember(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	teamID, err := uuid.Parse(r.PathValue("teamId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	rawUserID := strings.TrimSpace(r.FormValue("userId"))
	rawMember := strings.TrimSpace(r.FormValue("member"))
	role := domain.TeamRole(strings.TrimSpace(r.FormValue("role")))
	if _, err := h.d.Service.AddTeamMemberByIdentifier(r.Context(), p, teamID, rawUserID, rawMember, role); err != nil {
		status := httpStatusForServiceErr(err)
		if errors.Is(err, domain.ErrNotFound) {
			status = http.StatusNotFound
		}
		h.renderTeamDetailPageWithForm(w, r, p, teamID, status, "", friendlyServiceErr(loc, err), rawMember, string(role))
		return
	}
	http.Redirect(w, r, "/teams/"+teamID.String(), http.StatusSeeOther)
}

func (h *handler) handleTeamMemberRole(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	teamID, err := uuid.Parse(r.PathValue("teamId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	userID, err := uuid.Parse(strings.TrimSpace(r.FormValue("userId")))
	if err != nil {
		h.renderTeamDetailPage(w, r, p, teamID, http.StatusBadRequest, "", i18n.T(loc, "err.validation"))
		return
	}
	role := domain.TeamRole(strings.TrimSpace(r.FormValue("role")))
	if _, err := h.d.Service.UpdateTeamMemberRole(r.Context(), p, teamID, userID, role); err != nil {
		h.renderTeamDetailPage(w, r, p, teamID, httpStatusForServiceErr(err), "", friendlyServiceErr(loc, err))
		return
	}
	http.Redirect(w, r, "/teams/"+teamID.String(), http.StatusSeeOther)
}

func (h *handler) handleTeamMemberRemove(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	teamID, err := uuid.Parse(r.PathValue("teamId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	userID, err := uuid.Parse(strings.TrimSpace(r.FormValue("userId")))
	if err != nil {
		h.renderTeamDetailPage(w, r, p, teamID, http.StatusBadRequest, "", i18n.T(loc, "err.validation"))
		return
	}
	if err := h.d.Service.RemoveTeamMember(r.Context(), p, teamID, userID); err != nil {
		h.renderTeamDetailPage(w, r, p, teamID, httpStatusForServiceErr(err), "", friendlyServiceErr(loc, err))
		return
	}
	if userID == p.User.ID && !service.IsAdmin(p) {
		http.Redirect(w, r, "/teams", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/teams/"+teamID.String(), http.StatusSeeOther)
}

func (h *handler) handleTeamDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	teamID, err := uuid.Parse(r.PathValue("teamId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	if err := h.d.Service.DeleteTeam(r.Context(), p, teamID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	http.Redirect(w, r, "/teams", http.StatusSeeOther)
}

func (h *handler) handleProfileGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "profile", i18n.T(loc, "profile.title"), true, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}
	data := profilePageData{
		chromeData: chrome,
		Saved:      r.URL.Query().Get("saved") == "1",
	}
	renderPage(w, http.StatusOK, "profile", data)
}

func (h *handler) handleProfilePost(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	displayName := strings.TrimSpace(r.FormValue("displayName"))
	newLocale := strings.TrimSpace(r.FormValue("locale"))
	newTheme := strings.TrimSpace(r.FormValue("theme"))

	updated, err := h.d.Service.UpdateProfile(r.Context(), p, displayName, newLocale, newTheme)
	if err != nil {
		chrome, cErr := h.buildChrome(r, p, "profile", i18n.T(loc, "profile.title"), true, nil)
		if cErr != nil {
			h.writeHTTPError(w, r, p, http.StatusInternalServerError, cErr)
			return
		}
		data := profilePageData{
			chromeData:   chrome,
			ErrorMessage: friendlyServiceErr(loc, err),
		}
		renderPage(w, httpStatusForServiceErr(err), "profile", data)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     localeCookieName,
		Value:    updated.Locale,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.d.Config.CookieSecure,
		MaxAge:   365 * 24 * 3600,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     themeCookieName,
		Value:    normalizeTheme(updated.Theme),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.d.Config.CookieSecure,
		MaxAge:   365 * 24 * 3600,
	})

	http.Redirect(w, r, "/settings/profile?saved=1", http.StatusSeeOther)
}

func (h *handler) handleAPIKeysGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	h.renderAPIKeysPage(w, r, p, http.StatusOK, "", "")
}

func (h *handler) renderAPIKeysPage(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, newRawKey, errMsg string) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	chrome, err := h.buildChrome(r, p, "api_keys", i18n.T(loc, "keys.title"), true, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}
	keys, err := h.d.Service.ListAPIKeys(r.Context(), p)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}

	data := apiKeysPageData{
		chromeData:   chrome,
		Keys:         keys,
		NewRawKey:    newRawKey,
		ErrorMessage: errMsg,
	}
	renderPage(w, status, "api_keys", data)
}

func (h *handler) handleAPIKeysPost(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	name := strings.TrimSpace(r.FormValue("name"))
	created, err := h.d.Service.CreateAPIKey(r.Context(), p, name, nil)
	if err != nil {
		h.renderAPIKeysPage(w, r, p, httpStatusForServiceErr(err), "", friendlyServiceErr(loc, err))
		return
	}
	// Render directly on creation so the one-time raw token is displayed once without persisting in URL/session.
	h.renderAPIKeysPage(w, r, p, http.StatusCreated, created.RawKey, "")
}

func (h *handler) handleAPIKeyDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	keyID, err := uuid.Parse(r.PathValue("keyId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	if err := h.d.Service.DeleteAPIKey(r.Context(), p, keyID); err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	http.Redirect(w, r, "/settings/api-keys", http.StatusSeeOther)
}

func (h *handler) handleAdminSSOGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	settings, err := h.d.Service.GetOIDCSettings(r.Context(), p)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	chrome, err := h.buildChrome(r, p, "admin_sso", i18n.T(loc, "admin.sso.title"), true, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}
	data := adminSSOPageData{
		chromeData: chrome,
		Settings:   settings,
		Saved:      r.URL.Query().Get("saved") == "1",
	}
	renderPage(w, http.StatusOK, "admin_sso", data)
}

func (h *handler) handleAdminSSOPost(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	upd := domain.OIDCSettingsUpdate{
		Issuer:        strings.TrimSpace(r.FormValue("issuer")),
		ClientID:      strings.TrimSpace(r.FormValue("clientId")),
		ClientSecret:  strings.TrimSpace(r.FormValue("clientSecret")),
		Scopes:        strings.TrimSpace(r.FormValue("scopes")),
		EmailClaim:    strings.TrimSpace(r.FormValue("emailClaim")),
		NameClaim:     strings.TrimSpace(r.FormValue("nameClaim")),
		UsernameClaim: strings.TrimSpace(r.FormValue("usernameClaim")),
		GroupsClaim:   strings.TrimSpace(r.FormValue("groupsClaim")),
		AdminGroup:    strings.TrimSpace(r.FormValue("adminGroup")),
		UserGroup:     strings.TrimSpace(r.FormValue("userGroup")),
		ViewerGroup:   strings.TrimSpace(r.FormValue("viewerGroup")),
		TeamPrefix:    strings.TrimSpace(r.FormValue("teamPrefix")),
		RequireGroup:  parseCheckbox(r.FormValue("requireGroup")),
		AutoProvision: parseCheckbox(r.FormValue("autoProvision")),
	}

	if _, err := h.d.Service.UpdateOIDCSettings(r.Context(), p, upd); err != nil {
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		settings, _ := h.d.Service.GetOIDCSettings(r.Context(), p)
		chrome, cErr := h.buildChrome(r, p, "admin_sso", i18n.T(loc, "admin.sso.title"), true, nil)
		if cErr != nil {
			h.writeHTTPError(w, r, p, http.StatusInternalServerError, cErr)
			return
		}
		data := adminSSOPageData{
			chromeData:   chrome,
			Settings:     settings,
			ErrorMessage: friendlyServiceErr(loc, err),
		}
		renderPage(w, httpStatusForServiceErr(err), "admin_sso", data)
		return
	}
	http.Redirect(w, r, "/admin/sso?saved=1", http.StatusSeeOther)
}

func (h *handler) handleAdminUsersGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	h.renderAdminUsersPage(w, r, p, http.StatusOK, "", "")
}

func (h *handler) renderAdminUsersPage(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, flashMsg, errMsg string) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	users, err := h.d.Service.ListUsers(r.Context(), p)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	chrome, err := h.buildChrome(r, p, "admin_users", i18n.T(loc, "admin.users.title"), true, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}
	data := adminUsersPageData{
		chromeData:   chrome,
		Users:        users,
		FlashMessage: flashMsg,
		ErrorMessage: errMsg,
	}
	renderPage(w, status, "admin_users", data)
}

func (h *handler) handleAdminUserActivePost(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	userID, err := uuid.Parse(r.PathValue("userId"))
	if err != nil {
		NotFoundHandler(w, r)
		return
	}
	active := strings.TrimSpace(strings.ToLower(r.FormValue("active"))) == "true"
	if _, err := h.d.Service.SetUserActive(r.Context(), p, userID, active); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			NotFoundHandler(w, r)
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			h.renderForbidden(w, r, p)
			return
		}
		h.renderAdminUsersPage(w, r, p, httpStatusForServiceErr(err), "", friendlyServiceErr(loc, err))
		return
	}
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (h *handler) handleAdminTeamsGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	teams, err := h.d.Service.ListAllTeamsAdmin(r.Context(), p)
	if err != nil {
		h.writeServiceHTTPError(w, r, p, err)
		return
	}
	chrome, err := h.buildChrome(r, p, "admin_teams", i18n.T(loc, "admin.teams.title"), true, nil)
	if err != nil {
		h.writeHTTPError(w, r, p, http.StatusInternalServerError, err)
		return
	}
	data := adminTeamsPageData{
		chromeData: chrome,
		Teams:      teams,
	}
	renderPage(w, http.StatusOK, "admin_teams", data)
}

func (h *handler) buildChrome(
	r *http.Request,
	p domain.Principal,
	activeNav, title string,
	showBack bool,
	currentSite *SiteItem,
) (chromeData, error) {
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	allSites, err := h.buildSiteItems(r.Context(), p, loc)
	if err != nil {
		return chromeData{}, err
	}
	return h.buildChromeFromSites(r, p, loc, activeNav, title, showBack, currentSite, allSites)
}

func (h *handler) buildChromeFromSites(
	r *http.Request,
	p domain.Principal,
	loc, activeNav, title string,
	showBack bool,
	currentSite *SiteItem,
	allSites []SiteItem,
) (chromeData, error) {
	var pinned []SiteItem
	var personal []SiteItem
	teamBuckets := make(map[string][]SiteItem)
	var teamNames []string

	for _, s := range allSites {
		if s.Pinned {
			pinned = append(pinned, s)
		}
		if s.WorkspaceType == "personal" {
			personal = append(personal, s)
		} else {
			if _, ok := teamBuckets[s.TeamName]; !ok {
				teamNames = append(teamNames, s.TeamName)
			}
			teamBuckets[s.TeamName] = append(teamBuckets[s.TeamName], s)
		}
	}
	sort.Strings(teamNames)

	var groups []SwitcherGroup
	if len(pinned) > 0 {
		groups = append(groups, SwitcherGroup{
			Label: i18n.T(loc, "nav.pinned"),
			Items: pinned,
		})
	}
	if len(personal) > 0 {
		groups = append(groups, SwitcherGroup{
			Label: i18n.T(loc, "websites.personal"),
			Items: personal,
		})
	}
	for _, tn := range teamNames {
		groups = append(groups, SwitcherGroup{
			Label: tn,
			Items: teamBuckets[tn],
		})
	}

	return chromeData{
		Locale:             loc,
		Dir:                i18n.Dir(loc),
		Theme:              normalizeTheme(p.User.Theme),
		Title:              title,
		Authenticated:      true,
		CSRFToken:          p.CSRFToken,
		ActiveNav:          activeNav,
		CurrentPath:        safeCurrentPath(r),
		User:               p.User,
		IsAdmin:            service.IsAdmin(p),
		TotalWebsites:      len(allSites),
		PinnedWebsites:     pinned,
		SwitcherGroups:     groups,
		CurrentSite:        currentSite,
		ShowBackToWebsites: showBack,
	}, nil
}

func (h *handler) buildSiteItems(ctx context.Context, p domain.Principal, loc string) ([]SiteItem, error) {
	if h.d.Service == nil {
		return nil, nil
	}
	raw, err := h.d.Service.ListAccessibleWebsites(ctx, p)
	if err != nil {
		return nil, err
	}

	// Assign deterministic workspace palette colors to distinct teams.
	teamIDSet := make(map[uuid.UUID]string)
	var teamIDs []uuid.UUID
	for _, aw := range raw {
		if aw.WorkspaceType != "personal" && aw.Website.TeamID != nil {
			tid := *aw.Website.TeamID
			if _, ok := teamIDSet[tid]; !ok {
				teamIDSet[tid] = aw.TeamName
				teamIDs = append(teamIDs, tid)
			}
		}
	}
	sort.Slice(teamIDs, func(i, j int) bool {
		ni := strings.ToLower(teamIDSet[teamIDs[i]])
		nj := strings.ToLower(teamIDSet[teamIDs[j]])
		if ni != nj {
			return ni < nj
		}
		return teamIDs[i].String() < teamIDs[j].String()
	})
	teamColors := make(map[uuid.UUID]string, len(teamIDs))
	for idx, tid := range teamIDs {
		if idx%2 == 0 {
			teamColors[tid] = "ws-teal"
		} else {
			teamColors[tid] = "ws-indigo"
		}
	}

	items := make([]SiteItem, 0, len(raw))
	for _, aw := range raw {
		wsKey := "ws-personal"
		if aw.WorkspaceType != "personal" {
			wsKey = "ws-teal"
			if aw.Website.TeamID != nil {
				if c, ok := teamColors[*aw.Website.TeamID]; ok {
					wsKey = c
				}
			}
		}
		items = append(items, toSiteItem(aw, loc, wsKey))
	}
	return items, nil
}

func toSiteItem(aw domain.AccessibleWebsite, loc, wsKey string) SiteItem {
	wsName := aw.TeamName
	if aw.WorkspaceType == "personal" || wsName == "" {
		wsName = i18n.T(loc, "websites.personal")
	}

	initial := "W"
	if r, _ := utf8.DecodeRuneInString(strings.TrimSpace(aw.Website.Domain)); r != utf8.RuneError && r != 0 {
		initial = strings.ToUpper(string(r))
	}

	viewOnly := aw.EffectiveRole == string(domain.RoleViewOnly) || aw.EffectiveRole == string(domain.TeamRoleViewOnly)

	return SiteItem{
		Website:       aw.Website,
		WorkspaceType: aw.WorkspaceType,
		WorkspaceKey:  wsKey,
		WorkspaceName: wsName,
		TeamName:      aw.TeamName,
		EffectiveRole: aw.EffectiveRole,
		RoleLabel:     formatRoleLabel(loc, aw.EffectiveRole),
		ViewOnly:      viewOnly,
		CanManage:     aw.CanManage,
		Pinned:        aw.Pinned,
		Initial:       initial,
	}
}

func formatRoleLabel(loc, role string) string {
	switch role {
	case "owner":
		return i18n.T(loc, "roles.owner")
	case string(domain.RoleAdmin):
		return i18n.T(loc, "roles.admin")
	case string(domain.TeamRoleOwner):
		return i18n.T(loc, "roles.teamOwner")
	case string(domain.TeamRoleManager):
		return i18n.T(loc, "roles.manager")
	case string(domain.TeamRoleMember):
		return i18n.T(loc, "roles.member")
	case string(domain.TeamRoleViewOnly), string(domain.RoleViewOnly):
		return i18n.T(loc, "roles.viewOnly")
	default:
		return role
	}
}

func resolveAnonLocale(r *http.Request, defaultLoc string) string {
	var cookieLoc string
	if c, err := r.Cookie(localeCookieName); err == nil {
		cookieLoc = c.Value
	}
	return i18n.ResolveLocale(
		r.URL.Query().Get("lang"),
		cookieLoc,
		"",
		r.Header.Get("Accept-Language"),
		defaultLoc,
	)
}

func resolveUserLocale(r *http.Request, userPref, defaultLoc string) string {
	var cookieLoc string
	if c, err := r.Cookie(localeCookieName); err == nil {
		cookieLoc = c.Value
	}
	return i18n.ResolveLocale(
		r.URL.Query().Get("lang"),
		cookieLoc,
		userPref,
		r.Header.Get("Accept-Language"),
		defaultLoc,
	)
}

func resolveAnonTheme(r *http.Request) string {
	if c, err := r.Cookie(themeCookieName); err == nil {
		return normalizeTheme(c.Value)
	}
	return "dark"
}

func normalizeTheme(theme string) string {
	switch strings.ToLower(strings.TrimSpace(theme)) {
	case "light":
		return "light"
	default:
		return "dark"
	}
}

func parseCheckbox(raw string) bool {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "true", "1", "on", "yes":
		return true
	default:
		return false
	}
}

func safeCurrentPath(r *http.Request) string {
	if r.URL == nil {
		return "/websites"
	}
	p := r.URL.RequestURI()
	return safeRedirect(p, "/websites")
}

func refererPath(r *http.Request) string {
	ref := strings.TrimSpace(r.Referer())
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	return u.RequestURI()
}

// SafeRedirect validates candidate as an internal relative path redirect target,
// returning fallback if candidate is empty, external, protocol-relative, or contains control characters.
func SafeRedirect(candidate, fallback string) string {
	return safeRedirect(candidate, fallback)
}

func safeUnauthLocaleRedirect(candidate string) string {
	s := safeRedirect(candidate, "")
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || (u.Path != "/" && u.Path != "/login") {
		return ""
	}
	return s
}

func safeRedirect(candidate, fallback string) string {
	c := strings.TrimSpace(candidate)
	if c == "" || !strings.HasPrefix(c, "/") || strings.Contains(c, "//") || strings.Contains(c, "\\") {
		return fallback
	}
	for _, r := range c {
		if r < 0x20 || r == 0x7f {
			return fallback
		}
	}
	u, err := url.Parse(c)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return fallback
	}
	return c
}

func httpStatusForServiceErr(err error) int {
	switch {
	case errors.Is(err, domain.ErrValidation):
		return http.StatusBadRequest
	case errors.Is(err, domain.ErrUnauthorized):
		return http.StatusUnauthorized
	case errors.Is(err, domain.ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, domain.ErrConflict):
		return http.StatusConflict
	case errors.Is(err, domain.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	default:
		return http.StatusInternalServerError
	}
}

func friendlyServiceErr(loc string, err error) string {
	if err == nil {
		return ""
	}
	if status := httpStatusForServiceErr(err); status >= http.StatusInternalServerError {
		if status == http.StatusGatewayTimeout {
			return domain.ErrTimeout.Error()
		}
		return "internal server error"
	}
	switch {
	case errors.Is(err, domain.ErrForbidden):
		return i18n.T(loc, "err.forbidden")
	case errors.Is(err, domain.ErrNotFound):
		return i18n.T(loc, "err.notFoundMessage")
	case errors.Is(err, domain.ErrValidation):
		return i18n.T(loc, "err.validation")
	default:
		return err.Error()
	}
}

func (h *handler) writeHTTPError(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, err error) {
	if status >= http.StatusInternalServerError {
		method := ""
		path := ""
		if r != nil {
			method = r.Method
			if r.URL != nil {
				path = r.URL.Path
			}
		}
		slog.Error("web request error", "method", method, "path", path, "status", status, "err", err)
		msg := "internal server error"
		if status == http.StatusGatewayTimeout {
			msg = domain.ErrTimeout.Error()
		}
		http.Error(w, msg, status)
		return
	}
	loc := resolveUserLocale(r, p.User.Locale, h.d.Config.DefaultLocale)
	http.Error(w, friendlyServiceErr(loc, err), status)
}

func etagMatches(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" || etag == "" {
		return false
	}
	for _, part := range strings.Split(ifNoneMatch, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" || cand == etag || strings.TrimPrefix(cand, "W/") == etag {
			return true
		}
	}
	return false
}

func (h *handler) writeServiceHTTPError(w http.ResponseWriter, r *http.Request, p domain.Principal, err error) {
	if errors.Is(err, domain.ErrNotFound) {
		NotFoundHandler(w, r)
		return
	}
	if errors.Is(err, domain.ErrForbidden) {
		h.renderForbidden(w, r, p)
		return
	}
	h.writeHTTPError(w, r, p, httpStatusForServiceErr(err), err)
}
