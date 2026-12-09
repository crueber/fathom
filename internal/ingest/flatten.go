package ingest

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
)

const (
	maxPropertyDepth            = 32
	maxPropertyRunes            = 500
	maxPropertyLimit            = 1e15
	maxRevenueLimit             = 1e14
	maxFlattenedProperties      = 50
	maxBatchFlattenedProperties = 500
)

var (
	// ErrMaxDepthExceeded is returned when nested event/identify data exceeds 32 levels.
	ErrMaxDepthExceeded = errors.New("property nesting exceeds maximum depth")
	// ErrInvalidNumber is returned when a numeric property is non-finite or >= 1e15.
	ErrInvalidNumber = errors.New("numeric property out of range")
	// ErrInvalidRevenue is returned when a revenue amount is non-finite or >= 1e14.
	ErrInvalidRevenue = errors.New("revenue amount out of range")
	// ErrUnsafeStringParam is returned when name or tag starts with a formula-injection character.
	ErrUnsafeStringParam = errors.New("string parameter starts with disallowed character")
	// ErrTooManyProperties is returned when flattened properties exceed maxFlattenedProperties.
	ErrTooManyProperties = fmt.Errorf("%w: properties exceed maximum of %d", domain.ErrValidation, maxFlattenedProperties)
)

// ParsedURL holds the normalized path, query, hostname, UTM, and click-ID parameters.
type ParsedURL struct {
	Path        string
	Query       string
	Hostname    string
	UTMSource   string
	UTMMedium   string
	UTMCampaign string
	UTMContent  string
	UTMTerm     string
	GCLID       string
	FBCLID      string
	MSCLKID     string
	TTCLID      string
	LIFatID     string
	TWCLID      string
}

// ParsedReferrer holds normalized referrer domain, path, and query components.
type ParsedReferrer struct {
	Domain string
	Path   string
	Query  string
}

// FlattenProperties recursively dot-flattens data (up to depth 32), enforcing numeric
// bounds (< 1e15), formatting numbers to 4 decimals in StringValue, and truncating
// keys and string values to 500 runes.
func FlattenProperties(data map[string]any) ([]store.DataProperty, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var out []store.DataProperty
	if err := flattenMap("", data, 1, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func flattenMap(prefix string, m map[string]any, depth int, out *[]store.DataProperty) error {
	if depth > maxPropertyDepth {
		return ErrMaxDepthExceeded
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		if k != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	for _, k := range keys {
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}
		if err := flattenValue(fullKey, m[k], depth, out); err != nil {
			return err
		}
	}
	return nil
}

func flattenValue(key string, val any, depth int, out *[]store.DataProperty) error {
	if val == nil {
		return nil
	}

	switch v := val.(type) {
	case map[string]any:
		if len(v) == 0 {
			return nil
		}
		return flattenMap(key, v, depth+1, out)

	case string:
		if len(*out) >= maxFlattenedProperties {
			return ErrTooManyProperties
		}
		truncKey := truncateRunes(key, maxPropertyRunes)
		if t, ok := parseISODateString(v); ok {
			*out = append(*out, store.DataProperty{
				Key:       truncKey,
				DateValue: &t,
				DataType:  store.DataTypeDate,
			})
			return nil
		}
		s := truncateRunes(v, maxPropertyRunes)
		*out = append(*out, store.DataProperty{
			Key:         truncKey,
			StringValue: &s,
			DataType:    store.DataTypeString,
		})
		return nil

	case bool:
		if len(*out) >= maxFlattenedProperties {
			return ErrTooManyProperties
		}
		truncKey := truncateRunes(key, maxPropertyRunes)
		s := "false"
		if v {
			s = "true"
		}
		*out = append(*out, store.DataProperty{
			Key:         truncKey,
			StringValue: &s,
			DataType:    store.DataTypeBoolean,
		})
		return nil

	case float64:
		return appendNumberProperty(key, v, out)
	case float32:
		return appendNumberProperty(key, float64(v), out)
	case int:
		return appendNumberProperty(key, float64(v), out)
	case int64:
		return appendNumberProperty(key, float64(v), out)
	case int32:
		return appendNumberProperty(key, float64(v), out)
	case uint:
		return appendNumberProperty(key, float64(v), out)
	case uint64:
		return appendNumberProperty(key, float64(v), out)
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidNumber, err)
		}
		return appendNumberProperty(key, f, out)

	case time.Time:
		if len(*out) >= maxFlattenedProperties {
			return ErrTooManyProperties
		}
		truncKey := truncateRunes(key, maxPropertyRunes)
		t := v.UTC()
		*out = append(*out, store.DataProperty{
			Key:       truncKey,
			DateValue: &t,
			DataType:  store.DataTypeDate,
		})
		return nil

	case []any:
		if len(*out) >= maxFlattenedProperties {
			return ErrTooManyProperties
		}
		truncKey := truncateRunes(key, maxPropertyRunes)
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		s := truncateRunes(string(raw), maxPropertyRunes)
		*out = append(*out, store.DataProperty{
			Key:         truncKey,
			StringValue: &s,
			DataType:    store.DataTypeArray,
		})
		return nil

	default:
		if len(*out) >= maxFlattenedProperties {
			return ErrTooManyProperties
		}
		truncKey := truncateRunes(key, maxPropertyRunes)
		s := truncateRunes(fmt.Sprint(v), maxPropertyRunes)
		*out = append(*out, store.DataProperty{
			Key:         truncKey,
			StringValue: &s,
			DataType:    store.DataTypeString,
		})
		return nil
	}
}

func appendNumberProperty(key string, num float64, out *[]store.DataProperty) error {
	if math.IsNaN(num) || math.IsInf(num, 0) || math.Abs(num) >= maxPropertyLimit {
		return ErrInvalidNumber
	}
	if len(*out) >= maxFlattenedProperties {
		return ErrTooManyProperties
	}
	truncKey := truncateRunes(key, maxPropertyRunes)
	n := num
	formatted := truncateRunes(strconv.FormatFloat(num, 'f', 4, 64), maxPropertyRunes)
	*out = append(*out, store.DataProperty{
		Key:         truncKey,
		StringValue: &formatted,
		NumberValue: &n,
		DataType:    store.DataTypeNumber,
	})
	return nil
}

func parseISODateString(s string) (time.Time, bool) {
	// Fast reject before calling time.Parse: ISO-8601 dates must be >= 19 chars ("2006-01-02T15:04:05").
	if len(s) < 19 || s[4] != '-' || s[7] != '-' || (s[10] != 'T' && s[10] != 't' && s[10] != ' ') {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// ExtractRevenue inspects event data for revenue and currency on pageview or custom events,
// returning a RevenueRecord when currency is non-empty and amount > 0 (and < 1e14).
func ExtractRevenue(eventType int16, eventName string, data map[string]any) (*store.RevenueRecord, error) {
	if eventType != EventTypePageView && eventType != EventTypeCustom {
		return nil, nil
	}
	if len(data) == 0 {
		return nil, nil
	}

	rawCur, hasCur := data["currency"]
	if !hasCur || rawCur == nil {
		return nil, nil
	}
	curStr, ok := rawCur.(string)
	if !ok {
		return nil, nil
	}
	currency := truncateRunes(strings.ToUpper(strings.TrimSpace(curStr)), 10)
	if currency == "" {
		return nil, nil
	}

	rawRev, hasRev := data["revenue"]
	if !hasRev || rawRev == nil {
		return nil, nil
	}
	amount, ok := toFloat64(rawRev)
	if !ok {
		return nil, ErrInvalidRevenue
	}
	if math.IsNaN(amount) || math.IsInf(amount, 0) || math.Abs(amount) >= maxRevenueLimit {
		return nil, ErrInvalidRevenue
	}
	if amount <= 0 {
		return nil, nil
	}

	return &store.RevenueRecord{
		EventName: truncateRunes(eventName, 50),
		Currency:  currency,
		Amount:    amount,
	}, nil
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

// ParseURLAndMarketing extracts normalized path, query, hostname, UTM params,
// and advertising click IDs from rawURL.
func ParseURLAndMarketing(rawURL string, removeTrailingSlash bool) ParsedURL {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ParsedURL{}
	}

	var (
		rawPath  string
		rawQuery string
		hostname string
	)
	if u, err := url.Parse(trimmed); err == nil {
		rawPath = u.Path
		rawQuery = u.RawQuery
		hostname = strings.ToLower(u.Hostname())
		if rawPath == "" && u.Host != "" {
			rawPath = "/"
		}
	} else {
		base, _, _ := strings.Cut(trimmed, "#")
		pathPart, queryPart, _ := strings.Cut(base, "?")
		rawPath = pathPart
		rawQuery = queryPart
	}

	if removeTrailingSlash && len(rawPath) > 1 {
		rawPath = strings.TrimRight(rawPath, "/")
		if rawPath == "" {
			rawPath = "/"
		}
	}

	out := ParsedURL{
		Path:     truncateRunes(rawPath, 500),
		Query:    truncateRunes(rawQuery, 500),
		Hostname: truncateRunes(hostname, 100),
	}

	if rawQuery != "" {
		if q, err := url.ParseQuery(rawQuery); err == nil {
			out.UTMSource = truncateRunes(q.Get("utm_source"), 255)
			out.UTMMedium = truncateRunes(q.Get("utm_medium"), 255)
			out.UTMCampaign = truncateRunes(q.Get("utm_campaign"), 255)
			out.UTMContent = truncateRunes(q.Get("utm_content"), 255)
			out.UTMTerm = truncateRunes(q.Get("utm_term"), 255)
			out.GCLID = truncateRunes(q.Get("gclid"), 255)
			out.FBCLID = truncateRunes(q.Get("fbclid"), 255)
			out.MSCLKID = truncateRunes(q.Get("msclkid"), 255)
			out.TTCLID = truncateRunes(q.Get("ttclid"), 255)
			out.LIFatID = truncateRunes(q.Get("li_fat_id"), 255)
			out.TWCLID = truncateRunes(q.Get("twclid"), 255)
		}
	}

	return out
}

// ParseReferrer extracts normalized referrer domain, path, and query, stripping
// the domain when it is a self-referral against eventDomain (www. normalized).
func ParseReferrer(rawRef, eventDomain string) ParsedReferrer {
	trimmed := strings.TrimSpace(rawRef)
	if trimmed == "" {
		return ParsedReferrer{}
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		base, _, _ := strings.Cut(trimmed, "#")
		pathPart, queryPart, _ := strings.Cut(base, "?")
		return ParsedReferrer{
			Path:  truncateRunes(pathPart, 500),
			Query: truncateRunes(queryPart, 500),
		}
	}

	refHost := normalizeDomain(u.Hostname())
	evtHost := normalizeDomain(stripPort(eventDomain))

	var refDomain string
	if refHost != "" && (evtHost == "" || refHost != evtHost) {
		refDomain = truncateRunes(refHost, 500)
	}

	return ParsedReferrer{
		Domain: refDomain,
		Path:   truncateRunes(u.Path, 500),
		Query:  truncateRunes(u.RawQuery, 500),
	}
}

func normalizeDomain(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	return strings.TrimPrefix(h, "www.")
}

func stripPort(host string) string {
	h := strings.TrimSpace(host)
	if h == "" {
		return ""
	}
	if strings.Contains(h, "://") {
		if u, err := url.Parse(h); err == nil {
			return u.Hostname()
		}
	}
	if idx := strings.LastIndexByte(h, ':'); idx > 0 && !strings.Contains(h, "]") {
		return h[:idx]
	}
	return h
}

// SafeStringParam rejects leading formula-injection characters (=, +, -, @, \t, \r)
// and truncates the validated string to maxRunes.
func SafeStringParam(s string, maxRunes int) (string, error) {
	if s == "" {
		return "", nil
	}
	if isFormulaLead(s[0]) {
		return "", ErrUnsafeStringParam
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return "", nil
	}
	if isFormulaLead(trimmed[0]) {
		return "", ErrUnsafeStringParam
	}
	return truncateRunes(trimmed, maxRunes), nil
}

func isFormulaLead(b byte) bool {
	switch b {
	case '=', '+', '-', '@', '\t', '\r':
		return true
	default:
		return false
	}
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}
