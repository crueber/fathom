// Package tracker serves Fathom's zero-dependency browser tracker script.
package tracker

import (
	_ "embed"
	"fmt"
	"net/http"
	"strings"

	"github.com/crueber/fathom/internal/config"
)

const (
	defaultEndpoint = "/api/send"
	placeholder     = "__COLLECT_API_ENDPOINT__"
	cacheControl    = "public, max-age=86400, must-revalidate"
)

//go:embed script.js
var rawScript string

//go:embed recorder.js
var recorderTemplate string

// Register mounts /script.js, any configured TrackerScriptNames aliases, and /recorder.js on mux.
func Register(mux *http.ServeMux, cfg config.Config) {
	escapedEndpoint := escapeJSString(normalizeEndpoint(cfg.CollectAPIEndpoint))
	scriptBody := []byte(strings.ReplaceAll(rawScript, placeholder, escapedEndpoint))
	recorderBody := []byte(strings.ReplaceAll(recorderTemplate, placeholder, escapedEndpoint))

	routes := collectRoutes(cfg.TrackerScriptNames)
	for _, route := range routes {
		if route == "/recorder.js" {
			continue
		}
		mountScriptRoute(mux, route, scriptBody, "GET, HEAD, OPTIONS", "")
	}

	mountScriptRoute(mux, "/recorder.js", recorderBody, "GET, OPTIONS", "Content-Type")
}

func mountScriptRoute(mux *http.ServeMux, route string, body []byte, allowMethods, allowHeaders string) {
	mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", cacheControl)
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
	})

	mux.HandleFunc("OPTIONS "+route, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", allowMethods)
		if allowHeaders != "" {
			w.Header().Set("Access-Control-Allow-Headers", allowHeaders)
		}
		w.Header().Set("Access-Control-Max-Age", "86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusNoContent)
	})
}

func normalizeEndpoint(raw string) string {
	ep := strings.TrimSpace(raw)
	if ep == "" {
		return defaultEndpoint
	}
	if !strings.HasPrefix(ep, "/") && !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
		ep = "/" + ep
	}
	return ep
}

func collectRoutes(names []string) []string {
	routes := make([]string, 0, 1+len(names))
	seen := make(map[string]struct{}, 1+len(names))

	add := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		routes = append(routes, p)
	}

	add("/script.js")
	for _, name := range names {
		add(name)
	}
	return routes
}

func escapeJSString(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			b.WriteString(`\'`)
		case '"':
			b.WriteString(`\"`)
		case '`':
			b.WriteString("\\`")
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '<':
			b.WriteString(`\x3c`)
		case '>':
			b.WriteString(`\x3e`)
		case '&':
			b.WriteString(`\x26`)
		case '\u2028':
			b.WriteString(`\u2028`)
		case '\u2029':
			b.WriteString(`\u2029`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}
