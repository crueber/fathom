package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/detect"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/ingest"
	"github.com/crueber/fathom/internal/ratelimit"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

const (
	visitWindowSeconds int64 = 1800
	maxEntityChartsIDs       = 50
)

// transparentGIF89a is an exact 43-byte 1x1 transparent GIF89a image.
var transparentGIF89a = []byte{
	0x47, 0x49, 0x46, 0x38, 0x39, 0x61, // "GIF89a"
	0x01, 0x00, 0x01, 0x00, // 1x1 logical screen
	0x80, 0x00, 0x00, // GCT flag=1, 2 colors
	0x00, 0x00, 0x00, // Color 0: black
	0xff, 0xff, 0xff, // Color 1: white
	0x21, 0xf9, 0x04, 0x01, // Graphic Control Extension (transparent)
	0x00, 0x00, 0x00, 0x00, // delay=0, transparent index=0
	0x2c, 0x00, 0x00, 0x00, 0x00, // Image Descriptor (0,0)
	0x01, 0x00, 0x01, 0x00, 0x00, // 1x1, no LCT
	0x02, 0x02, 0x44, 0x01, 0x00, // LZW min code size=2, image data
	0x3b, // Trailer
}

var entityMetricAllowlist = map[string]bool{
	"path":        true,
	"fullPath":    true,
	"entry":       true,
	"exit":        true,
	"referrer":    true,
	"domain":      true,
	"query":       true,
	"hostname":    true,
	"utmSource":   true,
	"utmMedium":   true,
	"utmCampaign": true,
	"utmContent":  true,
	"utmTerm":     true,
	"browser":     true,
	"os":          true,
	"device":      true,
	"screen":      true,
	"language":    true,
	"country":     true,
	"region":      true,
	"city":        true,
	"channel":     true,
}

func registerPhase6Routes(mux *http.ServeMux, auth func(authedHandler) http.HandlerFunc, svc *service.Service, cfg config.Config) {
	noStoreAuth := func(fn authedHandler) http.HandlerFunc {
		h := auth(fn)
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			h(w, r)
		}
	}

	registerLinkPixelRoutes(mux, noStoreAuth, svc, cfg)
	registerBoardShareRoutes(mux, noStoreAuth, svc, cfg)
}

func registerLinkPixelRoutes(mux *http.ServeMux, noStoreAuth func(authedHandler) http.HandlerFunc, svc *service.Service, cfg config.Config) {
	det, err := detect.New(cfg)
	if err != nil {
		slog.Warn("httpapi detect initialization failed; falling back to default detector", "err", err)
		det = nil
	}
	secretHex := ingest.DeriveSecretHex(cfg.AppSecret)
	hitLimiter := ratelimit.NewIPLimiter(2, 120)
	extractIP := newClientIPExtractor(cfg)

	// Unauthenticated public collection routes (zero auth cookies read/set).
	mux.HandleFunc("GET /q/{slug}", func(w http.ResponseWriter, r *http.Request) {
		if allowed, retryAfter := hitLimiter.Allow(extractIP(r)); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			WriteError(w, domain.ErrRateLimited)
			return
		}
		slug := strings.TrimSpace(r.PathValue("slug"))
		if slug == "" {
			WriteError(w, domain.ErrNotFound)
			return
		}
		isBot := !cfg.DisableBotCheck && det.IsBot(r.UserAgent())
		link, err := svc.GetLinkBySlugPublic(r.Context(), slug)
		if err != nil {
			WriteError(w, err)
			return
		}
		cleanURL, vErr := service.ValidateLinkURL(link.URL)
		if vErr != nil {
			WriteError(w, vErr)
			return
		}
		if !isBot {
			if hit, shouldRecord := buildEntityHit(r, link.ID, det, cfg, secretHex); shouldRecord {
				if recErr := svc.RecordLinkEvent(r.Context(), hit); recErr != nil {
					slog.Warn("record link event failed", "linkId", link.ID, "err", recErr)
				}
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, cleanURL, http.StatusFound)
	})

	mux.HandleFunc("GET /p/{slug}", func(w http.ResponseWriter, r *http.Request) {
		if allowed, retryAfter := hitLimiter.Allow(extractIP(r)); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			WriteError(w, domain.ErrRateLimited)
			return
		}
		slug := strings.TrimSpace(r.PathValue("slug"))
		if slug == "" {
			WriteError(w, domain.ErrNotFound)
			return
		}
		if !cfg.DisableBotCheck && det.IsBot(r.UserAgent()) {
			writeTransparentGIF(w)
			return
		}
		pixel, err := svc.GetPixelBySlugPublic(r.Context(), slug)
		if err != nil {
			WriteError(w, err)
			return
		}
		if hit, shouldRecord := buildEntityHit(r, pixel.ID, det, cfg, secretHex); shouldRecord {
			if recErr := svc.RecordPixelEvent(r.Context(), hit); recErr != nil {
				slog.Warn("record pixel event failed", "pixelId", pixel.ID, "err", recErr)
			}
		}
		writeTransparentGIF(w)
	})

	// Links CRUD & list
	mux.HandleFunc("GET /api/links", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		links, err := svc.ListAccessibleLinks(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		if links == nil {
			links = []domain.AccessibleLink{}
		}
		WriteJSON(w, http.StatusOK, links)
	}))

	mux.HandleFunc("POST /api/links", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		var req struct {
			Name   string     `json:"name"`
			URL    string     `json:"url"`
			Slug   string     `json:"slug"`
			TeamID *uuid.UUID `json:"teamId"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		if _, err := service.ValidateLinkURL(req.URL); err != nil {
			WriteError(w, err)
			return
		}
		created, err := svc.CreateLink(r.Context(), p, req.Name, req.URL, req.Slug, req.TeamID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, created)
	}))

	mux.HandleFunc("GET /api/links/charts", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		ids, startAt, endAt, tz, err := parseEntityChartsParams(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		if len(ids) == 0 {
			links, err := svc.ListAccessibleLinks(r.Context(), p)
			if err != nil {
				WriteError(w, err)
				return
			}
			ids = make([]uuid.UUID, 0, len(links))
			for _, item := range links {
				ids = append(ids, item.ID)
			}
		}
		charts, err := svc.GetLinkCharts(r.Context(), p, ids, startAt, endAt, tz)
		if err != nil {
			WriteError(w, err)
			return
		}
		if charts == nil {
			charts = map[uuid.UUID]domain.EntityListChart{}
		}
		WriteJSON(w, http.StatusOK, charts)
	}))

	mux.HandleFunc("GET /api/links/{linkId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		linkID, err := parsePathUUID(r, "linkId")
		if err != nil {
			WriteError(w, err)
			return
		}
		link, err := svc.GetLink(r.Context(), p, linkID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, link)
	}))

	updateLink := noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		linkID, err := parsePathUUID(r, "linkId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req struct {
			Name   *string    `json:"name"`
			URL    *string    `json:"url"`
			Slug   *string    `json:"slug"`
			TeamID *uuid.UUID `json:"teamId"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		if req.TeamID != nil {
			WriteError(w, fmt.Errorf("%w: teamId cannot be changed on update", domain.ErrValidation))
			return
		}
		if req.URL != nil {
			if _, err := service.ValidateLinkURL(*req.URL); err != nil {
				WriteError(w, err)
				return
			}
		}
		var name, targetURL, slug string
		if req.Name == nil || req.URL == nil || req.Slug == nil {
			cur, err := svc.GetLink(r.Context(), p, linkID)
			if err != nil {
				WriteError(w, err)
				return
			}
			name = cur.Name
			targetURL = cur.URL
			slug = cur.Slug
		}
		name = pickOptString(req.Name, name)
		targetURL = pickOptString(req.URL, targetURL)
		slug = pickOptString(req.Slug, slug)

		updated, err := svc.UpdateLink(r.Context(), p, linkID, name, targetURL, slug)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, updated)
	})
	mux.HandleFunc("POST /api/links/{linkId}", updateLink)
	mux.HandleFunc("PATCH /api/links/{linkId}", updateLink)

	mux.HandleFunc("DELETE /api/links/{linkId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		linkID, err := parsePathUUID(r, "linkId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteLink(r.Context(), p, linkID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("GET /api/teams/{teamId}/links", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teamID, err := parsePathUUID(r, "teamId")
		if err != nil {
			WriteError(w, err)
			return
		}
		links, err := svc.ListTeamLinks(r.Context(), p, teamID)
		if err != nil {
			WriteError(w, err)
			return
		}
		if links == nil {
			links = []domain.Link{}
		}
		WriteJSON(w, http.StatusOK, links)
	}))

	registerEntityAnalyticsRoutes(mux, noStoreAuth, entityAnalyticsHandlers{
		pathPrefix: "links",
		paramName:  "linkId",
		stats:      svc.GetLinkStats,
		pageviews:  svc.GetLinkPageviews,
		metrics:    svc.GetLinkMetrics,
		dateRange:  svc.GetLinkDateRange,
	})

	// Pixels CRUD & list
	mux.HandleFunc("GET /api/pixels", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		pixels, err := svc.ListAccessiblePixels(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		if pixels == nil {
			pixels = []domain.AccessiblePixel{}
		}
		WriteJSON(w, http.StatusOK, pixels)
	}))

	mux.HandleFunc("POST /api/pixels", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		var req struct {
			Name   string     `json:"name"`
			Slug   string     `json:"slug"`
			TeamID *uuid.UUID `json:"teamId"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		created, err := svc.CreatePixel(r.Context(), p, req.Name, req.Slug, req.TeamID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, created)
	}))

	mux.HandleFunc("GET /api/pixels/charts", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		ids, startAt, endAt, tz, err := parseEntityChartsParams(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		if len(ids) == 0 {
			pixels, err := svc.ListAccessiblePixels(r.Context(), p)
			if err != nil {
				WriteError(w, err)
				return
			}
			ids = make([]uuid.UUID, 0, len(pixels))
			for _, item := range pixels {
				ids = append(ids, item.ID)
			}
		}
		charts, err := svc.GetPixelCharts(r.Context(), p, ids, startAt, endAt, tz)
		if err != nil {
			WriteError(w, err)
			return
		}
		if charts == nil {
			charts = map[uuid.UUID]domain.EntityListChart{}
		}
		WriteJSON(w, http.StatusOK, charts)
	}))

	mux.HandleFunc("GET /api/pixels/{pixelId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		pixelID, err := parsePathUUID(r, "pixelId")
		if err != nil {
			WriteError(w, err)
			return
		}
		pixel, err := svc.GetPixel(r.Context(), p, pixelID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, pixel)
	}))

	updatePixel := noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		pixelID, err := parsePathUUID(r, "pixelId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req struct {
			Name   *string    `json:"name"`
			Slug   *string    `json:"slug"`
			TeamID *uuid.UUID `json:"teamId"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		if req.TeamID != nil {
			WriteError(w, fmt.Errorf("%w: teamId cannot be changed on update", domain.ErrValidation))
			return
		}
		var name, slug string
		if req.Name == nil || req.Slug == nil {
			cur, err := svc.GetPixel(r.Context(), p, pixelID)
			if err != nil {
				WriteError(w, err)
				return
			}
			name = cur.Name
			slug = cur.Slug
		}
		name = pickOptString(req.Name, name)
		slug = pickOptString(req.Slug, slug)

		updated, err := svc.UpdatePixel(r.Context(), p, pixelID, name, slug)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, updated)
	})
	mux.HandleFunc("POST /api/pixels/{pixelId}", updatePixel)
	mux.HandleFunc("PATCH /api/pixels/{pixelId}", updatePixel)

	mux.HandleFunc("DELETE /api/pixels/{pixelId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		pixelID, err := parsePathUUID(r, "pixelId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeletePixel(r.Context(), p, pixelID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("GET /api/teams/{teamId}/pixels", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teamID, err := parsePathUUID(r, "teamId")
		if err != nil {
			WriteError(w, err)
			return
		}
		pixels, err := svc.ListTeamPixels(r.Context(), p, teamID)
		if err != nil {
			WriteError(w, err)
			return
		}
		if pixels == nil {
			pixels = []domain.Pixel{}
		}
		WriteJSON(w, http.StatusOK, pixels)
	}))

	registerEntityAnalyticsRoutes(mux, noStoreAuth, entityAnalyticsHandlers{
		pathPrefix: "pixels",
		paramName:  "pixelId",
		stats:      svc.GetPixelStats,
		pageviews:  svc.GetPixelPageviews,
		metrics:    svc.GetPixelMetrics,
		dateRange:  svc.GetPixelDateRange,
	})
}

type entityAnalyticsHandlers struct {
	pathPrefix string
	paramName  string
	stats      func(context.Context, domain.Principal, uuid.UUID, time.Time, time.Time, string) (domain.StatsWithComparison, error)
	pageviews  func(context.Context, domain.Principal, uuid.UUID, time.Time, time.Time, string, string, string) (domain.PageviewsSeries, error)
	metrics    func(context.Context, domain.Principal, uuid.UUID, string, time.Time, time.Time, int, int) ([]domain.MetricRow, error)
	dateRange  func(context.Context, domain.Principal, uuid.UUID) (domain.DateRange, error)
}

func registerEntityAnalyticsRoutes(
	mux *http.ServeMux,
	noStoreAuth func(authedHandler) http.HandlerFunc,
	cfg entityAnalyticsHandlers,
) {
	base := fmt.Sprintf("/api/%s/{%s}", cfg.pathPrefix, cfg.paramName)

	mux.HandleFunc("GET "+base+"/stats", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		entityID, err := parsePathUUID(r, cfg.paramName)
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, entityID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		stats, err := cfg.stats(r.Context(), p, entityID, f.StartAt, f.EndAt, f.Compare)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, stats)
	}))

	mux.HandleFunc("GET "+base+"/pageviews", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		entityID, err := parsePathUUID(r, cfg.paramName)
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, entityID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		unit := store.ResolveUnit(f.StartAt, f.EndAt, f.Unit)
		series, err := cfg.pageviews(r.Context(), p, entityID, f.StartAt, f.EndAt, f.Timezone, unit, f.Compare)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, series)
	}))

	mux.HandleFunc("GET "+base+"/metrics", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		entityID, err := parsePathUUID(r, cfg.paramName)
		if err != nil {
			WriteError(w, err)
			return
		}
		metricType := strings.TrimSpace(r.URL.Query().Get("type"))
		if !entityMetricAllowlist[metricType] {
			WriteError(w, fmt.Errorf("%w: invalid entity metric type %q", domain.ErrValidation, metricType))
			return
		}
		f, err := parseAnalyticsFilter(r, entityID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := cfg.metrics(r.Context(), p, entityID, metricType, f.StartAt, f.EndAt, f.Limit, f.Offset)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.MetricRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET "+base+"/daterange", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		entityID, err := parsePathUUID(r, cfg.paramName)
		if err != nil {
			WriteError(w, err)
			return
		}
		dr, err := cfg.dateRange(r.Context(), p, entityID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, dr)
	}))
}

func parseEntityChartsParams(r *http.Request) ([]uuid.UUID, time.Time, time.Time, string, error) {
	q := r.URL.Query()
	var ids []uuid.UUID
	for _, rawVal := range q["ids"] {
		for _, part := range strings.Split(rawVal, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			id, err := uuid.Parse(trimmed)
			if err != nil {
				return nil, time.Time{}, time.Time{}, "", fmt.Errorf("%w: invalid id %q", domain.ErrValidation, trimmed)
			}
			if len(ids) >= maxEntityChartsIDs {
				return nil, time.Time{}, time.Time{}, "", fmt.Errorf("%w: at most %d ids are allowed", domain.ErrValidation, maxEntityChartsIDs)
			}
			ids = append(ids, id)
		}
	}

	tzRaw := strings.TrimSpace(q.Get("timezone"))
	if len(tzRaw) > 64 {
		return nil, time.Time{}, time.Time{}, "", fmt.Errorf("%w: timezone too long", domain.ErrValidation)
	}
	tzName, loc, err := store.ParseTimezone(tzRaw)
	if err != nil {
		return nil, time.Time{}, time.Time{}, "", fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}

	hasRange := q.Get("startAt") != "" || q.Get("endAt") != "" || q.Get("startDate") != "" || q.Get("endDate") != "" || q.Get("period") != ""
	var startAt, endAt time.Time
	if hasRange {
		startAt, endAt, err = parseDateRangeParams(q, loc, true)
		if err != nil {
			return nil, time.Time{}, time.Time{}, "", err
		}
	} else {
		endAt = time.Now().UTC()
		startAt = endAt.Add(-7 * 24 * time.Hour)
	}
	return ids, startAt, endAt, tzName, nil
}

// buildEntityHit performs bot-first and IP/ASN block checks via detect, returning false if the hit should not be recorded.
func buildEntityHit(
	r *http.Request,
	entityID uuid.UUID,
	det *detect.Detector,
	cfg config.Config,
	secretHex string,
) (domain.EntityHitEnvelope, bool) {
	ip := det.ExtractIP(r)
	ua := r.UserAgent()
	if !cfg.DisableBotCheck && det.IsBot(ua) {
		return domain.EntityHitEnvelope{}, false
	}
	if det.IsBlocked(ip) {
		return domain.EntityHitEnvelope{}, false
	}

	now := time.Now().UTC()
	salt := ingest.ComputeSalt(cfg.SaltRotation, now, "", false)
	sessionID := ingest.DeterministicUUID(secretHex, entityID.String(), ip, ua, salt)
	visitBucket := strconv.FormatInt(now.Unix()/visitWindowSeconds, 10)
	visitID := ingest.DeterministicUUID(secretHex, sessionID.String(), visitBucket)

	uaInfo := det.ParseUA(ua, "")
	geoInfo := det.LookupLocation(r, ip, true)

	parsedURL := ingest.ParseURLAndMarketing(r.URL.RequestURI(), cfg.RemoveTrailingSlash)
	hostname := normalizeRequestHost(r.Host)
	parsedRef := ingest.ParseReferrer(r.Referer(), hostname)

	return domain.EntityHitEnvelope{
		EventID:        uuid.NewSHA1(visitID, entityID[:]),
		EntityID:       entityID,
		SessionID:      sessionID,
		VisitID:        visitID,
		CreatedAt:      now,
		URLPath:        parsedURL.Path,
		URLQuery:       parsedURL.Query,
		UTMSource:      parsedURL.UTMSource,
		UTMMedium:      parsedURL.UTMMedium,
		UTMCampaign:    parsedURL.UTMCampaign,
		UTMContent:     parsedURL.UTMContent,
		UTMTerm:        parsedURL.UTMTerm,
		ReferrerDomain: parsedRef.Domain,
		Hostname:       hostname,
		Browser:        uaInfo.Browser,
		OS:             uaInfo.OS,
		Device:         uaInfo.Device,
		Language:       parseAcceptLanguage(r.Header.Get("Accept-Language")),
		Country:        geoInfo.Country,
		Region:         geoInfo.Region,
		City:           geoInfo.City,
	}, true
}

func writeTransparentGIF(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "image/gif")
	w.Header().Set("Content-Length", strconv.Itoa(len(transparentGIF89a)))
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(transparentGIF89a)
}

func normalizeRequestHost(host string) string {
	h := strings.TrimSpace(host)
	if h == "" {
		return ""
	}
	if u, err := url.Parse("http://" + h); err == nil && u.Hostname() != "" {
		h = u.Hostname()
	}
	return truncateHTTPField(strings.ToLower(h), 100)
}

func parseAcceptLanguage(header string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(header), ",")
	tag, _, _ := strings.Cut(first, ";")
	return truncateHTTPField(strings.TrimSpace(tag), 35)
}

func truncateHTTPField(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}
