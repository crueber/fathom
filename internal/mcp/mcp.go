// Package mcp implements Fathom's Streamable HTTP (2025-03-26) MCP server endpoint
// exposing 23 read-only analytics tools authorized exclusively via Bearer API keys.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/ratelimit"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

const (
	// ProtocolVersion is the supported MCP Streamable HTTP specification version.
	ProtocolVersion      = "2025-03-26"
	maxMCPBodyBytes      = 1 << 20
	defaultPage          = 1
	defaultPageSize      = 20
	maxMCPPageSize       = 100
	defaultLimit         = 500
	maxMCPLimit          = 5000
	defaultMCPMaxResults = 10000
	defaultJourSteps     = 5
	mcpRatePerSec        = 2
	mcpRateBurst         = 120
)

type rpcID struct {
	Present bool
	Raw     json.RawMessage
}

func (id *rpcID) UnmarshalJSON(data []byte) error {
	id.Present = true
	id.Raw = append(id.Raw[:0], data...)
	return nil
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      rpcID           `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// ToolDefinition describes an MCP tool and its JSON Schema inputSchema.
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type toolTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolCallResult struct {
	Content []toolTextContent `json:"content"`
	IsError bool              `json:"isError"`
}

type toolHandler func(ctx context.Context, p domain.Principal, svc *service.Service, args json.RawMessage) (any, error)

type registeredTool struct {
	def     ToolDefinition
	handler toolHandler
}

// Register mounts Streamable HTTP /mcp routes (GET, POST, DELETE, OPTIONS) on mux.
// When cfg.MCPEnabled is false, all /mcp requests respond 404 Not Found.
func Register(mux *http.ServeMux, svc *service.Service, cfg config.Config, version string) {
	if version == "" {
		version = "dev"
	}

	disabledHandler := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	}

	if !cfg.MCPEnabled {
		mux.HandleFunc("OPTIONS /mcp", disabledHandler)
		mux.HandleFunc("GET /mcp", disabledHandler)
		mux.HandleFunc("POST /mcp", disabledHandler)
		mux.HandleFunc("DELETE /mcp", disabledHandler)
		return
	}

	toolTimeout := time.Duration(cfg.DBStatementTimeoutMS) * time.Millisecond
	if toolTimeout <= 0 {
		toolTimeout = 15 * time.Second
	}

	tools := buildToolRegistry()
	toolDefs := make([]ToolDefinition, len(tools))
	toolByName := make(map[string]toolHandler, len(tools))
	for i, t := range tools {
		toolDefs[i] = t.def
		rawHandler := t.handler
		toolByName[t.def.Name] = func(ctx context.Context, p domain.Principal, svc *service.Service, args json.RawMessage) (any, error) {
			targetDeadline := time.Now().Add(toolTimeout)
			if existing, ok := ctx.Deadline(); !ok || existing.After(targetDeadline) {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, toolTimeout)
				defer cancel()
			}
			return rawHandler(ctx, p, svc, args)
		}
	}

	allowedOrigin := parseAllowedOrigin(cfg.BaseURL)
	limiter := ratelimit.NewIPLimiter(mcpRatePerSec, mcpRateBurst)

	mux.HandleFunc("OPTIONS /mcp", func(w http.ResponseWriter, r *http.Request) {
		setMCPCORSHeaders(w, r, allowedOrigin)
		w.Header().Set("Allow", "POST, DELETE, OPTIONS")
		w.WriteHeader(http.StatusNoContent)
	})

	requireBearer := func(fn func(http.ResponseWriter, *http.Request, domain.Principal)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			setMCPCORSHeaders(w, r, allowedOrigin)
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")

			p, ok := authenticateBearerAPIKey(r, svc)
			if !ok {
				w.Header().Set("WWW-Authenticate", `Bearer realm="Fathom MCP"`)
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
				return
			}

			rlKey := "ip:" + ratelimit.ClientIP(r)
			if p.APIKeyID != uuid.Nil {
				rlKey = "key:" + p.APIKeyID.String()
			}
			if allowed, retryAfter := limiter.Allow(rlKey); !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
				return
			}

			fn(w, r, p)
		}
	}

	mux.HandleFunc("GET /mcp", requireBearer(func(w http.ResponseWriter, r *http.Request, _ domain.Principal) {
		w.Header().Set("Allow", "POST, DELETE, OPTIONS")
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}))

	mux.HandleFunc("DELETE /mcp", requireBearer(func(w http.ResponseWriter, r *http.Request, _ domain.Principal) {
		w.WriteHeader(http.StatusNoContent)
	}))

	mux.HandleFunc("POST /mcp", requireBearer(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		r.Body = http.MaxBytesReader(w, r.Body, maxMCPBodyBytes)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeRPCError(w, http.StatusRequestEntityTooLarge, nil, -32600, "request body too large")
				return
			}
			writeRPCError(w, http.StatusBadRequest, nil, -32700, "unable to read request body")
			return
		}

		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			writeRPCError(w, http.StatusBadRequest, nil, -32700, "parse error")
			return
		}

		if trimmed[0] == '[' {
			var batch []json.RawMessage
			if err := json.Unmarshal(trimmed, &batch); err != nil {
				writeRPCError(w, http.StatusBadRequest, nil, -32700, "parse error")
				return
			}
			if len(batch) == 0 {
				writeRPCError(w, http.StatusBadRequest, nil, -32600, "invalid request")
				return
			}

			responses := make([]rpcResponse, 0, len(batch))
			var sessionID string
			for _, elem := range batch {
				resp, sid := dispatchRPCRequest(r.Context(), p, svc, version, toolDefs, toolByName, elem)
				if sid != "" && sessionID == "" {
					sessionID = sid
				}
				if resp != nil {
					responses = append(responses, *resp)
				}
			}
			if sessionID != "" {
				w.Header().Set("Mcp-Session-Id", sessionID)
			}
			if len(responses) == 0 {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			writeJSON(w, http.StatusOK, responses)
			return
		}

		var probe any
		if err := json.Unmarshal(trimmed, &probe); err != nil {
			writeRPCError(w, http.StatusBadRequest, nil, -32700, "parse error")
			return
		}

		resp, sid := dispatchRPCRequest(r.Context(), p, svc, version, toolDefs, toolByName, trimmed)
		if sid != "" {
			w.Header().Set("Mcp-Session-Id", sid)
		}
		if resp == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		status := http.StatusOK
		if resp.Error != nil && resp.Error.Code == -32600 {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, resp)
	}))
}

func dispatchRPCRequest(
	ctx context.Context,
	p domain.Principal,
	svc *service.Service,
	version string,
	toolDefs []ToolDefinition,
	toolByName map[string]toolHandler,
	rawElem []byte,
) (*rpcResponse, string) {
	var req rpcRequest
	if err := json.Unmarshal(rawElem, &req); err != nil {
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: -32600, Message: "invalid request"},
		}, ""
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      normalizeRPCID(req.ID),
			Error:   &rpcError{Code: -32600, Message: "invalid request"},
		}, ""
	}

	if !req.ID.Present {
		return nil, ""
	}
	idRaw := normalizeRPCID(req.ID)

	switch req.Method {
	case "initialize":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      idRaw,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]string{
					"name":    "fathom-mcp",
					"version": version,
				},
			},
		}, uuid.NewString()

	case "ping":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      idRaw,
			Result:  map[string]any{},
		}, ""

	case "tools/list":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      idRaw,
			Result: map[string]any{
				"tools": toolDefs,
			},
		}, ""

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      idRaw,
				Error:   &rpcError{Code: -32602, Message: "invalid params"},
			}, ""
		}
		fn, ok := toolByName[params.Name]
		if !ok {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      idRaw,
				Error:   &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool %q", params.Name)},
			}, ""
		}

		out, callErr := fn(ctx, p, svc, params.Arguments)
		if callErr != nil {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      idRaw,
				Result: toolCallResult{
					Content: []toolTextContent{{
						Type: "text",
						Text: sanitizeToolError(callErr),
					}},
					IsError: true,
				},
			}, ""
		}

		payload, err := json.Marshal(out)
		if err != nil {
			slog.Error("mcp marshal tool output failed", "tool", params.Name, "err", err)
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      idRaw,
				Result: toolCallResult{
					Content: []toolTextContent{{
						Type: "text",
						Text: "internal server error",
					}},
					IsError: true,
				},
			}, ""
		}

		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      idRaw,
			Result: toolCallResult{
				Content: []toolTextContent{{
					Type: "text",
					Text: string(payload),
				}},
				IsError: false,
			},
		}, ""

	default:
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      idRaw,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}, ""
	}
}

func normalizeRPCID(id rpcID) json.RawMessage {
	if !id.Present || len(bytes.TrimSpace(id.Raw)) == 0 {
		return json.RawMessage("null")
	}
	return id.Raw
}

func authenticateBearerAPIKey(r *http.Request, svc *service.Service) (domain.Principal, bool) {
	if svc == nil {
		return domain.Principal{}, false
	}
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) < 7 || !strings.EqualFold(authz[:7], "Bearer ") {
		return domain.Principal{}, false
	}
	rawKey := strings.TrimSpace(authz[7:])
	if rawKey == "" {
		return domain.Principal{}, false
	}
	p, err := svc.AuthenticateAPIKey(r.Context(), rawKey)
	if err != nil {
		return domain.Principal{}, false
	}
	return p, true
}

func parseAllowedOrigin(baseURL string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func isAllowedMCPOrigin(origin string, r *http.Request, allowedOrigin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	normalized := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	if allowedOrigin != "" && normalized == allowedOrigin {
		return true
	}
	if r != nil && r.Host != "" {
		reqScheme := "http"
		if r.TLS != nil {
			reqScheme = "https"
		}
		if normalized == reqScheme+"://"+strings.ToLower(r.Host) {
			return true
		}
	}
	return false
}

func setMCPCORSHeaders(w http.ResponseWriter, r *http.Request, allowedOrigin string) {
	w.Header().Add("Vary", "Origin")
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" && isAllowedMCPOrigin(origin, r, allowedOrigin) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, Mcp-Session-Id, Mcp-Protocol-Version")
		w.Header().Set("Access-Control-Max-Age", "86400")
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, msg string) {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	writeJSON(w, status, rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &rpcError{
			Code:    code,
			Message: msg,
		},
	})
}

func sanitizeToolError(err error) string {
	switch {
	case errors.Is(err, domain.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return domain.ErrTimeout.Error()
	case errors.Is(err, domain.ErrNotFound),
		errors.Is(err, domain.ErrForbidden),
		errors.Is(err, domain.ErrUnauthorized),
		errors.Is(err, domain.ErrValidation),
		errors.Is(err, domain.ErrConflict),
		errors.Is(err, domain.ErrRateLimited):
		return err.Error()
	default:
		slog.Error("mcp tool execution error", "err", err)
		return "internal server error"
	}
}

// --- Argument Parsing Helpers ---

type commonWindowArgs struct {
	WebsiteID     string `json:"websiteId"`
	StartAt       any    `json:"startAt,omitempty"`
	EndAt         any    `json:"endAt,omitempty"`
	Period        string `json:"period,omitempty"`
	Timezone      string `json:"timezone,omitempty"`
	Unit          string `json:"unit,omitempty"`
	Compare       string `json:"compare,omitempty"`
	ExcludeBounce bool   `json:"excludeBounce,omitempty"`
	Search        string `json:"search,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	Offset        int    `json:"offset,omitempty"`
	Page          int    `json:"page,omitempty"`
	PageSize      int    `json:"pageSize,omitempty"`
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return fmt.Errorf("%w: invalid tool arguments", domain.ErrValidation)
	}
	return nil
}

func parseUUIDArg(raw, field string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, fmt.Errorf("%w: invalid %s", domain.ErrValidation, field)
	}
	return id, nil
}

func parseWindowArgs(startRaw, endRaw any, periodRaw, tzRaw string, requireDefault bool) (startAt, endAt time.Time, tzName string, err error) {
	tzName, loc, tzErr := store.ParseTimezone(strings.TrimSpace(tzRaw))
	if tzErr != nil {
		return time.Time{}, time.Time{}, "", fmt.Errorf("%w: %v", domain.ErrValidation, tzErr)
	}

	now := time.Now().UTC()
	period := strings.TrimSpace(periodRaw)
	if period != "" {
		s, e, ok := store.ParsePeriod(period, now, loc)
		if !ok {
			return time.Time{}, time.Time{}, "", fmt.Errorf("%w: invalid period %q", domain.ErrValidation, period)
		}
		return s, e, tzName, nil
	}

	var hasStart, hasEnd bool
	if startRaw != nil {
		s, parsed, pErr := parseMCPTime(startRaw, loc, false)
		if pErr != nil {
			return time.Time{}, time.Time{}, "", pErr
		}
		if parsed {
			startAt = s
			hasStart = true
		}
	}
	if endRaw != nil {
		e, parsed, pErr := parseMCPTime(endRaw, loc, true)
		if pErr != nil {
			return time.Time{}, time.Time{}, "", pErr
		}
		if parsed {
			endAt = e
			hasEnd = true
		}
	}

	if !hasStart && !hasEnd {
		if requireDefault {
			endAt = now
			startAt = now.Add(-24 * time.Hour)
		}
		return startAt, endAt, tzName, nil
	}
	if !hasStart {
		startAt = endAt.Add(-24 * time.Hour)
	}
	if !hasEnd {
		endAt = now
	}
	if endAt.Before(startAt) {
		return time.Time{}, time.Time{}, "", fmt.Errorf("%w: endAt must be >= startAt", domain.ErrValidation)
	}
	return startAt, endAt, tzName, nil
}

func parseMCPTime(raw any, loc *time.Location, isEnd bool) (time.Time, bool, error) {
	switch v := raw.(type) {
	case nil:
		return time.Time{}, false, nil
	case float64:
		if v == 0 {
			return time.Time{}, false, nil
		}
		return time.UnixMilli(int64(v)).UTC(), true, nil
	case int64:
		if v == 0 {
			return time.Time{}, false, nil
		}
		return time.UnixMilli(v).UTC(), true, nil
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return time.Time{}, false, nil
		}
		if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
			return time.UnixMilli(ms).UTC(), true, nil
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC(), true, nil
			}
		}
		if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
			if isEnd {
				return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 999*int(time.Millisecond), loc).UTC(), true, nil
			}
			return t.UTC(), true, nil
		}
		return time.Time{}, false, fmt.Errorf("%w: invalid timestamp %q", domain.ErrValidation, s)
	default:
		return time.Time{}, false, fmt.Errorf("%w: invalid timestamp type", domain.ErrValidation)
	}
}

func buildAnalyticsFilter(args commonWindowArgs, websiteID uuid.UUID) (store.AnalyticsFilter, error) {
	startAt, endAt, tzName, err := parseWindowArgs(args.StartAt, args.EndAt, args.Period, args.Timezone, true)
	if err != nil {
		return store.AnalyticsFilter{}, err
	}
	limit := args.Limit
	if limit <= 0 {
		limit = defaultLimit
	} else if limit > maxMCPLimit {
		limit = maxMCPLimit
	}
	offset := args.Offset
	if offset < 0 {
		offset = 0
	}
	return store.AnalyticsFilter{
		WebsiteID:     websiteID,
		StartAt:       startAt,
		EndAt:         endAt,
		Timezone:      tzName,
		Unit:          strings.TrimSpace(args.Unit),
		Compare:       strings.TrimSpace(args.Compare),
		ExcludeBounce: args.ExcludeBounce,
		Search:        strings.TrimSpace(args.Search),
		Limit:         limit,
		Offset:        offset,
	}, nil
}

func normalizeMCPPage(page, pageSize int) (int, int) {
	if page <= 0 {
		page = defaultPage
	}
	if pageSize <= 0 {
		pageSize = defaultPageSize
	} else if pageSize > maxMCPPageSize {
		pageSize = maxMCPPageSize
	}
	return page, pageSize
}

func schemaObj(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func windowProps() map[string]any {
	return map[string]any{
		"websiteId": strProp("Target website UUID."),
		"startAt":   strProp("Window start (RFC3339, YYYY-MM-DD, or epoch ms). Defaults to 24h ago."),
		"endAt":     strProp("Window end (RFC3339, YYYY-MM-DD, or epoch ms). Defaults to now."),
		"period":    strProp("Relative period shorthand (e.g. 24h, 7d, 30d, today)."),
		"timezone":  strProp("IANA timezone name (defaults to UTC)."),
	}
}

func mergeProps(maps ...map[string]any) map[string]any {
	out := make(map[string]any)
	for _, m := range maps {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// --- 23 Read-Only MCP Tools ---

func buildToolRegistry() []registeredTool {
	return []registeredTool{
		{
			def: ToolDefinition{
				Name:        "list_websites",
				Description: "List all websites accessible to the authenticated API key user.",
				InputSchema: schemaObj(nil),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, _ json.RawMessage) (any, error) {
				sites, err := svc.ListAccessibleWebsites(ctx, p)
				if err != nil {
					return nil, err
				}
				if sites == nil {
					sites = []domain.AccessibleWebsite{}
				}
				return sites, nil
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_website",
				Description: "Get metadata and access details for a single website.",
				InputSchema: schemaObj(map[string]any{
					"websiteId": strProp("Website UUID."),
				}, "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args commonWindowArgs
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				id, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				return svc.GetWebsite(ctx, p, id)
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_website_stats",
				Description: "Get top-line pageviews, visitors, visits, bounces, and total time with comparison.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"compare":       strProp("Comparison mode: prev or yoy."),
					"excludeBounce": boolProp("Exclude single-pageview bounced visits."),
				}), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args commonWindowArgs
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				id, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args, id)
				if err != nil {
					return nil, err
				}
				return svc.GetWebsiteStats(ctx, p, f)
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_pageviews",
				Description: "Get time-bucketed pageview and session series for a website.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"unit":    strProp("Bucket unit: minute, hour, day, month, or year."),
					"compare": strProp("Comparison mode: prev or yoy."),
				}), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args commonWindowArgs
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				id, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args, id)
				if err != nil {
					return nil, err
				}
				return svc.GetWebsitePageviews(ctx, p, f)
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_metrics",
				Description: "Get ranked breakdown metrics (paths, referrers, browsers, OS, devices, countries, channels, UTMs, etc.).",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"type":   strProp("Metric type: path, fullPath, entry, exit, referrer, domain, title, query, event, tag, hostname, utmSource, utmMedium, utmCampaign, utmContent, utmTerm, browser, os, device, screen, language, country, city, region, distinctId, or channel."),
					"search": strProp("Optional search filter."),
					"limit":  intProp("Maximum rows to return (default 500)."),
					"offset": intProp("Pagination offset."),
				}), "websiteId", "type"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args struct {
					commonWindowArgs
					Type string `json:"type"`
				}
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				id, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args.commonWindowArgs, id)
				if err != nil {
					return nil, err
				}
				rows, err := svc.GetWebsiteMetrics(ctx, p, strings.TrimSpace(args.Type), f)
				if err != nil {
					return nil, err
				}
				if rows == nil {
					rows = []domain.MetricRow{}
				}
				return rows, nil
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_realtime",
				Description: "Get live last-30-minute traffic activity, breakdowns, and minute series.",
				InputSchema: schemaObj(map[string]any{
					"websiteId": strProp("Website UUID."),
					"timezone":  strProp("IANA timezone name (defaults to UTC)."),
				}, "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args commonWindowArgs
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				id, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				tzName, _, err := store.ParseTimezone(strings.TrimSpace(args.Timezone))
				if err != nil {
					return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
				}
				return svc.GetWebsiteRealtime(ctx, p, store.AnalyticsFilter{
					WebsiteID: id,
					Timezone:  tzName,
				})
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_date_range",
				Description: "Get earliest and latest recorded event timestamps for a website.",
				InputSchema: schemaObj(map[string]any{
					"websiteId": strProp("Website UUID."),
				}, "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args commonWindowArgs
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				id, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				return svc.GetWebsiteDateRange(ctx, p, id)
			},
		},
		{
			def: ToolDefinition{
				Name:        "list_events",
				Description: "List paginated raw pageview and custom events for a website.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"search":   strProp("Optional search filter."),
					"page":     intProp("Page number (1-indexed)."),
					"pageSize": intProp("Page size (1..100)."),
				}), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args commonWindowArgs
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				id, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args, id)
				if err != nil {
					return nil, err
				}
				page, pageSize := normalizeMCPPage(args.Page, args.PageSize)
				rows, total, isCapped, err := svc.ListWebsiteEvents(ctx, p, f, page, pageSize, defaultMCPMaxResults)
				if err != nil {
					return nil, err
				}
				if rows == nil {
					rows = []domain.WebsiteEventRow{}
				}
				return map[string]any{
					"data":     rows,
					"count":    total,
					"page":     page,
					"pageSize": pageSize,
					"isCapped": isCapped,
				}, nil
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_event_data_properties",
				Description: "List custom event property keys, data types, and occurrence counts.",
				InputSchema: schemaObj(windowProps(), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args commonWindowArgs
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				id, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args, id)
				if err != nil {
					return nil, err
				}
				rows, err := svc.GetEventDataProperties(ctx, p, f)
				if err != nil {
					return nil, err
				}
				if rows == nil {
					rows = []domain.EventDataEventRow{}
				}
				return rows, nil
			},
		},
		{
			def: ToolDefinition{
				Name:        "list_sessions",
				Description: "List paginated visitor sessions with visit, view, and event rollups.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"search":   strProp("Optional search filter."),
					"page":     intProp("Page number (1-indexed)."),
					"pageSize": intProp("Page size (1..100)."),
				}), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args commonWindowArgs
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				id, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args, id)
				if err != nil {
					return nil, err
				}
				page, pageSize := normalizeMCPPage(args.Page, args.PageSize)
				rows, total, isCapped, err := svc.ListWebsiteSessions(ctx, p, f, page, pageSize, defaultMCPMaxResults)
				if err != nil {
					return nil, err
				}
				if rows == nil {
					rows = []domain.WebsiteSessionRow{}
				}
				return map[string]any{
					"data":     rows,
					"count":    total,
					"page":     page,
					"pageSize": pageSize,
					"isCapped": isCapped,
				}, nil
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_session_details",
				Description: "Get detailed metadata for a single visitor session.",
				InputSchema: schemaObj(map[string]any{
					"websiteId": strProp("Website UUID."),
					"sessionId": strProp("Session UUID."),
				}, "websiteId", "sessionId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args struct {
					WebsiteID string `json:"websiteId"`
					SessionID string `json:"sessionId"`
				}
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				sID, err := parseUUIDArg(args.SessionID, "sessionId")
				if err != nil {
					return nil, err
				}
				return svc.GetWebsiteSession(ctx, p, wID, sID)
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_session_activity",
				Description: "Get chronological event activity for a visitor session.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"sessionId":  strProp("Session UUID."),
					"distinctId": strProp("Optional distinctId override for cross-session stitching."),
				}), "websiteId", "sessionId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args struct {
					commonWindowArgs
					SessionID  string `json:"sessionId"`
					DistinctID string `json:"distinctId"`
				}
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				sID, err := parseUUIDArg(args.SessionID, "sessionId")
				if err != nil {
					return nil, err
				}
				startAt, endAt, tzName, err := parseWindowArgs(args.StartAt, args.EndAt, args.Period, args.Timezone, true)
				if err != nil {
					return nil, err
				}
				rows, err := svc.GetSessionActivity(ctx, p, wID, sID, startAt, endAt, tzName, strings.TrimSpace(args.DistinctID))
				if err != nil {
					return nil, err
				}
				if rows == nil {
					rows = []domain.SessionActivityRow{}
				}
				return rows, nil
			},
		},
		{
			def: ToolDefinition{
				Name:        "list_funnels",
				Description: "List saved conversion funnels for a website.",
				InputSchema: schemaObj(map[string]any{
					"websiteId": strProp("Website UUID."),
					"search":    strProp("Optional search filter."),
					"page":      intProp("Page number (1-indexed)."),
					"pageSize":  intProp("Page size (1..100)."),
				}, "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args commonWindowArgs
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				page, pageSize := normalizeMCPPage(args.Page, args.PageSize)
				items, total, err := svc.ListFunnels(ctx, p, wID, strings.TrimSpace(args.Search), page, pageSize)
				if err != nil {
					return nil, err
				}
				if items == nil {
					items = []domain.Funnel{}
				}
				return map[string]any{
					"data":     items,
					"count":    total,
					"page":     page,
					"pageSize": pageSize,
				}, nil
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_funnel_stats",
				Description: "Compute conversion funnel step counts and drop-off rates from a saved funnelId or inline steps.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"funnelId": strProp("Saved funnel UUID (optional if steps are provided inline)."),
					"window":   intProp("Conversion window in minutes."),
					"strict":   boolProp("Require strict sequential step ordering."),
					"steps": map[string]any{
						"type":        "array",
						"description": "Inline funnel steps [{type:'path'|'event', value:'...'}].",
					},
				}), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args struct {
					commonWindowArgs
					FunnelID string              `json:"funnelId"`
					Window   int                 `json:"window"`
					Strict   bool                `json:"strict"`
					Steps    []domain.FunnelStep `json:"steps"`
				}
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args.commonWindowArgs, wID)
				if err != nil {
					return nil, err
				}
				params := domain.FunnelParameters{
					Window: args.Window,
					Strict: args.Strict,
					Steps:  args.Steps,
				}
				if strings.TrimSpace(args.FunnelID) != "" {
					fID, err := parseUUIDArg(args.FunnelID, "funnelId")
					if err != nil {
						return nil, err
					}
					saved, err := svc.GetFunnel(ctx, p, wID, fID)
					if err != nil {
						return nil, err
					}
					params = saved.Parameters
				}
				return svc.GetFunnelStats(ctx, p, params, f)
			},
		},
		{
			def: ToolDefinition{
				Name:        "list_goals",
				Description: "List saved conversion goals for a website.",
				InputSchema: schemaObj(map[string]any{
					"websiteId": strProp("Website UUID."),
					"search":    strProp("Optional search filter."),
					"page":      intProp("Page number (1-indexed)."),
					"pageSize":  intProp("Page size (1..100)."),
				}, "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args commonWindowArgs
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				page, pageSize := normalizeMCPPage(args.Page, args.PageSize)
				items, total, err := svc.ListGoals(ctx, p, wID, strings.TrimSpace(args.Search), page, pageSize)
				if err != nil {
					return nil, err
				}
				if items == nil {
					items = []domain.Goal{}
				}
				return map[string]any{
					"data":     items,
					"count":    total,
					"page":     page,
					"pageSize": pageSize,
				}, nil
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_goal_stats",
				Description: "Compute conversion goal stats from a saved goalId or inline type and value.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"goalId": strProp("Saved goal UUID (optional if type and value are provided)."),
					"type":   strProp("Goal type: path or event."),
					"value":  strProp("Target path or event name."),
				}), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args struct {
					commonWindowArgs
					GoalID string `json:"goalId"`
					Type   string `json:"type"`
					Value  string `json:"value"`
				}
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args.commonWindowArgs, wID)
				if err != nil {
					return nil, err
				}
				params := domain.GoalParameters{
					Type:  strings.TrimSpace(args.Type),
					Value: strings.TrimSpace(args.Value),
				}
				if strings.TrimSpace(args.GoalID) != "" {
					gID, err := parseUUIDArg(args.GoalID, "goalId")
					if err != nil {
						return nil, err
					}
					saved, err := svc.GetGoal(ctx, p, wID, gID)
					if err != nil {
						return nil, err
					}
					params = saved.Parameters
				}
				return svc.GetGoalStats(ctx, p, params, f)
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_retention",
				Description: "Compute daily cohort retention rows across days 0..31.",
				InputSchema: schemaObj(windowProps(), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args commonWindowArgs
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args, wID)
				if err != nil {
					return nil, err
				}
				return svc.GetWebsiteRetention(ctx, p, f)
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_journeys",
				Description: "Get collapsed visitor navigation path/event sequences of length 2..7.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"steps":     intProp("Sequence length between 2 and 7 (default 5)."),
					"startStep": strProp("Optional starting step filter."),
					"endStep":   strProp("Optional ending step filter."),
				}), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args struct {
					commonWindowArgs
					Steps     int    `json:"steps"`
					StartStep string `json:"startStep"`
					EndStep   string `json:"endStep"`
				}
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args.commonWindowArgs, wID)
				if err != nil {
					return nil, err
				}
				steps := args.Steps
				if steps == 0 {
					steps = defaultJourSteps
				}
				return svc.GetWebsiteJourney(ctx, p, steps, strings.TrimSpace(args.StartStep), strings.TrimSpace(args.EndStep), f)
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_attribution",
				Description: "Compute first-click or last-click marketing attribution for a conversion path or event.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"model":     strProp("Attribution model: first-click or last-click."),
					"type":      strProp("Conversion target type: path or event."),
					"step":      strProp("Conversion target path or event name."),
					"stepType":  strProp("Alias for type."),
					"stepValue": strProp("Alias for step."),
				}), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args struct {
					commonWindowArgs
					Model     string `json:"model"`
					Type      string `json:"type"`
					Step      string `json:"step"`
					StepType  string `json:"stepType"`
					StepValue string `json:"stepValue"`
				}
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args.commonWindowArgs, wID)
				if err != nil {
					return nil, err
				}
				model := strings.TrimSpace(args.Model)
				if model == "" {
					model = "first-click"
				}
				stepType := strings.TrimSpace(args.Type)
				if stepType == "" {
					stepType = strings.TrimSpace(args.StepType)
				}
				stepValue := strings.TrimSpace(args.Step)
				if stepValue == "" {
					stepValue = strings.TrimSpace(args.StepValue)
				}
				return svc.GetWebsiteAttribution(ctx, p, model, stepType, stepValue, f)
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_revenue_stats",
				Description: "Get total revenue, conversions, and average order value for a currency.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"currency": strProp("3-letter ISO currency code (e.g. USD)."),
					"compare":  strProp("Comparison mode: prev or yoy."),
				}), "websiteId", "currency"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args struct {
					commonWindowArgs
					Currency string `json:"currency"`
				}
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args.commonWindowArgs, wID)
				if err != nil {
					return nil, err
				}
				return svc.GetRevenueStats(ctx, p, args.Currency, f)
			},
		},
		{
			def: ToolDefinition{
				Name:        "get_performance_stats",
				Description: "Get Core Web Vitals p50/p75/p95 percentiles (lcp, inp, cls, fcp, ttfb).",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"metric": strProp("Web Vital metric: lcp, inp, cls, fcp, or ttfb (default lcp)."),
				}), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args struct {
					commonWindowArgs
					Metric string `json:"metric"`
				}
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				f, err := buildAnalyticsFilter(args.commonWindowArgs, wID)
				if err != nil {
					return nil, err
				}
				return svc.GetPerformanceStats(ctx, p, strings.TrimSpace(args.Metric), f)
			},
		},
		{
			def: ToolDefinition{
				Name:        "list_errors",
				Description: "List deduplicated JavaScript error issues for a website.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"status":   strProp("Issue status filter: unresolved, resolved, or ignored."),
					"search":   strProp("Optional search filter across error type, message, or stack."),
					"page":     intProp("Page number (1-indexed)."),
					"pageSize": intProp("Page size (1..100)."),
				}), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args struct {
					commonWindowArgs
					Status string `json:"status"`
				}
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				var startPtr, endPtr *time.Time
				if args.StartAt != nil || args.EndAt != nil || strings.TrimSpace(args.Period) != "" {
					s, e, _, err := parseWindowArgs(args.StartAt, args.EndAt, args.Period, args.Timezone, false)
					if err != nil {
						return nil, err
					}
					if !s.IsZero() {
						startPtr = &s
					}
					if !e.IsZero() {
						endPtr = &e
					}
				}
				page, pageSize := normalizeMCPPage(args.Page, args.PageSize)
				res, err := svc.ListErrorIssues(ctx, p, wID, domain.ErrorListQuery{
					WebsiteID: wID,
					Status:    strings.TrimSpace(args.Status),
					StartAt:   startPtr,
					EndAt:     endPtr,
					Search:    strings.TrimSpace(args.Search),
					Page:      page,
					PageSize:  pageSize,
				})
				if err != nil {
					return nil, err
				}
				if res.Data == nil {
					res.Data = []domain.ErrorIssue{}
				}
				return res, nil
			},
		},
		{
			def: ToolDefinition{
				Name:        "list_replays",
				Description: "List recorded session replay summaries for a website.",
				InputSchema: schemaObj(mergeProps(windowProps(), map[string]any{
					"device":    strProp("Device filter (e.g. desktop, mobile, laptop)."),
					"savedOnly": boolProp("Only return bookmarked/saved replays."),
					"search":    strProp("Optional search filter."),
					"page":      intProp("Page number (1-indexed)."),
					"pageSize":  intProp("Page size (1..100)."),
				}), "websiteId"),
			},
			handler: func(ctx context.Context, p domain.Principal, svc *service.Service, raw json.RawMessage) (any, error) {
				var args struct {
					commonWindowArgs
					Device    string `json:"device"`
					SavedOnly bool   `json:"savedOnly"`
				}
				if err := decodeToolArgs(raw, &args); err != nil {
					return nil, err
				}
				wID, err := parseUUIDArg(args.WebsiteID, "websiteId")
				if err != nil {
					return nil, err
				}
				var startPtr, endPtr *time.Time
				if args.StartAt != nil || args.EndAt != nil || strings.TrimSpace(args.Period) != "" {
					s, e, _, err := parseWindowArgs(args.StartAt, args.EndAt, args.Period, args.Timezone, false)
					if err != nil {
						return nil, err
					}
					if !s.IsZero() {
						startPtr = &s
					}
					if !e.IsZero() {
						endPtr = &e
					}
				}
				page, pageSize := normalizeMCPPage(args.Page, args.PageSize)
				res, err := svc.ListReplays(ctx, p, wID, domain.ReplayListQuery{
					WebsiteID: wID,
					StartAt:   startPtr,
					EndAt:     endPtr,
					Device:    strings.TrimSpace(args.Device),
					SavedOnly: args.SavedOnly,
					Search:    strings.TrimSpace(args.Search),
					Page:      page,
					PageSize:  pageSize,
				})
				if err != nil {
					return nil, err
				}
				if res.Data == nil {
					res.Data = []domain.ReplaySummary{}
				}
				return res, nil
			},
		},
	}
}
