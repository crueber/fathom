package web

import (
	"fmt"
	"html/template"
	"math"
	"strings"

	"github.com/crueber/fathom/internal/i18n"
)

// countryLabel resolves a display name for an ISO-3166 alpha-2 country code.
func countryLabel(locale, code string) string {
	norm := strings.ToUpper(strings.TrimSpace(code))
	if norm == "" {
		return ""
	}
	loc := i18n.Normalize(locale)
	if names, ok := localizedCountryNames[loc]; ok {
		if label, found := names[norm]; found {
			return label
		}
	}
	if label, found := localizedCountryNames[i18n.DefaultLocale][norm]; found {
		return label
	}
	return norm
}

// choroplethFill returns the 4-tier Astral Observatory choropleth fill color for val against maxVal.
func choroplethFill(val, maxVal int64) string {
	if val <= 0 || maxVal <= 0 {
		return "var(--map-land)"
	}
	ratio := math.Pow(float64(val)/float64(maxVal), 0.55)
	switch {
	case ratio < 0.25:
		return "var(--map-tier-1)"
	case ratio < 0.52:
		return "var(--map-tier-2)"
	case ratio < 0.78:
		return "var(--map-tier-3)"
	default:
		return "var(--map-tier-4)"
	}
}

// BuildWorldMapSVG renders the Astral Observatory Robinson-projected SVG choropleth world map.
func BuildWorldMapSVG(locale string, countryCounts map[string]int64, activeCountry string) template.HTML {
	var total int64
	var maxCount int64
	normalized := make(map[string]int64, len(countryCounts))
	for code, count := range countryCounts {
		c := strings.ToUpper(strings.TrimSpace(code))
		if c == "" || count <= 0 {
			continue
		}
		normalized[c] += count
		total += count
		if normalized[c] > maxCount {
			maxCount = normalized[c]
		}
	}
	if maxCount == 0 {
		maxCount = 1
	}

	activeNorm := strings.ToUpper(strings.TrimSpace(activeCountry))
	var b strings.Builder
	b.Grow(128 * 1024)

	b.WriteString(`<svg class="chart-svg world-map-svg" viewBox="0 0 960 460" role="img" aria-label="`)
	b.WriteString(template.HTMLEscapeString(i18n.T(locale, "analytics.map.title")))
	b.WriteString(`">`)

	// Robinson graticule & subtle Astral Observatory celestial reticle
	b.WriteString(`<g stroke="var(--map-grid)" stroke-width="0.7" fill="none">`)
	b.WriteString(`<path d="`)
	b.WriteString(worldMapGraticuleFrame)
	b.WriteString(`"/>`)
	for _, d := range worldMapGraticulePaths {
		b.WriteString(`<path d="`)
		b.WriteString(d)
		b.WriteString(`"/>`)
	}
	b.WriteString(`<circle cx="480" cy="230" r="196" stroke-dasharray="4 6" opacity="0.7"/>`)
	b.WriteString(`</g>`)

	// Non-interactive uncoded territories (e.g., Somaliland)
	for _, d := range worldMapBackgroundPaths {
		b.WriteString(`<path d="`)
		b.WriteString(d)
		b.WriteString(`" fill="var(--map-land)" stroke="var(--map-land-stroke)" stroke-width="0.6"/>`)
	}

	// Interactive Natural Earth country paths
	b.WriteString(`<g class="world-map-countries" fill-rule="evenodd">`)
	for _, c := range worldMapCountries {
		count := normalized[c.Code]
		share := 0.0
		if total > 0 {
			share = (float64(count) / float64(total)) * 100.0
		}
		name := countryLabel(locale, c.Code)
		cls := "map-country"
		if activeNorm != "" && activeNorm == c.Code {
			cls += " active"
		}
		cntStr := formatInt64(count)
		escCode := template.HTMLEscapeString(c.Code)
		escName := template.HTMLEscapeString(name)
		escAria := template.HTMLEscapeString(fmt.Sprintf("%s (%s): %s", name, c.Code, cntStr))

		b.WriteString(`<path class="`)
		b.WriteString(cls)
		b.WriteString(`" data-country="`)
		b.WriteString(escCode)
		b.WriteString(`" data-country-name="`)
		b.WriteString(escName)
		b.WriteString(`" data-count="`)
		b.WriteString(cntStr)
		b.WriteString(`" data-share="`)
		b.WriteString(fmt.Sprintf("%.1f%%", share))
		b.WriteString(`" d="`)
		b.WriteString(c.Path)
		b.WriteString(`" fill="`)
		b.WriteString(choroplethFill(count, maxCount))
		b.WriteString(`" stroke="var(--map-land-stroke)" tabindex="0" role="button" aria-label="`)
		b.WriteString(escAria)
		b.WriteString(`"><title>`)
		b.WriteString(escAria)
		b.WriteString(`</title></path>`)
	}
	b.WriteString(`</g></svg>`)

	return template.HTML(b.String())
}
