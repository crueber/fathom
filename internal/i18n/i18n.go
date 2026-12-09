// Package i18n provides server-side localization catalogs, locale negotiation,
// and text direction helpers for Fathom's v1 supported locales.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"
)

// DefaultLocale is the fallback canonical locale used across Fathom.
const DefaultLocale = "en-US"

// SupportedLocales lists every locale shipped in Fathom v1.
var SupportedLocales = []string{"en-US", "ja-JP", "he-IL"}

//go:embed locales/*.json
var localeFS embed.FS

var catalogs = mustLoadCatalogs()

func mustLoadCatalogs() map[string]map[string]string {
	loaded := make(map[string]map[string]string, len(SupportedLocales))
	for _, loc := range SupportedLocales {
		path := fmt.Sprintf("locales/%s.json", loc)
		data, err := localeFS.ReadFile(path)
		if err != nil {
			panic(fmt.Sprintf("i18n: read embedded catalog %s: %v", path, err))
		}
		var entries map[string]string
		if err := json.Unmarshal(data, &entries); err != nil {
			panic(fmt.Sprintf("i18n: parse embedded catalog %s: %v", path, err))
		}
		loaded[loc] = entries
	}
	return loaded
}

// Normalize maps a locale string (such as "en", "ja-JP", "he", or "iw") to one
// of the canonical SupportedLocales tags, falling back to "en-US".
func Normalize(loc string) string {
	if canonical, ok := matchLocale(loc); ok {
		return canonical
	}
	return DefaultLocale
}

// ResolveLocale selects the canonical locale using the precedence:
// query > cookie > userPref > acceptLang > defaultLoc (fallback "en-US").
func ResolveLocale(query, cookie, userPref, acceptLang, defaultLoc string) string {
	for _, candidate := range []string{query, cookie, userPref} {
		if canonical, ok := matchLocale(candidate); ok {
			return canonical
		}
	}
	if canonical, ok := matchAcceptLanguage(acceptLang); ok {
		return canonical
	}
	return Normalize(defaultLoc)
}

// Dir returns the HTML text direction ("rtl" for he-IL, "ltr" otherwise).
func Dir(locale string) string {
	if Normalize(locale) == "he-IL" {
		return "rtl"
	}
	return "ltr"
}

// T translates key for locale, falling back to "en-US" and finally to key.
func T(locale, key string) string {
	canonical := Normalize(locale)
	if cat, ok := catalogs[canonical]; ok {
		if val := cat[key]; val != "" {
			return val
		}
	}
	if canonical != DefaultLocale {
		if val := catalogs[DefaultLocale][key]; val != "" {
			return val
		}
	}
	return key
}

// Catalog returns a fresh merged copy of the translation catalog for locale
// (overlaid on top of "en-US" so missing keys always fall back cleanly).
func Catalog(locale string) map[string]string {
	merged := maps.Clone(catalogs[DefaultLocale])
	if merged == nil {
		merged = make(map[string]string)
	}
	canonical := Normalize(locale)
	if canonical != DefaultLocale {
		if cat, ok := catalogs[canonical]; ok {
			maps.Copy(merged, cat)
		}
	}
	return merged
}

func matchLocale(raw string) (string, bool) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", false
	}
	cleaned = strings.ReplaceAll(cleaned, "_", "-")
	primary, _, _ := strings.Cut(strings.ToLower(cleaned), "-")
	switch primary {
	case "en":
		return "en-US", true
	case "ja":
		return "ja-JP", true
	case "he", "iw":
		return "he-IL", true
	default:
		return "", false
	}
}

type acceptEntry struct {
	tag string
	q   float64
	idx int
}

func matchAcceptLanguage(header string) (string, bool) {
	header = strings.TrimSpace(header)
	if header == "" {
		return "", false
	}

	parts := strings.Split(header, ",")
	entries := make([]acceptEntry, 0, len(parts))
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		segments := strings.Split(part, ";")
		tag := strings.TrimSpace(segments[0])
		if tag == "" {
			continue
		}
		q := 1.0
		valid := true
		for _, param := range segments[1:] {
			param = strings.TrimSpace(param)
			if len(param) >= 2 && (param[0] == 'q' || param[0] == 'Q') && strings.HasPrefix(strings.TrimSpace(param[1:]), "=") {
				_, rawQ, _ := strings.Cut(param, "=")
				parsed, err := strconv.ParseFloat(strings.TrimSpace(rawQ), 64)
				if err != nil || parsed < 0 || parsed > 1 {
					valid = false
					break
				}
				q = parsed
			}
		}
		if !valid || q == 0 {
			continue
		}
		entries = append(entries, acceptEntry{tag: tag, q: q, idx: i})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].q != entries[j].q {
			return entries[i].q > entries[j].q
		}
		return entries[i].idx < entries[j].idx
	})

	for _, e := range entries {
		if canonical, ok := matchLocale(e.tag); ok {
			return canonical, true
		}
	}
	return "", false
}
