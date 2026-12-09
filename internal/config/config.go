// Package config loads and validates Fathom runtime configuration from environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

var (
	defaultGeoCityPaths = []string{"/data/geo/GeoLite2-City.mmdb", "/usr/local/share/fathom/geo/GeoLite2-City.mmdb"}
	defaultGeoASNPaths  = []string{"/data/geo/GeoLite2-ASN.mmdb", "/usr/local/share/fathom/geo/GeoLite2-ASN.mmdb"}
)

// OIDCConfig holds environment-supplied OpenID Connect defaults and overrides.
type OIDCConfig struct {
	Issuer        string
	ClientID      string
	ClientSecret  string
	Scopes        string
	GroupsClaim   string
	EmailClaim    string
	NameClaim     string
	UsernameClaim string
	AdminGroup    string
	UserGroup     string
	ViewerGroup   string
	TeamPrefix    string
	RequireGroup  bool
	AutoProvision bool
	FromEnv       map[string]bool
}

// Config holds validated process-level runtime settings.
type Config struct {
	Addr                 string
	BaseURL              string
	DatabaseURL          string
	AppSecret            string
	AppSecretPrevious    string
	CookieSecure         bool
	SessionHours         int
	DefaultLocale        string
	LogLevel             string
	GeoLiteCityPath      string
	GeoLiteASNPath       string
	TrustedProxies       []string
	ClientIPHeader       string
	IgnoreIPs            []string
	IgnoreASNs           []uint
	DisableBotCheck      bool
	SaltRotation         string
	EnableClientSalt     bool
	RemoveTrailingSlash  bool
	CollectAPIEndpoint   string
	TrackerScriptNames   []string
	MCPEnabled           bool
	ErrorsPerMinute      int
	ErrorsDailyLimit     int
	RecordQueueSize      int
	RecordWorkers        int
	DBStatementTimeoutMS int
	RetentionDays        int
	OIDCBootstrapEmail   string
	OIDCBlockPrivateIPs  bool
	OIDC                 OIDCConfig
}

// LoadFromEnv reads FATHOM_* environment variables and applies safe defaults.
func LoadFromEnv() (Config, error) {
	fromEnv := make(map[string]bool)
	readEnvStr := func(envKey, field, fallback string) string {
		if v, ok := os.LookupEnv(envKey); ok && strings.TrimSpace(v) != "" {
			fromEnv[field] = true
			return strings.TrimSpace(v)
		}
		return fallback
	}
	readEnvBool := func(envKey, field string, fallback bool) (bool, error) {
		v, ok := os.LookupEnv(envKey)
		if !ok || strings.TrimSpace(v) == "" {
			return fallback, nil
		}
		b, err := parseBool(v)
		if err != nil {
			return false, fmt.Errorf("invalid %s value: %w", envKey, err)
		}
		fromEnv[field] = true
		return b, nil
	}

	reqGroup, err := readEnvBool("FATHOM_OIDC_REQUIRE_GROUP", "requireGroup", false)
	if err != nil {
		return Config{}, err
	}
	autoProv, err := readEnvBool("FATHOM_OIDC_AUTO_PROVISION", "autoProvision", true)
	if err != nil {
		return Config{}, err
	}

	disableBotCheck, err := readOptBool("FATHOM_DISABLE_BOT_CHECK", false)
	if err != nil {
		return Config{}, err
	}
	enableClientSalt, err := readOptBool("FATHOM_ENABLE_CLIENT_SALT", false)
	if err != nil {
		return Config{}, err
	}
	removeTrailingSlash, err := readOptBool("FATHOM_REMOVE_TRAILING_SLASH", false)
	if err != nil {
		return Config{}, err
	}
	mcpEnabled, err := readOptBool("FATHOM_MCP_ENABLED", false)
	if err != nil {
		return Config{}, err
	}
	oidcBlockPrivateIPs, err := readOptBool("FATHOM_OIDC_BLOCK_PRIVATE_IPS", false)
	if err != nil {
		return Config{}, err
	}

	errorsPerMinute, err := readOptInt("FATHOM_ERRORS_PER_MINUTE", 120, 1, 100000)
	if err != nil {
		return Config{}, err
	}
	errorsDailyLimit, err := readOptInt("FATHOM_ERRORS_DAILY_LIMIT", 10000, 0, 1000000)
	if err != nil {
		return Config{}, err
	}
	recordQueueSize, err := readOptInt("FATHOM_RECORD_QUEUE_SIZE", 256, 16, 10000)
	if err != nil {
		return Config{}, err
	}
	recordWorkers, err := readOptInt("FATHOM_RECORD_WORKERS", 4, 1, 32)
	if err != nil {
		return Config{}, err
	}
	dbStatementTimeoutMS, err := readOptInt("FATHOM_DB_STATEMENT_TIMEOUT_MS", 15000, 0, 300000)
	if err != nil {
		return Config{}, err
	}
	retentionDays, err := readOptInt("FATHOM_RETENTION_DAYS", 90, 0, 3650)
	if err != nil {
		return Config{}, err
	}

	saltRotation, err := parseSaltRotation(os.Getenv("FATHOM_SALT_ROTATION"))
	if err != nil {
		return Config{}, err
	}

	databaseURL := strings.TrimSpace(os.Getenv("FATHOM_DATABASE_URL"))
	appSecret := strings.TrimSpace(os.Getenv("FATHOM_APP_SECRET"))
	if databaseURL != "" {
		if err := ValidateAppSecret(appSecret); err != nil {
			return Config{}, err
		}
	}

	ignoreASNs, err := parseUintCSV(os.Getenv("FATHOM_IGNORE_ASN"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid FATHOM_IGNORE_ASN: %w", err)
	}

	collectEP := envOr("FATHOM_COLLECT_API_ENDPOINT", "/api/send")
	if !strings.HasPrefix(collectEP, "/") {
		collectEP = "/" + collectEP
	}

	sessionHours := 24
	if rawHours := strings.TrimSpace(os.Getenv("FATHOM_SESSION_HOURS")); rawHours != "" {
		n, err := strconv.Atoi(rawHours)
		if err != nil || n < 1 || n > 720 {
			return Config{}, fmt.Errorf("invalid FATHOM_SESSION_HOURS: %q (must be 1..720)", rawHours)
		}
		sessionHours = n
	}

	baseURL := strings.TrimRight(envOr("FATHOM_BASE_URL", "http://localhost:8080"), "/")
	cookieSecureRaw := strings.TrimSpace(strings.ToLower(os.Getenv("FATHOM_COOKIE_SECURE")))
	var cookieSecure bool
	switch cookieSecureRaw {
	case "", "auto":
		cookieSecure = strings.HasPrefix(strings.ToLower(baseURL), "https://")
	default:
		cookieSecure, err = parseBool(cookieSecureRaw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid FATHOM_COOKIE_SECURE value: %q", cookieSecureRaw)
		}
	}

	cfg := Config{
		Addr:                 envOr("FATHOM_ADDR", ":8080"),
		BaseURL:              baseURL,
		DatabaseURL:          databaseURL,
		AppSecret:            appSecret,
		AppSecretPrevious:    strings.TrimSpace(os.Getenv("FATHOM_APP_SECRET_PREVIOUS")),
		CookieSecure:         cookieSecure,
		SessionHours:         sessionHours,
		DefaultLocale:        normalizeLocale(envOr("FATHOM_DEFAULT_LOCALE", "en-US")),
		LogLevel:             strings.ToLower(envOr("FATHOM_LOG_LEVEL", "info")),
		GeoLiteCityPath:      resolveGeoPath(os.Getenv("FATHOM_GEOLITE_CITY_PATH"), defaultGeoCityPaths),
		GeoLiteASNPath:       resolveGeoPath(os.Getenv("FATHOM_GEOLITE_ASN_PATH"), defaultGeoASNPaths),
		TrustedProxies:       splitCSV(os.Getenv("FATHOM_TRUSTED_PROXIES")),
		ClientIPHeader:       strings.TrimSpace(os.Getenv("FATHOM_CLIENT_IP_HEADER")),
		IgnoreIPs:            splitCSV(os.Getenv("FATHOM_IGNORE_IP")),
		IgnoreASNs:           ignoreASNs,
		DisableBotCheck:      disableBotCheck,
		SaltRotation:         saltRotation,
		EnableClientSalt:     enableClientSalt,
		RemoveTrailingSlash:  removeTrailingSlash,
		CollectAPIEndpoint:   collectEP,
		TrackerScriptNames:   splitCSV(os.Getenv("FATHOM_TRACKER_SCRIPT_NAME")),
		MCPEnabled:           mcpEnabled,
		ErrorsPerMinute:      errorsPerMinute,
		ErrorsDailyLimit:     errorsDailyLimit,
		RecordQueueSize:      recordQueueSize,
		RecordWorkers:        recordWorkers,
		DBStatementTimeoutMS: dbStatementTimeoutMS,
		RetentionDays:        retentionDays,
		OIDCBootstrapEmail:   strings.TrimSpace(os.Getenv("FATHOM_OIDC_BOOTSTRAP_EMAIL")),
		OIDCBlockPrivateIPs:  oidcBlockPrivateIPs,
		OIDC: OIDCConfig{
			Issuer:        strings.TrimRight(readEnvStr("FATHOM_OIDC_ISSUER", "issuer", ""), "/"),
			ClientID:      readEnvStr("FATHOM_OIDC_CLIENT_ID", "clientId", ""),
			ClientSecret:  readEnvStr("FATHOM_OIDC_CLIENT_SECRET", "clientSecret", ""),
			Scopes:        readEnvStr("FATHOM_OIDC_SCOPES", "scopes", "openid profile email groups"),
			GroupsClaim:   readEnvStr("FATHOM_OIDC_GROUPS_CLAIM", "groupsClaim", "groups"),
			EmailClaim:    readEnvStr("FATHOM_OIDC_EMAIL_CLAIM", "emailClaim", "email"),
			NameClaim:     readEnvStr("FATHOM_OIDC_NAME_CLAIM", "nameClaim", "name"),
			UsernameClaim: readEnvStr("FATHOM_OIDC_USERNAME_CLAIM", "usernameClaim", "preferred_username"),
			AdminGroup:    readEnvStr("FATHOM_OIDC_ADMIN_GROUP", "adminGroup", "fathom-admins"),
			UserGroup:     readEnvStr("FATHOM_OIDC_USER_GROUP", "userGroup", "fathom-users"),
			ViewerGroup:   readEnvStr("FATHOM_OIDC_VIEWER_GROUP", "viewerGroup", "fathom-viewers"),
			TeamPrefix:    readEnvStr("FATHOM_OIDC_TEAM_PREFIX", "teamPrefix", "fathom-team-"),
			RequireGroup:  reqGroup,
			AutoProvision: autoProv,
			FromEnv:       fromEnv,
		},
	}

	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parseBool(raw string) (bool, error) {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("expected boolean, got %q", raw)
	}
}

func readOptBool(envKey string, fallback bool) (bool, error) {
	v, ok := os.LookupEnv(envKey)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback, nil
	}
	b, err := parseBool(v)
	if err != nil {
		return false, fmt.Errorf("invalid %s value: %w", envKey, err)
	}
	return b, nil
}

func readOptInt(envKey string, fallback, minVal, maxVal int) (int, error) {
	v, ok := os.LookupEnv(envKey)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback, nil
	}
	raw := strings.TrimSpace(v)
	n, err := strconv.Atoi(raw)
	if err != nil || n < minVal || n > maxVal {
		return 0, fmt.Errorf("invalid %s: %q (must be %d..%d)", envKey, raw, minVal, maxVal)
	}
	return n, nil
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func parseUintCSV(raw string) ([]uint, error) {
	items := splitCSV(raw)
	if len(items) == 0 {
		return nil, nil
	}
	out := make([]uint, 0, len(items))
	for _, item := range items {
		clean := strings.TrimPrefix(strings.ToUpper(item), "AS")
		v, err := strconv.ParseUint(clean, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid ASN %q", item)
		}
		out = append(out, uint(v))
	}
	return out, nil
}

func normalizeLocale(loc string) string {
	switch loc {
	case "ja-JP", "he-IL", "en-US":
		return loc
	default:
		return "en-US"
	}
}

// ValidateAppSecret ensures secret is suitable for production cryptographic derivation.
func ValidateAppSecret(secret string) error {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return fmt.Errorf("FATHOM_APP_SECRET must not be empty when FATHOM_DATABASE_URL is configured")
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "replace-with-") ||
		strings.HasPrefix(lower, "fathom-dev-") ||
		strings.HasPrefix(lower, "change-me") ||
		strings.HasPrefix(lower, "changeme") ||
		lower == "dev" ||
		lower == "secret" ||
		lower == "test-secret" {
		return fmt.Errorf("FATHOM_APP_SECRET uses an insecure placeholder value; generate a strong secret (e.g. openssl rand -hex 32)")
	}
	if len(trimmed) < 32 {
		return fmt.Errorf("FATHOM_APP_SECRET must be at least 32 characters (got %d)", len(trimmed))
	}
	return nil
}

func parseSaltRotation(raw string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "":
		return "monthly", nil
	case "monthly", "month", "weekly", "week", "daily", "day", "none":
		return norm, nil
	default:
		return "", fmt.Errorf("invalid FATHOM_SALT_ROTATION: %q (must be monthly, weekly, daily, or none)", strings.TrimSpace(raw))
	}
}

func resolveGeoPath(raw string, candidates []string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned != "" {
		if len(candidates) > 1 && cleaned == candidates[0] && !fileExists(cleaned) {
			for _, fallback := range candidates[1:] {
				if fileExists(fallback) {
					return fallback
				}
			}
		}
		return cleaned
	}
	for _, candidate := range candidates {
		if fileExists(candidate) {
			return candidate
		}
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
