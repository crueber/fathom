// Package detect provides fast, single-pass request detection for bots, client IPs,
// blocklists, geolocation/ASN lookups, and user-agent parsing.
package detect

// botSubstrings contains lowercase ASCII substrings matched case-insensitively
// against incoming User-Agent headers.
var botSubstrings = []string{
	// Search crawlers
	"googlebot",
	"bingbot",
	"yandexbot",
	"baiduspider",
	"duckduckbot",
	"applebot",
	"slurp",
	"sogou",
	"petalbot",
	"ahrefsbot",
	"semrushbot",
	"mj12bot",
	"dotbot",
	"adsbot-google",
	"mediapartners-google",
	"feedfetcher-google",
	"bingpreview",
	"amazonbot",
	"google-cloudvertexbot",
	"dataforseobot",

	// AI / LLM crawlers
	"gptbot",
	"chatgpt-user",
	"claudebot",
	"anthropic-ai",
	"perplexitybot",
	"bytespider",
	"ccbot",
	"oai-searchbot",
	"claude-web",
	"google-extended",
	"meta-externalagent",

	// Social / preview fetchers
	"facebookexternalhit",
	"twitterbot",
	"linkedinbot",
	"slackbot",
	"discordbot",
	"telegrambot",
	"whatsapp",

	// Monitors, CLI tools, and headless browsers
	"uptimerobot",
	"pingdom",
	"statuscake",
	"kube-probe",
	"healthcheck",
	"curl/",
	"wget/",
	"python-requests",
	"python-urllib",
	"go-http-client",
	"axios/",
	"node-fetch",
	"headlesschrome",
	"phantomjs",
	"playwright",
	"puppeteer",
	"selenium",
	"lighthouse",
}

// botTokens contains generic standalone tokens checked on non-alphanumeric boundaries.
var botTokens = []string{
	"bot",
	"spider",
	"crawler",
}

// IsBot reports whether ua matches a known crawler, AI scraper, social fetcher,
// monitor, CLI client, headless browser, or generic bot/spider/crawler token.
func IsBot(ua string) bool {
	if ua == "" {
		return false
	}

	for _, sub := range botSubstrings {
		if containsFold(ua, sub) {
			return true
		}
	}

	for _, tok := range botTokens {
		if containsTokenFold(ua, tok) {
			return true
		}
	}

	return false
}

// containsFold reports whether lowerSub (which must be lowercase ASCII) occurs
// anywhere inside s using ASCII case-insensitive comparison.
func containsFold(s, lowerSub string) bool {
	n := len(lowerSub)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}

	first := lowerSub[0]
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		if asciiLower(s[i]) != first {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			if asciiLower(s[i+j]) != lowerSub[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// containsTokenFold reports whether lowerToken (lowercase ASCII) occurs inside s
// bounded on both sides by start/end of string or a non-alphanumeric ASCII byte.
func containsTokenFold(s, lowerToken string) bool {
	n := len(lowerToken)
	if n == 0 {
		return false
	}
	if len(s) < n {
		return false
	}

	first := lowerToken[0]
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		if asciiLower(s[i]) != first {
			continue
		}
		if i > 0 && isASCIIAlphaNum(s[i-1]) {
			continue
		}
		if i+n < len(s) && isASCIIAlphaNum(s[i+n]) {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			if asciiLower(s[i+j]) != lowerToken[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}
