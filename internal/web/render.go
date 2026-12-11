// Package web implements Fathom's Phase 1 server-rendered Astral Observatory UI.
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/i18n"
	"github.com/crueber/fathom/internal/store"
)

//go:embed static/* templates/*.html
var assetsFS embed.FS

var (
	staticSubFS       = mustStaticSubFS()
	staticAssetHashes = mustStaticAssetHashes(staticSubFS)
	pageTemplates     = mustParsePageTemplates()
)

func mustStaticSubFS() fs.FS {
	sub, err := fs.Sub(assetsFS, "static")
	if err != nil {
		panic(fmt.Sprintf("web: open embedded static fs: %v", err))
	}
	return sub
}

func mustStaticAssetHashes(sub fs.FS) map[string]string {
	hashes := make(map[string]string)
	if err := fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, readErr := fs.ReadFile(sub, p)
		if readErr != nil {
			return readErr
		}
		sum := sha256.Sum256(data)
		hashes[p] = hex.EncodeToString(sum[:])[:12]
		return nil
	}); err != nil {
		panic(fmt.Sprintf("web: hash embedded static assets: %v", err))
	}
	return hashes
}

func mustParsePageTemplates() map[string]*template.Template {
	funcs := template.FuncMap{
		"t": i18n.T,
		"fmtTime": func(ts time.Time) template.HTML {
			if ts.IsZero() {
				return ""
			}
			u := ts.UTC()
			return template.HTML(fmt.Sprintf(`<time datetime="%s" data-tz-fmt="datetime">%s</time>`, u.Format(time.RFC3339), u.Format("2006-01-02 15:04 UTC")))
		},
		"fmtTimePtr": func(ts *time.Time) template.HTML {
			if ts == nil || ts.IsZero() {
				return ""
			}
			u := ts.UTC()
			return template.HTML(fmt.Sprintf(`<time datetime="%s" data-tz-fmt="datetime">%s</time>`, u.Format(time.RFC3339), u.Format("2006-01-02 15:04 UTC")))
		},
		"fmtTimeSec": func(ts time.Time) template.HTML {
			if ts.IsZero() {
				return ""
			}
			u := ts.UTC()
			return template.HTML(fmt.Sprintf(`<time datetime="%s" data-tz-fmt="datetime-sec">%s</time>`, u.Format(time.RFC3339), u.Format("2006-01-02 15:04:05 UTC")))
		},
		"hasEnv": func(fromEnv []string, key string) bool {
			return slices.Contains(fromEnv, key)
		},
		"fmtInt":   formatInt64,
		"int64":    func(n int) int64 { return int64(n) },
		"fmtFloat": formatFloat,
		"matrixMax": func(m [7][24]int64) int64 {
			var maxV int64
			for d := 0; d < 7; d++ {
				for h := 0; h < 24; h++ {
					if m[d][h] > maxV {
						maxV = m[d][h]
					}
				}
			}
			return maxV
		},
		"fmtPct": func(num, den int64) string {
			if den <= 0 {
				return "0.0%"
			}
			return fmt.Sprintf("%.1f%%", (float64(num)/float64(den))*100.0)
		},
		"fmtPctVal": func(v float64) string {
			return fmt.Sprintf("%.1f%%", v)
		},
		"fmtRatioPct": func(v float64) string {
			return fmt.Sprintf("%.1f%%", v*100.0)
		},
		"fmtRatioPtrPct": func(v *float64) string {
			if v == nil {
				return "-"
			}
			return fmt.Sprintf("%.1f%%", (*v)*100.0)
		},
		"fmtDuration": formatDurationSec,
		"fmtDurationPtr": func(sec *int64) string {
			if sec == nil {
				return "-"
			}
			return formatDurationSec(*sec)
		},
		"fmtCurrency": formatCurrencyAmount,
		"fmtVital":    formatVitalMetric,
		"retentionTierClass": func(pct float64) string {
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
		},
		"fmtDelta": formatDeltaInt64,
		"fmtDeltaVal": func(v float64) string {
			if v > 0 {
				return fmt.Sprintf("+%.1f%%", v)
			}
			return fmt.Sprintf("%.1f%%", v)
		},
		"joinURL": joinURLPath,
		"pctBar": func(val, maxVal int64) string {
			if maxVal <= 0 || val <= 0 {
				return "0"
			}
			pct := (float64(val) / float64(maxVal)) * 100.0
			if pct > 100 {
				pct = 100
			}
			return fmt.Sprintf("%.1f", pct)
		},
		"add": func(a, b int) int { return a + b },
		"sub": func(a, b int) int { return a - b },
		"safeJSON": func(s string) template.JS {
			// Escape '<' to prevent closing </script> tags inside JSON data blocks.
			safe := strings.ReplaceAll(s, "<", `\u003c`)
			safe = strings.ReplaceAll(safe, ">", `\u003e`)
			safe = strings.ReplaceAll(safe, "&", `\u0026`)
			return template.JS(safe)
		},
		"assetHash": func(name string) string {
			return staticAssetHashes[name]
		},
	}

	base, err := template.New("base").Funcs(funcs).ParseFS(assetsFS, "templates/base.html")
	if err != nil {
		panic(fmt.Sprintf("web: parse base template: %v", err))
	}

	pages := []string{
		"login",
		"dashboard",
		"websites",
		"website_detail",
		"website_realtime",
		"website_events",
		"website_sessions",
		"website_session_detail",
		"website_reports",
		"website_replays",
		"website_replay_detail",
		"website_heatmaps",
		"website_errors",
		"website_error_detail",
		"website_segments",
		"website_annotations",
		"website_shares",
		"website_settings",
		"links",
		"link_detail",
		"pixels",
		"pixel_detail",
		"boards",
		"board_detail",
		"share_public",
		"teams",
		"team_detail",
		"profile",
		"api_keys",
		"admin_sso",
		"admin_users",
		"admin_teams",
		"error",
	}

	parsed := make(map[string]*template.Template, len(pages))
	for _, name := range pages {
		clone, err := base.Clone()
		if err != nil {
			panic(fmt.Sprintf("web: clone base template for %s: %v", name, err))
		}
		if _, err := clone.ParseFS(assetsFS, "templates/"+name+".html"); err != nil {
			panic(fmt.Sprintf("web: parse template %s: %v", name, err))
		}
		parsed[name] = clone
	}
	return parsed
}

func renderPage(w http.ResponseWriter, status int, page string, data any) {
	tmpl, ok := pageTemplates[page]
	if !ok {
		http.Error(w, "template not found", http.StatusInternalServerError)
		return
	}

	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "base", data); err != nil {
		http.Error(w, "internal rendering error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func formatInt64(n int64) string {
	neg := n < 0
	var digits string
	if neg {
		// Avoid overflow for math.MinInt64
		digits = strconv.FormatUint(uint64(-(n+1))+1, 10)
	} else {
		digits = strconv.FormatInt(n, 10)
	}
	if len(digits) <= 3 {
		if neg {
			return "-" + digits
		}
		return digits
	}
	var b strings.Builder
	b.Grow(len(digits) + len(digits)/3 + 1)
	if neg {
		b.WriteByte('-')
	}
	rem := len(digits) % 3
	if rem > 0 {
		b.WriteString(digits[:rem])
		if len(digits) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(digits); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(digits[i : i+3])
	}
	return b.String()
}

func formatDurationSec(totalSec int64) string {
	if totalSec <= 0 {
		return "0s"
	}
	mins := totalSec / 60
	secs := totalSec % 60
	if mins >= 60 {
		hrs := mins / 60
		mins = mins % 60
		return fmt.Sprintf("%dh %dm", hrs, mins)
	}
	if mins > 0 {
		return fmt.Sprintf("%dm %ds", mins, secs)
	}
	return fmt.Sprintf("%ds", secs)
}

func formatDeltaInt64(curr, prev int64) string {
	if prev <= 0 {
		if curr > 0 {
			return "+100.0%"
		}
		return "0.0%"
	}
	pct := (float64(curr-prev) / float64(prev)) * 100.0
	if math.Abs(pct) < 0.05 {
		return "0.0%"
	}
	if pct > 0 {
		return fmt.Sprintf("+%.1f%%", pct)
	}
	return fmt.Sprintf("%.1f%%", pct)
}

func joinURLPath(base string, parts ...string) string {
	joined, err := url.JoinPath(base, parts...)
	if err != nil {
		return base
	}
	return joined
}

func formatFloat(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) < 0.005 {
		return "0"
	}
	neg := v < 0
	absVal := math.Abs(v)
	rounded := fmt.Sprintf("%.2f", absVal)
	intPartStr, fracPartStr, hasFrac := strings.Cut(rounded, ".")
	intVal, err := strconv.ParseInt(intPartStr, 10, 64)
	if err == nil {
		intPartStr = formatInt64(intVal)
	}
	if hasFrac {
		fracPartStr = strings.TrimRight(fracPartStr, "0")
	}
	var out string
	if fracPartStr != "" {
		out = intPartStr + "." + fracPartStr
	} else {
		out = intPartStr
	}
	if neg {
		return "-" + out
	}
	return out
}

func formatDataTypeLabel(dt int16) string {
	switch dt {
	case store.DataTypeString:
		return "string"
	case store.DataTypeNumber:
		return "number"
	case store.DataTypeBoolean:
		return "boolean"
	case store.DataTypeDate:
		return "date"
	case store.DataTypeArray:
		return "array"
	default:
		return "unknown"
	}
}

func formatCurrencyAmount(currency string, val float64) string {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "USD"
	}
	if math.IsNaN(val) || math.IsInf(val, 0) {
		val = 0
	}
	neg := val < 0
	absVal := math.Abs(val)
	rounded := fmt.Sprintf("%.2f", absVal)
	intPartStr, fracPartStr, _ := strings.Cut(rounded, ".")
	if intVal, err := strconv.ParseInt(intPartStr, 10, 64); err == nil {
		intPartStr = formatInt64(intVal)
	}
	formatted := intPartStr + "." + fracPartStr
	if cur == "USD" {
		if neg {
			return "-$" + formatted
		}
		return "$" + formatted
	}
	if neg {
		formatted = "-" + formatted
	}
	return cur + " " + formatted
}

func formatVitalMetric(metric string, val float64) string {
	if math.IsNaN(val) || math.IsInf(val, 0) {
		val = 0
	}
	if strings.EqualFold(strings.TrimSpace(metric), "cls") {
		return fmt.Sprintf("%.2f", val)
	}
	return formatInt64(int64(math.Round(val))) + " ms"
}
