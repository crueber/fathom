package store

import "strings"

// ChannelIDs lists all 15 canonical Umami v3.5.1 acquisition channel identifiers.
var ChannelIDs = []string{
	"direct",
	"paidAds",
	"referral",
	"affiliate",
	"sms",
	"llm",
	"organicSearch",
	"paidSearch",
	"organicSocial",
	"paidSocial",
	"email",
	"organicShopping",
	"paidShopping",
	"organicVideo",
	"paidVideo",
}

// GroupedDomain maps matching referrer domain substrings to a canonical grouped domain.
type GroupedDomain struct {
	Name   string
	Domain string
	Match  []string
}

// GroupedDomains contains the 17 Umami v3.5.1 grouped referrer domain rules.
var GroupedDomains = []GroupedDomain{
	{Name: "Baidu", Domain: "baidu.com", Match: []string{"baidu."}},
	{Name: "Bing", Domain: "bing.com", Match: []string{"bing."}},
	{Name: "Brave", Domain: "brave.com", Match: []string{"brave."}},
	{Name: "ChatGPT", Domain: "chatgpt.com", Match: []string{"chatgpt."}},
	{Name: "DuckDuckGo", Domain: "duckduckgo.com", Match: []string{"duckduckgo."}},
	{Name: "Facebook", Domain: "facebook.com", Match: []string{"facebook."}},
	{Name: "GitHub", Domain: "github.com", Match: []string{"github."}},
	{Name: "Google", Domain: "google.com", Match: []string{"google."}},
	{Name: "Hacker News", Domain: "news.ycombinator.com", Match: []string{"news.ycombinator.com"}},
	{Name: "Instagram", Domain: "instagram.com", Match: []string{"instagram.", "ig.com"}},
	{Name: "LinkedIn", Domain: "linkedin.com", Match: []string{"linkedin."}},
	{Name: "Pinterest", Domain: "pinterest.com", Match: []string{"pinterest."}},
	{Name: "Reddit", Domain: "reddit.com", Match: []string{"reddit."}},
	{Name: "Snapchat", Domain: "snapchat.com", Match: []string{"snapchat."}},
	{Name: "Twitter", Domain: "twitter.com", Match: []string{"twitter.", "t.co", "x.com"}},
	{Name: "Yahoo", Domain: "yahoo.com", Match: []string{"yahoo."}},
	{Name: "Yandex", Domain: "yandex.ru", Match: []string{"yandex."}},
}

// PaidAdParams lists URL query substrings that classify traffic as paidAds.
var PaidAdParams = []string{
	"ad_id=",
	"aid=",
	"dclid=",
	"epik=",
	"gclid=",
	"li_fat_id=",
	"msclkid=",
	"ob_click_id=",
	"pc_id=",
	"rdt_cid=",
	"scid=",
	"ttclid=",
	"twclid=",
	"utm_medium=cpc",
	"utm_medium=paid",
	"utm_medium=paid_social",
	"utm_source=google",
}

// LLMDomains lists referrer domain substrings classified as llm.
var LLMDomains = []string{
	"chatgpt.com",
	"claude.ai",
	"copilot.microsoft.com",
	"gemini.google.com",
	"meta.ai",
	"perplexity.ai",
}

// SearchDomains lists referrer domain substrings classified as organic/paid search.
var SearchDomains = []string{
	"baidu.com",
	"bing.com",
	"duckduckgo.com",
	"ecosia.org",
	"google.",
	"msn.com",
	"search.brave.com",
	"yandex.",
}

// SocialDomains lists referrer domain substrings classified as organic/paid social.
var SocialDomains = []string{
	"bsky.app",
	"facebook.com",
	"fb.com",
	"ig.com",
	"instagram.com",
	"linkedin.",
	"news.ycombinator.com",
	"pinterest.",
	"reddit.",
	"snapchat.",
	"t.co",
	"threads.net",
	"tiktok.",
	"twitter.com",
	"x.com",
}

// EmailDomains lists referrer domain substrings classified as email.
var EmailDomains = []string{
	"gmail.",
	"hotmail.",
	"mail.yahoo.",
	"outlook.",
	"proton.me",
	"protonmail.",
}

// ShoppingDomains lists referrer domain substrings classified as organic/paid shopping.
var ShoppingDomains = []string{
	"alibaba.com",
	"aliexpress.com",
	"amazon.",
	"bestbuy.com",
	"ebay.com",
	"etsy.com",
	"newegg.com",
	"target.com",
	"walmart.com",
}

// VideoDomains lists referrer domain substrings classified as organic/paid video.
var VideoDomains = []string{
	"twitch.",
	"youtube.",
}

// ClassifyChannel classifies an event's acquisition channel using Umami v3.5.1 rules.
func ClassifyChannel(referrerDomain, urlQuery, utmMedium, utmSource, hostname string) string {
	ref := strings.ToLower(referrerDomain)
	query := strings.ToLower(urlQuery)
	med := strings.ToLower(utmMedium)
	src := strings.ToLower(utmSource)
	host := strings.TrimPrefix(strings.ToLower(hostname), "www.")

	prefix := "organic"
	if strings.HasPrefix(med, "p") ||
		strings.Contains(med, "ppc") ||
		strings.Contains(med, "retargeting") ||
		strings.Contains(med, "paid") {
		prefix = "paid"
	}

	switch {
	case ref == "" && query == "":
		return "direct"
	case containsAnySubstr(query, PaidAdParams):
		return "paidAds"
	case containsAnySubstr(med, []string{"referral", "app", "link"}):
		return "referral"
	case strings.Contains(med, "affiliate"):
		return "affiliate"
	case strings.Contains(med, "sms") || strings.Contains(src, "sms"):
		return "sms"
	case containsAnySubstr(ref, LLMDomains):
		return "llm"
	case containsAnySubstr(ref, SearchDomains) || strings.Contains(med, "organic"):
		return prefix + "Search"
	case containsAnySubstr(ref, SocialDomains):
		return prefix + "Social"
	case containsAnySubstr(ref, EmailDomains) || strings.Contains(med, "mail"):
		return "email"
	case containsAnySubstr(ref, ShoppingDomains) || strings.Contains(med, "shop"):
		return prefix + "Shopping"
	case containsAnySubstr(ref, VideoDomains) || strings.Contains(med, "video"):
		return prefix + "Video"
	case ref != "" && ref != host:
		return "referral"
	default:
		return "direct"
	}
}

// GroupDomain maps a referrer domain to its canonical Umami grouped domain or the normalized raw domain.
func GroupDomain(referrerDomain string) string {
	ref := strings.ToLower(strings.TrimSpace(referrerDomain))
	if ref == "" {
		return ""
	}
	for _, g := range GroupedDomains {
		if containsAnySubstr(ref, g.Match) {
			return g.Domain
		}
	}
	return ref
}

func containsAnySubstr(value string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(value, strings.ToLower(n)) {
			return true
		}
	}
	return false
}
