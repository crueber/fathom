package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadFromEnvDefaultsAndOIDC(t *testing.T) {
	t.Setenv("FATHOM_ADDR", "")
	t.Setenv("FATHOM_BASE_URL", "https://analytics.example.com/")
	t.Setenv("FATHOM_OIDC_ISSUER", "https://auth.example.com/")
	t.Setenv("FATHOM_OIDC_CLIENT_ID", "fathom-client")
	t.Setenv("FATHOM_OIDC_ADMIN_GROUP", "ops-admins")
	t.Setenv("FATHOM_OIDC_REQUIRE_GROUP", "true")
	t.Setenv("FATHOM_COOKIE_SECURE", "")
	t.Setenv("FATHOM_DEFAULT_LOCALE", "unknown")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv returned error: %v", err)
	}
	if cfg.BaseURL != "https://analytics.example.com" {
		t.Fatalf("expected trimmed BaseURL, got %q", cfg.BaseURL)
	}
	if !cfg.CookieSecure {
		t.Fatal("expected CookieSecure true automatically for https BaseURL")
	}
	if cfg.DefaultLocale != "en-US" {
		t.Fatalf("expected fallback locale en-US, got %q", cfg.DefaultLocale)
	}
	if cfg.OIDC.Issuer != "https://auth.example.com" {
		t.Fatalf("expected trimmed Issuer, got %q", cfg.OIDC.Issuer)
	}
	if !cfg.OIDC.FromEnv["issuer"] || !cfg.OIDC.FromEnv["adminGroup"] || !cfg.OIDC.FromEnv["requireGroup"] {
		t.Fatalf("expected FromEnv flags set, got %+v", cfg.OIDC.FromEnv)
	}
	if cfg.OIDC.FromEnv["userGroup"] {
		t.Fatal("did not expect userGroup in FromEnv when unset")
	}
}

func TestLoadFromEnvInvalidValues(t *testing.T) {
	t.Setenv("FATHOM_COOKIE_SECURE", "maybe")
	if _, err := LoadFromEnv(); err == nil {
		t.Fatal("expected error for invalid FATHOM_COOKIE_SECURE")
	}
	t.Setenv("FATHOM_COOKIE_SECURE", "false")
	t.Setenv("FATHOM_SESSION_HOURS", "0")
	if _, err := LoadFromEnv(); err == nil {
		t.Fatal("expected error for invalid FATHOM_SESSION_HOURS")
	}
	t.Setenv("FATHOM_SESSION_HOURS", "24")
	t.Setenv("FATHOM_IGNORE_ASN", "AS13335,bad")
	if _, err := LoadFromEnv(); err == nil {
		t.Fatal("expected error for invalid FATHOM_IGNORE_ASN")
	}
}

func TestLoadFromEnvIngestionSettings(t *testing.T) {
	t.Setenv("FATHOM_IGNORE_IP", "10.0.0.0/8, 192.168.1.5")
	t.Setenv("FATHOM_IGNORE_ASN", "AS13335, 15169")
	t.Setenv("FATHOM_DISABLE_BOT_CHECK", "true")
	t.Setenv("FATHOM_SALT_ROTATION", "weekly")
	t.Setenv("FATHOM_COLLECT_API_ENDPOINT", "collect")
	t.Setenv("FATHOM_TRACKER_SCRIPT_NAME", "/fathom.js, /metrics.js")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv returned error: %v", err)
	}
	if len(cfg.IgnoreIPs) != 2 || len(cfg.IgnoreASNs) != 2 || cfg.IgnoreASNs[0] != 13335 || cfg.IgnoreASNs[1] != 15169 {
		t.Fatalf("unexpected ignore filters: ips=%+v asns=%+v", cfg.IgnoreIPs, cfg.IgnoreASNs)
	}
	if !cfg.DisableBotCheck || cfg.SaltRotation != "weekly" {
		t.Fatalf("unexpected bot/salt settings: %+v", cfg)
	}
	if cfg.CollectAPIEndpoint != "/collect" || len(cfg.TrackerScriptNames) != 2 {
		t.Fatalf("unexpected tracker endpoints: ep=%q names=%+v", cfg.CollectAPIEndpoint, cfg.TrackerScriptNames)
	}
}

func TestLoadFromEnvPhase7Settings(t *testing.T) {
	// Verify defaults
	t.Setenv("FATHOM_MCP_ENABLED", "")
	t.Setenv("FATHOM_ERRORS_PER_MINUTE", "")
	t.Setenv("FATHOM_RECORD_QUEUE_SIZE", "")
	t.Setenv("FATHOM_RECORD_WORKERS", "")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv defaults failed: %v", err)
	}
	if cfg.MCPEnabled {
		t.Fatal("expected MCPEnabled default false")
	}
	if cfg.ErrorsPerMinute != 120 || cfg.RecordQueueSize != 256 || cfg.RecordWorkers != 4 {
		t.Fatalf("unexpected phase7 defaults: errorsPerMin=%d queue=%d workers=%d",
			cfg.ErrorsPerMinute, cfg.RecordQueueSize, cfg.RecordWorkers)
	}

	// Verify explicit valid overrides
	t.Setenv("FATHOM_MCP_ENABLED", "true")
	t.Setenv("FATHOM_ERRORS_PER_MINUTE", "500")
	t.Setenv("FATHOM_RECORD_QUEUE_SIZE", "1024")
	t.Setenv("FATHOM_RECORD_WORKERS", "8")

	cfg, err = LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv overrides failed: %v", err)
	}
	if !cfg.MCPEnabled || cfg.ErrorsPerMinute != 500 || cfg.RecordQueueSize != 1024 || cfg.RecordWorkers != 8 {
		t.Fatalf("unexpected phase7 overrides: %+v", cfg)
	}

	// Verify invalid bounds fail closed
	invalidCases := []struct {
		key string
		val string
	}{
		{"FATHOM_MCP_ENABLED", "not-a-bool"},
		{"FATHOM_ERRORS_PER_MINUTE", "0"},
		{"FATHOM_ERRORS_PER_MINUTE", "100001"},
		{"FATHOM_RECORD_QUEUE_SIZE", "15"},
		{"FATHOM_RECORD_QUEUE_SIZE", "10001"},
		{"FATHOM_RECORD_WORKERS", "0"},
		{"FATHOM_RECORD_WORKERS", "33"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.key+"="+tc.val, func(t *testing.T) {
			t.Setenv(tc.key, tc.val)
			if _, err := LoadFromEnv(); err == nil {
				t.Fatalf("expected error for %s=%q", tc.key, tc.val)
			}
		})
	}
}

func TestLoadFromEnvSecurityAndBounds(t *testing.T) {
	// Defaults for new Track 2 settings.
	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv defaults failed: %v", err)
	}
	if cfg.OIDCBlockPrivateIPs {
		t.Fatal("expected OIDCBlockPrivateIPs default false")
	}
	if cfg.DBStatementTimeoutMS != 15000 || cfg.ErrorsDailyLimit != 10000 || cfg.RetentionDays != 90 {
		t.Fatalf("unexpected new defaults: timeout=%d daily=%d retention=%d",
			cfg.DBStatementTimeoutMS, cfg.ErrorsDailyLimit, cfg.RetentionDays)
	}
	if cfg.SaltRotation != "monthly" {
		t.Fatalf("expected default SaltRotation monthly, got %q", cfg.SaltRotation)
	}

	// Valid overrides and case-insensitive salt rotation.
	t.Setenv("FATHOM_APP_SECRET_PREVIOUS", "old-secret-0123456789abcdef0123456789abcdef")
	t.Setenv("FATHOM_OIDC_BOOTSTRAP_EMAIL", "admin@example.com")
	t.Setenv("FATHOM_OIDC_BLOCK_PRIVATE_IPS", "true")
	t.Setenv("FATHOM_DB_STATEMENT_TIMEOUT_MS", "30000")
	t.Setenv("FATHOM_ERRORS_DAILY_LIMIT", "50000")
	t.Setenv("FATHOM_RETENTION_DAYS", "365")
	t.Setenv("FATHOM_SALT_ROTATION", "DAILY")

	cfg, err = LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv overrides failed: %v", err)
	}
	if cfg.AppSecretPrevious != "old-secret-0123456789abcdef0123456789abcdef" ||
		cfg.OIDCBootstrapEmail != "admin@example.com" ||
		!cfg.OIDCBlockPrivateIPs ||
		cfg.DBStatementTimeoutMS != 30000 ||
		cfg.ErrorsDailyLimit != 50000 ||
		cfg.RetentionDays != 365 ||
		cfg.SaltRotation != "daily" {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}

	// "none" salt rotation is accepted.
	t.Setenv("FATHOM_SALT_ROTATION", "NONE")
	cfg, err = LoadFromEnv()
	if err != nil || cfg.SaltRotation != "none" {
		t.Fatalf("expected SaltRotation=none, got %q err=%v", cfg.SaltRotation, err)
	}

	// Invalid salt rotation and bounds fail closed.
	t.Setenv("FATHOM_SALT_ROTATION", "hourly")
	if _, err := LoadFromEnv(); err == nil {
		t.Fatal("expected error for invalid FATHOM_SALT_ROTATION=hourly")
	}
	t.Setenv("FATHOM_SALT_ROTATION", "monthly")

	for _, tc := range []struct {
		key string
		val string
	}{
		{"FATHOM_OIDC_BLOCK_PRIVATE_IPS", "invalid"},
		{"FATHOM_DB_STATEMENT_TIMEOUT_MS", "-1"},
		{"FATHOM_DB_STATEMENT_TIMEOUT_MS", "300001"},
		{"FATHOM_ERRORS_DAILY_LIMIT", "-1"},
		{"FATHOM_ERRORS_DAILY_LIMIT", "1000001"},
		{"FATHOM_RETENTION_DAYS", "-1"},
		{"FATHOM_RETENTION_DAYS", "3651"},
	} {
		t.Run(tc.key+"="+tc.val, func(t *testing.T) {
			t.Setenv(tc.key, tc.val)
			if _, err := LoadFromEnv(); err == nil {
				t.Fatalf("expected error for %s=%q", tc.key, tc.val)
			}
		})
	}
}

func TestLoadFromEnvAppSecretValidationWithDatabaseURL(t *testing.T) {
	t.Setenv("FATHOM_DATABASE_URL", "postgres://fathom:pw@localhost:5432/fathom?sslmode=disable")

	badSecrets := []string{
		"",
		"   ",
		"short-secret",
		"change-me",
		"changeme",
		"dev",
		"secret",
		"test-secret",
		"replace-with-64-hex-characters",
		"replace-with-64-hex-characters-padded",
		"fathom-dev-secret-0123456789abcdef0123",
		"change-me-0123456789abcdef0123456789ab",
	}
	for _, s := range badSecrets {
		t.Run("reject_"+s, func(t *testing.T) {
			t.Setenv("FATHOM_APP_SECRET", s)
			if _, err := LoadFromEnv(); err == nil {
				t.Fatalf("expected error for insecure FATHOM_APP_SECRET=%q", s)
			}
		})
	}

	t.Setenv("FATHOM_APP_SECRET", "9b8a7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b")
	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("expected valid 64-hex AppSecret to pass, got %v", err)
	}
	if cfg.AppSecret == "" {
		t.Fatal("expected populated AppSecret")
	}
}

func TestResolveGeoPathFallback(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "data", "GeoLite2-City.mmdb")
	bundled := filepath.Join(dir, "share", "GeoLite2-City.mmdb")
	if err := os.MkdirAll(filepath.Dir(bundled), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(bundled, []byte("stub"), 0o644); err != nil {
		t.Fatalf("WriteFile bundled: %v", err)
	}

	candidates := []string{primary, bundled}

	// Empty env auto-discovers bundled when primary is absent.
	if got := resolveGeoPath("", candidates); got != bundled {
		t.Fatalf("auto-discover = %q, want %q", got, bundled)
	}

	// Explicit compose default (/data/geo/...) falls back to bundled when /data/geo/... does not exist.
	if got := resolveGeoPath(primary, candidates); got != bundled {
		t.Fatalf("compose default fallback = %q, want %q", got, bundled)
	}

	// Custom non-default path is preserved even if missing.
	custom := filepath.Join(dir, "custom.mmdb")
	if got := resolveGeoPath(custom, candidates); got != custom {
		t.Fatalf("custom path = %q, want %q", got, custom)
	}

	// When primary exists, primary wins over bundled.
	if err := os.MkdirAll(filepath.Dir(primary), 0o755); err != nil {
		t.Fatalf("MkdirAll primary: %v", err)
	}
	if err := os.WriteFile(primary, []byte("override"), 0o644); err != nil {
		t.Fatalf("WriteFile primary: %v", err)
	}
	if got := resolveGeoPath("", candidates); got != primary {
		t.Fatalf("auto-discover with primary present = %q, want %q", got, primary)
	}
	if got := resolveGeoPath(primary, candidates); got != primary {
		t.Fatalf("explicit primary present = %q, want %q", got, primary)
	}

	// Neither file exists -> empty string on auto-discovery.
	if got := resolveGeoPath("", []string{filepath.Join(dir, "missing1"), filepath.Join(dir, "missing2")}); got != "" {
		t.Fatalf("expected empty when no candidate exists, got %q", got)
	}
}
