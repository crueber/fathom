package web_test

import (
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/web"
)

func TestWorldMapNaturalEarthCountriesAndSVGStructure(t *testing.T) {
	svg := string(web.BuildWorldMapSVG("en-US", map[string]int64{"US": 2}, "US"))

	if strings.Contains(svg, "ZgotmplZ") {
		t.Fatalf("WorldMapSVG contains ZgotmplZ")
	}
	if !strings.Contains(svg, `<svg class="chart-svg world-map-svg" viewBox="0 0 960 460"`) {
		t.Fatalf("WorldMapSVG missing expected Robinson viewBox and class")
	}
	if strings.Contains(svg, `cx="537"`) || strings.Contains(svg, `cx="464"`) {
		t.Fatalf("WorldMapSVG still contains bogus floating highlight circles")
	}
	if strings.Contains(svg, `data-country="AQ"`) {
		t.Fatalf("WorldMapSVG should omit Antarctica (AQ)")
	}

	// Verify major habitable countries exist as interactive map-country paths.
	required := []string{
		"US", "CA", "GB", "DE", "JP", "IL", "AU", "BR", "FR", "IN", "CN", "MX",
		"KR", "ZA", "NG", "EG", "SA", "AR", "ID", "SE", "NO", "PL", "UA", "TR",
		"NZ", "XK", "SS",
	}
	for _, code := range required {
		needle := `data-country="` + code + `"`
		if !strings.Contains(svg, needle) {
			t.Fatalf("WorldMapSVG missing country %s", code)
		}
	}

	pathCount := strings.Count(svg, `class="map-country`)
	if pathCount < 170 {
		t.Fatalf("expected at least 170 countries, got %d", pathCount)
	}

	// Compactness sanity check (~60-130 KB).
	if len(svg) < 50*1024 || len(svg) > 150*1024 {
		t.Fatalf("unexpected WorldMapSVG byte length: %d", len(svg))
	}
}

func TestWorldMapChoroplethCountsAndActiveState(t *testing.T) {
	svg := string(web.BuildWorldMapSVG("en-US", map[string]int64{
		"us": 2,
	}, "us"))

	usPrefix := `<path class="map-country active" data-country="US" data-country-name="United States" data-count="2" data-share="100.0%"`
	if !strings.Contains(svg, usPrefix) {
		t.Fatalf("expected active US path prefix %q", usPrefix)
	}

	usStart := strings.Index(svg, `data-country="US"`)
	if usStart < 0 {
		t.Fatalf("missing US path")
	}
	usEnd := strings.Index(svg[usStart:], `</path>`)
	usSlice := svg[usStart : usStart+usEnd]
	if strings.Contains(usSlice, `fill="var(--map-land)"`) {
		t.Fatalf("active US path must not use --map-land fill: %s", usSlice)
	}
	if !strings.Contains(usSlice, `fill="var(--map-tier-4)"`) {
		t.Fatalf("max-count US path should use --map-tier-4 fill")
	}
	if !strings.Contains(usSlice, `<title>United States (US): 2</title>`) {
		t.Fatalf("US path missing native <title> tooltip")
	}

	// Unvisited countries stay --map-land with data-count="0".
	deStart := strings.Index(svg, `data-country="DE"`)
	if deStart < 0 {
		t.Fatalf("missing DE path")
	}
	deEnd := strings.Index(svg[deStart:], `</path>`)
	deSlice := svg[deStart : deStart+deEnd]
	if !strings.Contains(deSlice, `data-count="0"`) || !strings.Contains(deSlice, `fill="var(--map-land)"`) {
		t.Fatalf("expected unvisited DE path to have data-count=0 and --map-land fill, got: %s", deSlice)
	}
}

func TestWorldMapLocalizedCountryNames(t *testing.T) {
	cases := []struct {
		locale string
		checks []string
	}{
		{
			locale: "en-US",
			checks: []string{
				`data-country="US" data-country-name="United States"`,
				`data-country="JP" data-country-name="Japan"`,
				`data-country="IL" data-country-name="Israel"`,
				`data-country="MX" data-country-name="Mexico"`,
			},
		},
		{
			locale: "ja-JP",
			checks: []string{
				`data-country="US" data-country-name="アメリカ合衆国"`,
				`data-country="JP" data-country-name="日本"`,
				`data-country="IL" data-country-name="イスラエル"`,
				`data-country="BR" data-country-name="ブラジル"`,
			},
		},
		{
			locale: "he-IL",
			checks: []string{
				`data-country="US" data-country-name="ארצות הברית"`,
				`data-country="JP" data-country-name="יפן"`,
				`data-country="IL" data-country-name="ישראל"`,
				`data-country="FR" data-country-name="צרפת"`,
			},
		},
	}

	for _, tc := range cases {
		svg := string(web.BuildWorldMapSVG(tc.locale, map[string]int64{"US": 5, "JP": 3, "IL": 1}, ""))
		if strings.Contains(svg, "ZgotmplZ") {
			t.Fatalf("locale %s produced ZgotmplZ", tc.locale)
		}
		for _, want := range tc.checks {
			if !strings.Contains(svg, want) {
				t.Fatalf("locale %s missing localized attribute %s", tc.locale, want)
			}
		}
	}
}

func TestWorldMapRenderSpeedSanity(t *testing.T) {
	counts := map[string]int64{"US": 100, "DE": 40, "JP": 25, "BR": 10, "IL": 5}
	start := time.Now()
	for range 20 {
		svg := web.BuildWorldMapSVG("en-US", counts, "US")
		if len(svg) == 0 {
			t.Fatal("empty SVG")
		}
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("20 renders took %v, expected < 1s", elapsed)
	}
}

func BenchmarkBuildWorldMapSVG(b *testing.B) {
	counts := map[string]int64{"US": 100, "DE": 40, "JP": 25, "BR": 10, "IL": 5}
	for b.Loop() {
		_ = web.BuildWorldMapSVG("en-US", counts, "US")
	}
}
