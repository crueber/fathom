package detect

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/crueber/fathom/internal/config"
)

func TestIsBot(t *testing.T) {
	bots := []struct {
		name string
		ua   string
	}{
		// Search crawlers
		{"googlebot", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"},
		{"bingbot", "Mozilla/5.0 (compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm)"},
		{"adsbot-google", "AdsBot-Google (+http://www.google.com/adsbot.html)"},
		{"amazonbot", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_10_1) AppleWebKit/600.2.5 (KHTML, like Gecko) Version/8.0.2 Safari/600.2.5 (Amazonbot/0.1; +https://developer.amazon.com/support/amazonbot)"},
		{"google-cloudvertexbot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; Google-CloudVertexBot/1.0)"},
		{"dataforseobot", "Mozilla/5.0 (compatible; DataForSeoBot/1.0; +https://dataforseo.com/dataforseo-bot)"},
		{"yandexbot", "Mozilla/5.0 (compatible; YandexBot/3.0; +http://yandex.com/bots)"},
		{"baiduspider", "Mozilla/5.0 (compatible; Baiduspider/2.0; +http://www.baidu.com/search/spider.html)"},
		{"duckduckbot", "DuckDuckBot/1.0; (+http://duckduckgo.com/duckduckbot.html)"},
		{"applebot", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/13.1.1 Safari/605.1.15 (Applebot/0.1; +http://www.apple.com/go/applebot)"},
		{"slurp", "Mozilla/5.0 (compatible; Yahoo! Slurp; http://help.yahoo.com/help/us/ysearch/slurp)"},
		{"sogou", "Sogou web spider/4.0(+http://www.sogou.com/docs/help/webmasters.htm#07)"},

		// AI / LLM crawlers
		{"gptbot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; GPTBot/1.0; +https://openai.com/gptbot)"},
		{"chatgpt-user", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; ChatGPT-User/1.0; +https://openai.com/bot)"},
		{"claudebot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; ClaudeBot/1.0; +claudebot@anthropic.com)"},
		{"anthropic-ai", "anthropic-ai"},
		{"perplexitybot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; PerplexityBot/1.0; +https://perplexity.ai/perplexitybot)"},
		{"bytespider", "Mozilla/5.0 (Linux; Android 5.0) AppleWebKit/537.36 (KHTML, like Gecko) Mobile Safari/537.36 (compatible; Bytespider; spider-feedback@bytedance.com)"},
		{"ccbot", "CCBot/2.0 (https://commoncrawl.org/faq/)"},

		// Social / preview fetchers
		{"facebookexternalhit", "facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)"},
		{"twitterbot", "Twitterbot/1.0"},
		{"linkedinbot", "LinkedInBot/1.0 (compatible; Mozilla/5.0; Apache-HttpClient +http://www.linkedin.com)"},
		{"slackbot", "Slackbot-LinkExpanding 1.0 (+https://api.slack.com/robots)"},
		{"discordbot", "Mozilla/5.0 (compatible; Discordbot/2.0; +https://discordapp.com)"},
		{"telegrambot", "TelegramBot (like TwitterBot)"},
		{"whatsapp", "WhatsApp/2.23.20.0 A"},

		// Monitors, CLI, and headless browsers
		{"uptimerobot", "Mozilla/5.0+(compatible; UptimeRobot/2.0; http://www.uptimerobot.com/)"},
		{"pingdom", "Pingdom.com_bot_version_1.4_(http://www.pingdom.com/)"},
		{"statuscake", "Mozilla/5.0 (Windows NT 6.2; WOW64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/27.0.1453.94 Safari/537.36 StatusCake"},
		{"kube-probe", "kube-probe/1.28"},
		{"healthcheck", "Custom-HealthCheck/1.0"},
		{"curl", "curl/8.5.0"},
		{"wget", "Wget/1.21.4"},
		{"python-requests", "python-requests/2.31.0"},
		{"python-urllib", "Python-urllib/3.12"},
		{"go-http-client", "Go-http-client/2.0"},
		{"axios", "axios/1.6.7"},
		{"node-fetch", "node-fetch/1.0 (+https://github.com/bitinn/node-fetch)"},
		{"headlesschrome", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/120.0.0.0 Safari/537.36"},
		{"phantomjs", "Mozilla/5.0 (Unknown; Linux x86_64) AppleWebKit/538.1 (KHTML, like Gecko) PhantomJS/2.1.1 Safari/538.1"},
		{"playwright", "Mozilla/5.0 Playwright/1.41.0"},
		{"puppeteer", "Mozilla/5.0 Puppeteer/21.0.0"},
		{"selenium", "Mozilla/5.0 Selenium/4.17.0"},
		{"lighthouse", "Mozilla/5.0 (Linux; Android 11; moto g power (2022)) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/119.0.0.0 Mobile Safari/537.36 Chrome-Lighthouse"},

		// Generic tokens (case-insensitive)
		{"generic bot token", "Mozilla/5.0 (compatible; Acme-Bot/1.0)"},
		{"generic spider token", "Feed Spider/2.0"},
		{"generic crawler token", "custom_crawler/0.9"},
		{"bot after non-bot word", "About My Bot/1.0"},
	}

	for _, tc := range bots {
		if !IsBot(tc.ua) {
			t.Errorf("IsBot(%s) = false, want true; ua=%q", tc.name, tc.ua)
		}
	}

	browsers := []struct {
		name string
		ua   string
	}{
		{"empty", ""},
		{"windows chrome", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36"},
		{"windows edge", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36 Edg/121.0.0.0"},
		{"windows firefox", "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:122.0) Gecko/20100101 Firefox/122.0"},
		{"macos safari", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Safari/605.1.15"},
		{"ios safari", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Mobile/15E148 Safari/604.1"},
		{"android chrome", "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Mobile Safari/537.36"},
		{"android cubot phone", "Mozilla/5.0 (Linux; Android 11; CUBOT KINGKONG 5) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36"},
	}

	for _, tc := range browsers {
		if IsBot(tc.ua) {
			t.Errorf("IsBot(%s) = true, want false; ua=%q", tc.name, tc.ua)
		}
	}
}

func TestExtractIPTrustedProxies(t *testing.T) {
	trusted, err := ParseTrustedProxies([]string{"10.0.0.0/8", "loopback", "2001:db8:1::/48"})
	if err != nil {
		t.Fatalf("ParseTrustedProxies failed: %v", err)
	}

	t.Run("right-to-left XFF skips trusted proxies and ignores left spoofed IP", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/send", nil)
		req.RemoteAddr = "10.0.0.5:51234"
		req.Header.Set("X-Forwarded-For", "198.51.100.99, 203.0.113.45, 10.0.0.2, 127.0.0.1")

		if got := ExtractIP(req, "", trusted); got != "203.0.113.45" {
			t.Fatalf("ExtractIP = %q, want %q", got, "203.0.113.45")
		}
	})

	t.Run("untrusted RemoteAddr ignores XFF and X-Real-IP", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/send", nil)
		req.RemoteAddr = "198.51.100.77:4321"
		req.Header.Set("X-Forwarded-For", "203.0.113.1")
		req.Header.Set("X-Real-IP", "203.0.113.2")

		if got := ExtractIP(req, "", trusted); got != "198.51.100.77" {
			t.Fatalf("ExtractIP = %q, want %q", got, "198.51.100.77")
		}
	})

	t.Run("fallback to X-Real-IP and Forwarded when remote is trusted", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/send", nil)
		req.RemoteAddr = "127.0.0.1:8080"
		req.Header.Set("X-Real-IP", "203.0.113.88")

		if got := ExtractIP(req, "", trusted); got != "203.0.113.88" {
			t.Fatalf("ExtractIP X-Real-IP = %q, want %q", got, "203.0.113.88")
		}

		req2 := httptest.NewRequest(http.MethodPost, "/api/send", nil)
		req2.RemoteAddr = "[2001:db8:1::10]:443"
		req2.Header.Set("Forwarded", `for=198.51.100.5, for="[2001:db8:2::42]:1234";proto=https, for=10.0.0.9`)

		if got := ExtractIP(req2, "", trusted); got != "2001:db8:2::42" {
			t.Fatalf("ExtractIP Forwarded = %q, want %q", got, "2001:db8:2::42")
		}
	})

	t.Run("empty trustedProxies returns RemoteAddr", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/send", nil)
		req.RemoteAddr = "203.0.113.10:9000"
		req.Header.Set("X-Forwarded-For", "198.51.100.1")

		if got := ExtractIP(req, "", nil); got != "203.0.113.10" {
			t.Fatalf("ExtractIP = %q, want %q", got, "203.0.113.10")
		}
	})

	t.Run("customHeader extracts first valid IP only from trusted proxy", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/send", nil)
		req.RemoteAddr = "10.0.0.5:9000"
		req.Header.Set("CF-Connecting-IP", "203.0.113.77, 10.0.0.1")

		if got := ExtractIP(req, "CF-Connecting-IP", trusted); got != "203.0.113.77" {
			t.Fatalf("ExtractIP customHeader from trusted proxy = %q, want %q", got, "203.0.113.77")
		}
	})

	t.Run("untrusted RemoteAddr cannot spoof customHeader", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/send", nil)
		req.RemoteAddr = "198.51.100.10:9000"
		req.Header.Set("CF-Connecting-IP", "203.0.113.77")

		if got := ExtractIP(req, "CF-Connecting-IP", trusted); got != "198.51.100.10" {
			t.Fatalf("ExtractIP untrusted customHeader = %q, want %q", got, "198.51.100.10")
		}
		if got := ExtractIP(req, "CF-Connecting-IP", nil); got != "198.51.100.10" {
			t.Fatalf("ExtractIP nil trustedProxies customHeader = %q, want %q", got, "198.51.100.10")
		}
	})

	t.Run("invalid trusted proxy returns error", func(t *testing.T) {
		if _, err := ParseTrustedProxies([]string{"not-an-ip"}); err == nil {
			t.Fatal("expected error for invalid trusted proxy")
		}
	})
}

func TestBlocklist(t *testing.T) {
	bl, err := NewBlocklist(
		[]string{"203.0.113.10", "198.51.100.0/24", "2001:db8:abcd::/48", "2001:db8::1"},
		[]uint{13335, 15169},
	)
	if err != nil {
		t.Fatalf("NewBlocklist failed: %v", err)
	}

	if !bl.IsBlockedIP("203.0.113.10") {
		t.Error("expected exact IPv4 match to be blocked")
	}
	if !bl.IsBlockedIP("::ffff:203.0.113.10") {
		t.Error("expected IPv4-mapped IPv6 match to be blocked")
	}
	if !bl.IsBlockedIP("198.51.100.42:8080") {
		t.Error("expected CIDR IPv4 match with port to be blocked")
	}
	if !bl.IsBlockedIP("2001:db8:abcd::1234") {
		t.Error("expected CIDR IPv6 match to be blocked")
	}
	if !bl.IsBlockedIP("2001:db8::1") {
		t.Error("expected exact IPv6 match to be blocked")
	}
	if bl.IsBlockedIP("203.0.113.11") {
		t.Error("did not expect unblocked IPv4 to be blocked")
	}
	if bl.IsBlockedIP("invalid-ip") {
		t.Error("did not expect invalid IP to be blocked")
	}

	if !bl.IsBlockedASN(13335) || !bl.IsBlockedASN(15169) {
		t.Error("expected configured ASNs to be blocked")
	}
	if bl.IsBlockedASN(0) || bl.IsBlockedASN(64512) {
		t.Error("did not expect unconfigured or zero ASN to be blocked")
	}

	if _, err := NewBlocklist([]string{"bad/cidr/here"}, nil); err == nil {
		t.Fatal("expected error for invalid ignore CIDR")
	}
}

func TestGeoCDNAndMissingMMDB(t *testing.T) {
	missingCity := filepath.Join(t.TempDir(), "missing-city.mmdb")
	missingASN := filepath.Join(t.TempDir(), "missing-asn.mmdb")

	geo, err := NewGeo(missingCity, missingASN)
	if err != nil {
		t.Fatalf("NewGeo with missing files failed: %v", err)
	}
	defer func() {
		if err := geo.Close(); err != nil {
			t.Errorf("Geo.Close failed: %v", err)
		}
	}()

	// Missing MMDB without CDN headers is a safe no-op.
	req := httptest.NewRequest(http.MethodPost, "/api/send", nil)
	if got := geo.LookupLocation(req, "203.0.113.5", true); got != (GeoInfo{}) {
		t.Fatalf("expected empty GeoInfo when MMDB missing and no CDN headers, got %+v", got)
	}

	// Cloudflare headers when trustCDNHeaders == true.
	reqCF := httptest.NewRequest(http.MethodPost, "/api/send", nil)
	reqCF.Header.Set("cf-ipcountry", "us")
	reqCF.Header.Set("cf-region-code", "CA")
	reqCF.Header.Set("cf-ipcity", "San%20Francisco")

	got := geo.LookupLocation(reqCF, "203.0.113.5", true)
	if got.Country != "US" || got.Region != "US-CA" || got.City != "San Francisco" {
		t.Fatalf("unexpected Cloudflare GeoInfo: %+v", got)
	}

	// Skip CDN headers when trustCDNHeaders == false.
	if got := geo.LookupLocation(reqCF, "203.0.113.5", false); got != (GeoInfo{}) {
		t.Fatalf("expected empty GeoInfo when trustCDNHeaders=false, got %+v", got)
	}

	// Ignore XX and T1 country headers and fall through to next provider.
	reqSpecial := httptest.NewRequest(http.MethodPost, "/api/send", nil)
	reqSpecial.Header.Set("cf-ipcountry", "XX")
	reqSpecial.Header.Set("x-vercel-ip-country", "T1")
	reqSpecial.Header.Set("cloudfront-viewer-country", "DE")
	reqSpecial.Header.Set("cloudfront-viewer-country-region", "BE")
	reqSpecial.Header.Set("cloudfront-viewer-city", "Berlin")

	got = geo.LookupLocation(reqSpecial, "203.0.113.5", true)
	if got.Country != "DE" || got.Region != "DE-BE" || got.City != "Berlin" {
		t.Fatalf("unexpected CloudFront fallback GeoInfo: %+v", got)
	}

	// Trusted CDN headers resolve even when ipStr is local/private/empty (e.g. Cloudflare Tunnel).
	for _, localIP := range []string{"", "127.0.0.1", "10.0.0.5", "192.168.1.10", "::1"} {
		got := geo.LookupLocation(reqCF, localIP, true)
		if got.Country != "US" || got.Region != "US-CA" || got.City != "San Francisco" || got.ASN != 0 {
			t.Fatalf("expected CDN GeoInfo for trusted proxy local IP %q, got %+v", localIP, got)
		}
	}

	// Local/private/invalid IPs return empty when CDN headers are untrusted or absent.
	for _, localIP := range []string{"", "invalid", "127.0.0.1", "10.0.0.5", "192.168.1.10", "169.254.1.1", "::1", "fe80::1"} {
		if got := geo.LookupLocation(reqCF, localIP, false); got != (GeoInfo{}) {
			t.Fatalf("expected empty GeoInfo when trustCDNHeaders=false for %q, got %+v", localIP, got)
		}
		if got := geo.LookupLocation(req, localIP, true); got != (GeoInfo{}) {
			t.Fatalf("expected empty GeoInfo without CDN headers for %q, got %+v", localIP, got)
		}
	}

	// Empty path Geo also works cleanly.
	emptyGeo, err := NewGeo("", "")
	if err != nil {
		t.Fatalf("NewGeo empty paths failed: %v", err)
	}
	if err := emptyGeo.Close(); err != nil {
		t.Fatalf("emptyGeo.Close failed: %v", err)
	}

	// Corrupt non-empty file returns an error.
	corruptPath := filepath.Join(t.TempDir(), "corrupt.mmdb")
	if err := os.WriteFile(corruptPath, []byte("not-a-valid-mmdb"), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if _, err := NewGeo(corruptPath, ""); err == nil {
		t.Fatal("expected error when opening corrupt MMDB file")
	}
}

func TestParseUA(t *testing.T) {
	cases := []struct {
		name   string
		ua     string
		screen string
		want   UAInfo
	}{
		{
			name:   "windows chrome desktop",
			ua:     "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36",
			screen: "2560x1440",
			want:   UAInfo{Browser: "chrome", OS: "Windows 10", Device: "desktop"},
		},
		{
			name:   "windows chrome laptop",
			ua:     "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36",
			screen: "1440x900",
			want:   UAInfo{Browser: "chrome", OS: "Windows 10", Device: "laptop"},
		},
		{
			name: "windows edge chromium",
			ua:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36 Edg/121.0.0.0",
			want: UAInfo{Browser: "edge-chromium", OS: "Windows 10", Device: "desktop"},
		},
		{
			name: "macos safari",
			ua:   "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Safari/605.1.15",
			want: UAInfo{Browser: "safari", OS: "Mac OS", Device: "desktop"},
		},
		{
			name: "ios safari",
			ua:   "Mozilla/5.0 (iPhone; CPU iPhone OS 17_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Mobile/15E148 Safari/604.1",
			want: UAInfo{Browser: "safari", OS: "iOS", Device: "mobile"},
		},
		{
			name: "ios chrome",
			ua:   "Mozilla/5.0 (iPhone; CPU iPhone OS 17_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/121.0.6167.138 Mobile/15E148 Safari/604.1",
			want: UAInfo{Browser: "crios", OS: "iOS", Device: "mobile"},
		},
		{
			name: "ios firefox",
			ua:   "Mozilla/5.0 (iPhone; CPU iPhone OS 17_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) FxiOS/122.0 Mobile/15E148 Safari/605.1.15",
			want: UAInfo{Browser: "fxios", OS: "iOS", Device: "mobile"},
		},
		{
			name: "ios webview",
			ua:   "Mozilla/5.0 (iPhone; CPU iPhone OS 17_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148",
			want: UAInfo{Browser: "ios-webview", OS: "iOS", Device: "mobile"},
		},
		{
			name: "android mobile chrome",
			ua:   "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Mobile Safari/537.36",
			want: UAInfo{Browser: "chrome", OS: "Android OS", Device: "mobile"},
		},
		{
			name: "android mobile samsung",
			ua:   "Mozilla/5.0 (Linux; Android 14; SM-S918B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/23.0 Chrome/115.0.0.0 Mobile Safari/537.36",
			want: UAInfo{Browser: "samsung", OS: "Android OS", Device: "mobile"},
		},
		{
			name: "android mobile opera",
			ua:   "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Mobile Safari/537.36 OPR/80.0.0.0",
			want: UAInfo{Browser: "opera", OS: "Android OS", Device: "mobile"},
		},
		{
			name:   "ipad tablet",
			ua:     "Mozilla/5.0 (iPad; CPU OS 17_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Mobile/15E148 Safari/604.1",
			screen: "1024x768",
			want:   UAInfo{Browser: "safari", OS: "iOS", Device: "tablet"},
		},
		{
			name: "android tablet",
			ua:   "Mozilla/5.0 (Linux; Android 13; SM-X710) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36",
			want: UAInfo{Browser: "chrome", OS: "Android OS", Device: "tablet"},
		},
		{
			name: "chrome os",
			ua:   "Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36",
			want: UAInfo{Browser: "chrome", OS: "Chrome OS", Device: "desktop"},
		},
		{
			name: "linux firefox",
			ua:   "Mozilla/5.0 (X11; Linux x86_64; rv:122.0) Gecko/20100101 Firefox/122.0",
			want: UAInfo{Browser: "firefox", OS: "Linux", Device: "desktop"},
		},
		{
			name: "ie 11",
			ua:   "Mozilla/5.0 (Windows NT 10.0; WOW64; Trident/7.0; rv:11.0) like Gecko",
			want: UAInfo{Browser: "ie", OS: "Windows 10", Device: "desktop"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseUA(tc.ua, tc.screen)
			if got != tc.want {
				t.Fatalf("ParseUA = %+v, want %+v", got, tc.want)
			}
			if len([]rune(got.Browser)) > maxUAFieldRunes || len([]rune(got.OS)) > maxUAFieldRunes {
				t.Fatalf("UA field exceeded max length: %+v", got)
			}
		})
	}
}

func TestDetectorIntegration(t *testing.T) {
	cfg := config.Config{
		TrustedProxies:  []string{"10.0.0.0/8"},
		IgnoreIPs:       []string{"198.51.100.0/24"},
		IgnoreASNs:      []uint{64500},
		DisableBotCheck: false,
	}

	det, err := New(cfg)
	if err != nil {
		t.Fatalf("New(cfg) failed: %v", err)
	}
	defer func() {
		if err := det.Close(); err != nil {
			t.Errorf("det.Close failed: %v", err)
		}
	}()

	req := httptest.NewRequest(http.MethodPost, "/api/send", nil)
	req.RemoteAddr = "10.0.0.4:5555"
	req.Header.Set("X-Forwarded-For", "198.51.100.12")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Safari/605.1.15")
	req.Header.Set("cf-ipcountry", "US")
	req.Header.Set("cf-region-code", "NY")
	req.Header.Set("cf-ipcity", "New York")

	info := det.Inspect(req, "", "", "1440x900")
	if info.IP != "198.51.100.12" {
		t.Errorf("IP = %q, want 198.51.100.12", info.IP)
	}
	if !info.Blocked {
		t.Error("expected Blocked = true for 198.51.100.12")
	}
	if info.IsBot {
		t.Error("expected IsBot = false for Safari")
	}
	if info.Browser != "safari" || info.OS != "Mac OS" || info.Device != "laptop" {
		t.Errorf("unexpected UA info: %+v", info)
	}
	if info.Geo.Country != "US" || info.Geo.Region != "US-NY" || info.Geo.City != "New York" {
		t.Errorf("unexpected Geo info: %+v", info.Geo)
	}

	// Untrusted RemoteAddr ignores CDN geo headers in Inspect.
	untrustedReq := httptest.NewRequest(http.MethodPost, "/api/send", nil)
	untrustedReq.RemoteAddr = "198.51.100.77:5555"
	untrustedReq.Header.Set("cf-ipcountry", "US")
	untrustedInfo := det.Inspect(untrustedReq, "", "", "")
	if untrustedInfo.Geo != (GeoInfo{}) {
		t.Errorf("expected empty Geo for untrusted RemoteAddr, got %+v", untrustedInfo.Geo)
	}
	if !det.IsTrustedProxy(req) || det.IsTrustedProxy(untrustedReq) || det.TrustedProxyCount() == 0 {
		t.Errorf("unexpected trusted proxy helper results: trusted=%v untrusted=%v count=%d",
			det.IsTrustedProxy(req), det.IsTrustedProxy(untrustedReq), det.TrustedProxyCount())
	}

	// Payload IP override disables CDN header trust.
	overrideInfo := det.Inspect(req, "203.0.113.55", "", "")
	if overrideInfo.IP != "203.0.113.55" || overrideInfo.Blocked || overrideInfo.Geo != (GeoInfo{}) {
		t.Errorf("unexpected override Inspect result: %+v", overrideInfo)
	}

	// DisableBotCheck suppresses bot flagging.
	cfg.DisableBotCheck = true
	detNoBot, err := New(cfg)
	if err != nil {
		t.Fatalf("New(cfg) failed: %v", err)
	}
	defer detNoBot.Close()

	if detNoBot.IsBot("Googlebot/2.1") {
		t.Error("expected DisableBotCheck=true to disable bot detection")
	}
}

func TestDetectorGeoDatabaseLoadedHelpers(t *testing.T) {
	var nilGeo *Geo
	if nilGeo.HasCity() || nilGeo.HasASN() {
		t.Fatal("expected nil Geo HasCity/HasASN to be false")
	}

	var nilDetector *Detector
	if nilDetector.HasGeoCity() || nilDetector.HasGeoASN() {
		t.Fatal("expected nil Detector HasGeoCity/HasGeoASN to be false")
	}

	det, err := New(config.Config{})
	if err != nil {
		t.Fatalf("New(empty config) failed: %v", err)
	}
	defer func() {
		if err := det.Close(); err != nil {
			t.Errorf("det.Close failed: %v", err)
		}
	}()

	if det.HasGeoCity() || det.HasGeoASN() {
		t.Fatalf("expected HasGeoCity=%v HasGeoASN=%v to both be false when MMDB paths are empty",
			det.HasGeoCity(), det.HasGeoASN())
	}
}
