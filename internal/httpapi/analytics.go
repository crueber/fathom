package httpapi

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"path"
	"strings"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
)

func registerAnalyticsRoutes(mux *http.ServeMux, auth func(authedHandler) http.HandlerFunc, svc *service.Service) {
	noStore := func(h authedHandler) http.HandlerFunc {
		return withReadTimeout(config.Config{}, auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
			w.Header().Set("Cache-Control", "no-store")
			h(w, r, p)
		}))
	}

	mux.HandleFunc("GET /api/websites/{websiteId}/stats", noStore(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		stats, err := svc.GetWebsiteStats(r.Context(), p, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, stats)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/pageviews", noStore(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		series, err := svc.GetWebsitePageviews(r.Context(), p, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, series)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/metrics", noStore(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		metricType := strings.TrimSpace(r.URL.Query().Get("type"))
		if !store.IsValidMetricType(metricType) {
			WriteError(w, fmt.Errorf("%w: invalid metric type %q", domain.ErrValidation, metricType))
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := svc.GetWebsiteMetrics(r.Context(), p, metricType, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.MetricRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/metrics/expanded", noStore(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		metricType := strings.TrimSpace(r.URL.Query().Get("type"))
		if !store.IsValidMetricType(metricType) {
			WriteError(w, fmt.Errorf("%w: invalid metric type %q", domain.ErrValidation, metricType))
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := svc.GetWebsiteExpandedMetrics(r.Context(), p, metricType, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.ExpandedMetricRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/values", noStore(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		field := strings.TrimSpace(r.URL.Query().Get("type"))
		if !store.IsValidValueField(field) {
			WriteError(w, fmt.Errorf("%w: invalid value field %q", domain.ErrValidation, field))
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := svc.GetWebsiteValues(r.Context(), p, field, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.ValueRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/active", noStore(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		visitors, err := svc.GetWebsiteActive(r.Context(), p, websiteID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]int64{"visitors": visitors})
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/daterange", noStore(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		dr, err := svc.GetWebsiteDateRange(r.Context(), p, websiteID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, dr)
	}))

	mux.HandleFunc("GET /api/realtime/{websiteId}", noStore(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, false)
		if err != nil {
			WriteError(w, err)
			return
		}
		data, err := svc.GetWebsiteRealtime(r.Context(), p, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, data)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/export", noStore(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		filename, zipBytes, err := svc.ExportWebsiteZIP(r.Context(), p, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if r.URL.Query().Get("format") == "zip" {
			safeName := sanitizeExportFilename(filename)
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeName))
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipBytes)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]string{
			"zip": base64.StdEncoding.EncodeToString(zipBytes),
		})
	}))

	registerSegmentRoutes(mux, auth, svc)
}

func sanitizeExportFilename(name string) string {
	base := path.Base(strings.TrimSpace(name))
	base = strings.NewReplacer(`"`, "", `\`, "", "\r", "", "\n", "", ";", "").Replace(base)
	if base == "" || base == "." || base == ".." {
		return "export.zip"
	}
	return base
}
