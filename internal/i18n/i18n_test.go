package i18n

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

var requiredPhase1Keys = []string{
	// Brand & preview
	"app.name", "app.tagline",
	// Auth & OIDC login
	"login.title", "login.subtitle", "login.ssoButton", "login.oidcOnlyNote",
	"login.errorDenied", "login.errorFailed", "login.errorUnconfigured", "auth.logout",
	// Navigation
	"nav.websites", "nav.pinned", "nav.teams", "nav.settings", "nav.profile",
	"nav.apiKeys", "nav.admin", "nav.adminSso", "nav.adminUsers", "nav.adminTeams",
	"nav.menu", "nav.collapse", "nav.switcherPlaceholder", "nav.switcherShortcut",
	"nav.noPinned", "nav.backToWebsites",
	// All Websites & Website detail
	"websites.title", "websites.subtitle", "websites.add", "websites.name",
	"websites.domain", "websites.ownerScope", "websites.personal", "websites.team",
	"websites.all", "websites.pinnedOnly", "websites.searchPlaceholder", "websites.empty",
	"websites.pin", "websites.unpin", "websites.open", "websites.delete",
	"websites.confirmDelete", "websites.trackerSnippet", "websites.phase2Note", "websites.role",
	"websites.trackingCodeTitle", "websites.trackingCodeHelp", "websites.copySnippet",
	"websites.copied", "websites.editTitle", "websites.saveChanges", "websites.updatedNotice",
	"websites.resetTitle", "websites.resetHelp", "websites.resetButton", "websites.confirmReset",
	"websites.resetNotice", "websites.transferTitle", "websites.transferHelp",
	"websites.transferTarget", "websites.transferButton", "websites.transferredNotice",
	"websites.personalAccount",
	// Teams
	"teams.title", "teams.subtitle", "teams.create", "teams.join", "teams.name",
	"teams.accessCode", "teams.rotateCode", "teams.members", "teams.addMember",
	"teams.username", "teams.role", "teams.sourceOidc", "teams.sourceLocal",
	"teams.oidcManagedHint", "teams.remove", "teams.leave", "teams.delete",
	"teams.memberLabel", "teams.memberPlaceholder", "teams.memberSuggestions",
	"teams.memberSearching", "teams.memberNoMatches",
	// Settings / Profile & API Keys
	"profile.title", "profile.displayName", "profile.locale", "profile.theme",
	"profile.themeDark", "profile.themeLight", "profile.save", "profile.saved",
	"profile.oidcIdentity", "profile.issuer", "profile.subject", "profile.email",
	"profile.groups", "keys.title", "keys.subtitle", "keys.create", "keys.name",
	"keys.prefix", "keys.lastUsed", "keys.never", "keys.createdNotice", "keys.revoke",
	"keys.empty",
	// Admin SSO / Users / Teams
	"admin.sso.title", "admin.sso.subtitle", "admin.sso.redirectUri",
	"admin.sso.envOverrideNote", "admin.sso.issuer", "admin.sso.clientId",
	"admin.sso.clientSecret", "admin.sso.clientSecretHelp", "admin.sso.scopes",
	"admin.sso.claimsHeading", "admin.sso.emailClaim", "admin.sso.nameClaim",
	"admin.sso.usernameClaim", "admin.sso.groupsHeading", "admin.sso.groupsHelp",
	"admin.sso.groupsClaim", "admin.sso.adminGroup", "admin.sso.userGroup",
	"admin.sso.viewerGroup", "admin.sso.teamPrefix", "admin.sso.policyHeading",
	"admin.sso.requireGroup", "admin.sso.autoProvision", "admin.sso.save",
	"admin.sso.saved", "admin.users.title", "admin.users.status",
	"admin.users.active", "admin.users.inactive", "admin.users.toggleActive",
	"admin.users.lastLogin", "admin.teams.title",
	// Common & Errors
	"common.save", "common.cancel", "common.delete", "common.actions",
	"common.role", "common.created", "common.search", "common.all",
	"err.notFoundTitle", "err.notFoundMessage", "err.backHome",
	"err.forbidden", "err.validation",
}

var requiredPhase3Keys = []string{
	// View tabs
	"tabs.overview", "tabs.realtime", "tabs.segments", "tabs.annotations", "tabs.settings",
	// Date ranges & compare
	"analytics.range.24h", "analytics.range.7d", "analytics.range.30d", "analytics.range.90d",
	"analytics.compare.label", "analytics.compare.prev", "analytics.compare.yoy", "analytics.compare.off",
	"analytics.vsPrevious", "analytics.vsLastYear",
	// KPI cards
	"analytics.kpi.visitors", "analytics.kpi.visits", "analytics.kpi.pageviews",
	"analytics.kpi.bounceRate", "analytics.kpi.avgDuration", "analytics.kpi.activeNow",
	// Filters & chips
	"analytics.filter.add", "analytics.filter.reset", "analytics.filter.apply",
	"analytics.filter.field", "analytics.filter.operator", "analytics.filter.value",
	"analytics.filter.matchAll", "analytics.filter.matchAny", "analytics.filter.excludeBounce",
	"analytics.filter.segment", "analytics.filter.cohort", "analytics.filter.none",
	"analytics.filter.remove", "analytics.op.eq", "analytics.op.neq",
	"analytics.op.c", "analytics.op.dnc", "analytics.op.sw", "analytics.op.ew",
	"analytics.op.re", "analytics.op.nre", "analytics.op.s", "analytics.op.ns",
	"analytics.field.domain", "analytics.field.title", "analytics.field.query",
	"analytics.field.tag", "analytics.field.utmSource", "analytics.field.utmMedium",
	"analytics.field.utmCampaign", "analytics.field.utmContent", "analytics.field.utmTerm",
	"analytics.field.eventType", "analytics.field.region", "analytics.field.city",
	"analytics.field.distinctId",
	// Charts & map
	"analytics.chart.title", "analytics.chart.current", "analytics.chart.previous",
	"analytics.chart.pageviews", "analytics.chart.visitors", "analytics.chart.empty",
	"analytics.map.title", "analytics.map.low", "analytics.map.high", "analytics.map.clickToFilter",
	"analytics.map.silhouetteNote",
	// Breakdown tabs & table headers
	"analytics.breakdown.title", "analytics.breakdown.pages", "analytics.breakdown.entry",
	"analytics.breakdown.exit", "analytics.breakdown.referrers", "analytics.breakdown.channels",
	"analytics.breakdown.browsers", "analytics.breakdown.os", "analytics.breakdown.devices",
	"analytics.breakdown.countries", "analytics.breakdown.languages", "analytics.breakdown.screens",
	"analytics.breakdown.hostnames", "analytics.breakdown.events", "analytics.breakdown.utm",
	"analytics.table.name", "analytics.table.visitors", "analytics.table.views",
	"analytics.table.share", "analytics.table.empty",
	// All 15 Umami v3.5.1 channels
	"analytics.channel.direct", "analytics.channel.paidAds", "analytics.channel.referral",
	"analytics.channel.affiliate", "analytics.channel.sms", "analytics.channel.llm",
	"analytics.channel.organicSearch", "analytics.channel.paidSearch", "analytics.channel.organicSocial",
	"analytics.channel.paidSocial", "analytics.channel.email", "analytics.channel.organicShopping",
	"analytics.channel.paidShopping", "analytics.channel.organicVideo", "analytics.channel.paidVideo",
	// Export
	"analytics.export.zip", "analytics.export.hint",
	// Realtime
	"realtime.title", "realtime.activeNow", "realtime.last30m", "realtime.pause",
	"realtime.resume", "realtime.live", "realtime.paused", "realtime.feedTitle",
	"realtime.col.time", "realtime.col.type", "realtime.col.path", "realtime.col.country",
	"realtime.col.client", "realtime.type.session", "realtime.type.pageview", "realtime.type.event",
	"realtime.topPages", "realtime.topReferrers", "realtime.topCountries", "realtime.empty",
	"realtime.totals.views", "realtime.totals.visitors", "realtime.totals.events",
	"realtime.totals.countries",
	// Segments & Cohorts
	"segments.title", "segments.subtitle", "segments.createTitle", "segments.name",
	"segments.kind", "segments.kind.segment", "segments.kind.cohort", "segments.match",
	"segments.field", "segments.operator", "segments.value", "segments.actionType",
	"segments.actionType.path", "segments.actionType.event", "segments.actionValue",
	"segments.dateRange", "segments.create", "segments.apply", "segments.delete",
	"segments.confirmDelete", "segments.empty", "segments.cohortsTitle",
	"segments.cohortsEmpty", "segments.created", "segments.deleted",
	// Annotations
	"annotations.title", "annotations.subtitle", "annotations.createTitle", "annotations.date",
	"annotations.allDay", "annotations.note", "annotations.description", "annotations.create",
	"annotations.delete", "annotations.confirmDelete", "annotations.empty",
	"annotations.created", "annotations.deleted",
}

var requiredPhase4Keys = []string{
	// View tabs
	"tabs.events", "tabs.sessions",
	// Events view
	"events.title", "events.subtitle", "events.searchPlaceholder", "events.allTypes",
	"events.typePageview", "events.typeCustom", "events.kpi.total", "events.kpi.visitors",
	"events.kpi.visits", "events.kpi.unique", "events.seriesTitle", "events.propertiesTitle",
	"events.col.time", "events.col.type", "events.col.name", "events.col.path",
	"events.col.country", "events.col.client", "events.col.data", "events.empty",
	"events.hasData", "events.inspectData", "events.propertyStats", "events.pivotTitle",
	// Event/Session Data properties & pivots
	"data.properties", "data.fields", "data.values", "data.numericStats",
	"data.total", "data.average", "data.median", "data.min",
	"data.max", "data.propertyName", "data.dataType", "data.empty",
	// Sessions & Weekly heatmap
	"sessions.title", "sessions.subtitle", "sessions.searchPlaceholder", "sessions.kpi.visitors",
	"sessions.kpi.visits", "sessions.kpi.pageviews", "sessions.kpi.countries", "sessions.kpi.events",
	"sessions.weeklyTitle", "sessions.col.session", "sessions.col.distinctId", "sessions.col.client",
	"sessions.col.location", "sessions.col.visits", "sessions.col.views", "sessions.col.events",
	"sessions.col.lastSeen", "sessions.empty", "sessions.detailTitle", "sessions.backToSessions",
	"sessions.stitchedBadge", "sessions.identityCollision", "sessions.totalTime", "sessions.referrer",
	"sessions.timelineTitle", "sessions.propertiesTitle", "sessions.noProperties", "sessions.delete",
	"sessions.deleted", "sessions.confirmDelete",
	// Weekdays
	"weekday.sun", "weekday.mon", "weekday.tue", "weekday.wed",
	"weekday.thu", "weekday.fri", "weekday.sat",
}

var requiredPhase5Keys = []string{
	// View tab
	"tabs.reports",
	// Reports navigation & overview
	"reports.title", "reports.subtitle", "reports.funnels", "reports.goals",
	"reports.journeys", "reports.retention", "reports.breakdown", "reports.attribution",
	"reports.utm", "reports.revenue", "reports.performance",
	// Funnels
	"funnels.title", "funnels.create", "funnels.created", "funnels.name", "funnels.description",
	"funnels.window", "funnels.strict", "funnels.steps", "funnels.addStep",
	"funnels.stepType", "funnels.stepValue", "funnels.typePath", "funnels.typeEvent",
	"funnels.conversion", "funnels.dropoff", "funnels.remaining", "funnels.medianTime",
	"funnels.empty", "funnels.delete", "funnels.deleted", "funnels.confirmDelete",
	// Goals
	"goals.title", "goals.create", "goals.created", "goals.name", "goals.description",
	"goals.type", "goals.value", "goals.completions", "goals.conversionRate",
	"goals.visitors", "goals.medianTime", "goals.empty", "goals.delete", "goals.deleted",
	"goals.confirmDelete",
	// Journeys & Retention & Breakdown
	"journeys.title", "journeys.steps", "journeys.startStep", "journeys.endStep",
	"journeys.count", "journeys.empty",
	"retention.title", "retention.cohortDate", "retention.visitors", "retention.day",
	"retention.empty",
	"breakdown.title", "breakdown.fields", "breakdown.views", "breakdown.empty",
	// Attribution & UTM
	"attribution.title", "attribution.model", "attribution.firstClick", "attribution.lastClick",
	"attribution.step", "attribution.paidAds", "attribution.empty",
	"utm.title", "utm.source", "utm.medium", "utm.campaign",
	"utm.content", "utm.term", "utm.empty",
	// Revenue
	"revenue.title", "revenue.currency", "revenue.total", "revenue.average",
	"revenue.arpu", "revenue.transactions", "revenue.uniqueBuyers", "revenue.empty",
	// Performance / Core Web Vitals
	"performance.title", "performance.metric", "performance.good", "performance.needsImprovement",
	"performance.poor", "performance.p50", "performance.p75", "performance.p95",
	"performance.samples", "performance.empty",
}

var requiredPhase6Keys = []string{
	// Nav items
	"nav.dashboard", "nav.links", "nav.pixels", "nav.boards", "tabs.shares",
	// Dashboard
	"dashboard.title", "dashboard.subtitle", "dashboard.totalPageviews",
	"dashboard.totalVisitors", "dashboard.activeNow", "dashboard.activeWindow",
	"dashboard.allWorkspaces", "dashboard.linksCount",
	"dashboard.pixelsCount", "dashboard.boardsCount", "dashboard.portfolioTitle",
	"dashboard.customLayout", "dashboard.saveLayout", "dashboard.empty",
	// Links
	"links.title", "links.subtitle", "links.create", "links.name",
	"links.url", "links.slug", "links.ownerScope", "links.shortUrl",
	"links.destination", "links.clicks", "links.visitors", "links.openAnalytics",
	"links.copyUrl", "links.edit", "links.save", "links.delete",
	"links.confirmDelete", "links.created", "links.deleted", "links.empty",
	// Pixels
	"pixels.title", "pixels.subtitle", "pixels.create", "pixels.name",
	"pixels.slug", "pixels.ownerScope", "pixels.pixelUrl", "pixels.embedHtml",
	"pixels.hits", "pixels.visitors", "pixels.openAnalytics", "pixels.copyUrl",
	"pixels.edit", "pixels.save", "pixels.delete", "pixels.confirmDelete",
	"pixels.created", "pixels.deleted", "pixels.empty",
	// Boards
	"boards.title", "boards.subtitle", "boards.create", "boards.name",
	"boards.description", "boards.type", "boards.typeMixed", "boards.typeWebsite",
	"boards.typeLink", "boards.typePixel", "boards.clone", "boards.open",
	"boards.edit", "boards.save", "boards.delete", "boards.confirmDelete",
	"boards.addWidget", "boards.widgetType", "boards.widgetEntity", "boards.widgetTitle",
	"boards.noWidgets", "boards.created", "boards.cloned", "boards.deleted",
	"boards.empty",
	// Shares
	"shares.title", "shares.subtitle", "shares.create", "shares.name",
	"shares.slug", "shares.publicUrl", "shares.copyUrl", "shares.allowFilter",
	"shares.theme", "shares.themeAuto", "shares.themeDark", "shares.themeLight",
	"shares.sections", "shares.delete", "shares.confirmDelete", "shares.created",
	"shares.deleted", "shares.empty", "shares.publicBadge", "shares.boardEmpty",
	"shares.readOnlyNotice",
	// Review fixes (a11y, validation, roles, placeholders, errors)
	"nav.skipToContent", "analytics.range.label", "dashboard.layoutSaved",
	"roles.owner", "roles.admin", "roles.teamOwner", "roles.manager",
	"roles.member", "roles.viewOnly",
	"links.namePlaceholder", "links.urlPlaceholder", "links.slugPlaceholder",
	"pixels.namePlaceholder", "pixels.slugPlaceholder",
	"boards.namePlaceholder", "boards.descriptionPlaceholder",
	"shares.namePlaceholder", "shares.slugPlaceholder",
	"shares.linkNamePlaceholder", "shares.linkSlugPlaceholder",
	"shares.pixelNamePlaceholder", "shares.pixelSlugPlaceholder",
	"shares.boardNamePlaceholder", "shares.boardSlugPlaceholder",
	"err.fieldName", "err.fieldUrl", "err.fieldSlug", "err.fieldSlugConflict",
	"err.fieldTeam", "err.fieldBoardType", "err.fieldDescription",
	"err.fieldEntityTarget", "err.fieldLayout", "err.fieldTheme",
	"err.fieldSections", "err.payloadTooLargeTitle", "err.payloadTooLargeMessage",
	"err.rateLimitedTitle", "err.rateLimitedMessage", "err.tryAgain",
}

var requiredPhase7Keys = []string{
	// Navigation & Website subtabs
	"nav.replays", "nav.heatmaps", "nav.errors",
	"websites.tabs.replays", "websites.tabs.heatmaps", "websites.tabs.errors",
	"tabs.replays", "tabs.heatmaps", "tabs.errors",
	// Website Settings -> Session Recorder & Heatmaps
	"settings.recorder.title", "settings.recorder.description", "settings.recorder.enabled",
	"settings.recorder.replayEnabled", "settings.recorder.heatmapEnabled",
	"settings.recorder.replaySampleRate", "settings.recorder.replaySampleRateHelp",
	"settings.recorder.heatmapSampleRate", "settings.recorder.heatmapSampleRateHelp",
	"settings.recorder.maskLevel", "settings.recorder.maskStrict", "settings.recorder.maskBalanced",
	"settings.recorder.maskMinimal", "settings.recorder.maxDuration", "settings.recorder.maxDurationHelp",
	"settings.recorder.unitMinutes", "settings.recorder.unitSeconds",
	"settings.recorder.blockSelector", "settings.recorder.blockSelectorHelp",
	"settings.recorder.save", "settings.recorder.saved",
	"settings.recorder.snippetTitle", "settings.recorder.snippetHelp",
	"settings.recorder.copySnippet", "settings.recorder.copied",
	// Session Replays
	"replays.title", "replays.subtitle",
	"replays.col.replay", "replays.col.device", "replays.col.country", "replays.col.events",
	"replays.col.duration", "replays.col.captured", "replays.col.saved", "replays.col.actions",
	"replays.filter.all", "replays.filter.savedOnly", "replays.filter.device",
	"replays.filter.allDevices", "replays.filter.desktop", "replays.filter.mobile",
	"replays.filter.tablet", "replays.filter.apply", "replays.empty",
	"replays.player.title", "replays.player.play", "replays.player.pause",
	"replays.player.speed", "replays.player.speed1x", "replays.player.speed2x", "replays.player.speed4x",
	"replays.player.timeline", "replays.player.loading", "replays.player.backToList",
	"replays.saveModal.title", "replays.saveModal.name", "replays.saveModal.notes",
	"replays.saveModal.save", "replays.saveModal.unsave",
	"replays.savedBadge", "replays.savedNotice", "replays.unsavedNotice",
	"replays.delete", "replays.confirmDelete", "replays.deletedNotice",
	"replays.loadError", "replays.recorderDisabledNotice",
	"replays.label.duration", "replays.label.eventCount", "replays.label.eventsUnit",
	// Heatmaps
	"heatmaps.title", "heatmaps.subtitle", "heatmaps.pagePath", "heatmaps.selectPage",
	"heatmaps.mode.click", "heatmaps.mode.scroll",
	"heatmaps.device.label", "heatmaps.device.all", "heatmaps.device.desktop",
	"heatmaps.device.mobile", "heatmaps.device.tablet",
	"heatmaps.kpi.totalClicks", "heatmaps.kpi.scrollSessions", "heatmaps.kpi.avgScrollDepth",
	"heatmaps.scroll.title", "heatmaps.scroll.band0_25", "heatmaps.scroll.band25_50",
	"heatmaps.scroll.band50_75", "heatmaps.scroll.band75_100", "heatmaps.scroll.sessionsReached",
	"heatmaps.clicks.title", "heatmaps.col.selector", "heatmaps.col.coordinates",
	"heatmaps.col.viewport", "heatmaps.col.clicks", "heatmaps.empty",
	// Error Tracking
	"errors.title", "errors.subtitle",
	"errors.kpi.totalIssues", "errors.kpi.unresolved", "errors.kpi.resolved",
	"errors.kpi.ignored", "errors.kpi.totalEvents", "errors.kpi.affectedSessions",
	"errors.filter.status", "errors.status.all", "errors.status.unresolved",
	"errors.status.resolved", "errors.status.ignored", "errors.searchPlaceholder",
	"errors.col.issue", "errors.col.occurrences", "errors.col.firstSeen",
	"errors.col.lastSeen", "errors.col.status",
	"errors.detail.title", "errors.detail.backToList", "errors.detail.fingerprint",
	"errors.action.resolve", "errors.action.ignore", "errors.action.reopen", "errors.action.delete",
	"errors.confirmDelete",
	"errors.stack.title", "errors.stack.inAppBadge", "errors.stack.rawToggle",
	"errors.stack.parsedToggle", "errors.stack.empty",
	"errors.occurrences.title", "errors.occurrences.col.time", "errors.occurrences.col.path",
	"errors.occurrences.col.client", "errors.occurrences.col.country",
	"errors.occurrences.col.release", "errors.occurrences.col.environment",
	"errors.occurrences.empty", "errors.empty", "errors.rateLimitedNotice",
	"errors.resolvedNotice", "errors.ignoredNotice", "errors.reopenedNotice", "errors.deletedNotice",
	// Streamable HTTP /mcp docs & status
	"settings.mcp.title", "settings.mcp.subtitle", "settings.mcp.endpointLabel",
	"settings.mcp.bearerNote", "settings.mcp.toolsLabel", "settings.mcp.statusEnabled",
}

func TestCatalogsParseNonEmptyAndIdenticalKeys(t *testing.T) {
	parsed := make(map[string]map[string]string, len(SupportedLocales))
	for _, loc := range SupportedLocales {
		path := fmt.Sprintf("locales/%s.json", loc)
		data, err := localeFS.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var cat map[string]string
		if err := json.Unmarshal(data, &cat); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		if len(cat) == 0 {
			t.Fatalf("catalog %s is empty", loc)
		}
		for k, v := range cat {
			if strings.TrimSpace(v) == "" {
				t.Errorf("catalog %s has empty translation for key %q", loc, k)
			}
		}
		parsed[loc] = cat
	}

	baseKeys := sortedKeys(parsed[DefaultLocale])
	for _, loc := range SupportedLocales {
		keys := sortedKeys(parsed[loc])
		if !slices.Equal(baseKeys, keys) {
			t.Fatalf("catalog %s key set differs from %s: missing=%v extra=%v",
				loc, DefaultLocale, diffKeys(baseKeys, keys), diffKeys(keys, baseKeys))
		}
		for _, reqKey := range requiredPhase1Keys {
			if _, ok := parsed[loc][reqKey]; !ok {
				t.Errorf("catalog %s missing required Phase 1 key %q", loc, reqKey)
			}
		}
		for _, reqKey := range requiredPhase3Keys {
			if _, ok := parsed[loc][reqKey]; !ok {
				t.Errorf("catalog %s missing required Phase 3 key %q", loc, reqKey)
			}
		}
		for _, reqKey := range requiredPhase4Keys {
			if _, ok := parsed[loc][reqKey]; !ok {
				t.Errorf("catalog %s missing required Phase 4 key %q", loc, reqKey)
			}
		}
		for _, reqKey := range requiredPhase5Keys {
			if _, ok := parsed[loc][reqKey]; !ok {
				t.Errorf("catalog %s missing required Phase 5 key %q", loc, reqKey)
			}
		}
		for _, reqKey := range requiredPhase6Keys {
			if _, ok := parsed[loc][reqKey]; !ok {
				t.Errorf("catalog %s missing required Phase 6 key %q", loc, reqKey)
			}
		}
		for _, reqKey := range requiredPhase7Keys {
			val, ok := parsed[loc][reqKey]
			if !ok {
				t.Errorf("catalog %s missing required Phase 7 key %q", loc, reqKey)
				continue
			}
			if loc != DefaultLocale && val == parsed[DefaultLocale][reqKey] {
				t.Errorf("catalog %s has untranslated English fallback for Phase 7 key %q (%q)", loc, reqKey, val)
			}
		}
	}
}

func TestDir(t *testing.T) {
	tests := []struct {
		locale string
		want   string
	}{
		{"he-IL", "rtl"},
		{"he", "rtl"},
		{"iw", "rtl"},
		{"en-US", "ltr"},
		{"ja-JP", "ltr"},
		{"unknown", "ltr"},
		{"", "ltr"},
	}
	for _, tc := range tests {
		if got := Dir(tc.locale); got != tc.want {
			t.Errorf("Dir(%q) = %q, want %q", tc.locale, got, tc.want)
		}
	}
}

func TestNormalize(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"en", "en-US"},
		{"en-US", "en-US"},
		{"en_us", "en-US"},
		{"en-GB", "en-US"},
		{"ja", "ja-JP"},
		{"ja-JP", "ja-JP"},
		{"JA_jp", "ja-JP"},
		{"he", "he-IL"},
		{"he-IL", "he-IL"},
		{"he_IL", "he-IL"},
		{"iw", "he-IL"},
		{"iw-IL", "he-IL"},
		{"  ja-JP  ", "ja-JP"},
		{"fr-FR", "en-US"},
		{"", "en-US"},
	}
	for _, tc := range tests {
		if got := Normalize(tc.in); got != tc.want {
			t.Errorf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveLocalePrecedence(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		cookie     string
		userPref   string
		acceptLang string
		defaultLoc string
		want       string
	}{
		{
			name:       "query beats everything",
			query:      "ja",
			cookie:     "he-IL",
			userPref:   "en-US",
			acceptLang: "he-IL,en-US;q=0.8",
			defaultLoc: "en-US",
			want:       "ja-JP",
		},
		{
			name:       "cookie beats userPref and below",
			cookie:     "he-IL",
			userPref:   "ja-JP",
			acceptLang: "en-US",
			defaultLoc: "en-US",
			want:       "he-IL",
		},
		{
			name:       "userPref beats acceptLang and defaultLoc",
			userPref:   "ja-JP",
			acceptLang: "he-IL",
			defaultLoc: "en-US",
			want:       "ja-JP",
		},
		{
			name:       "acceptLang beats defaultLoc",
			acceptLang: "fr-FR, fr;q=0.9, he-IL;q=0.8, en-US;q=0.7",
			defaultLoc: "ja-JP",
			want:       "he-IL",
		},
		{
			name:       "acceptLang respects quality weights",
			acceptLang: "en-US;q=0.5, ja-JP;q=0.9",
			defaultLoc: "he-IL",
			want:       "ja-JP",
		},
		{
			name:       "acceptLang ignores q=0",
			acceptLang: "ja-JP;q=0, he-IL;q=0.5",
			defaultLoc: "en-US",
			want:       "he-IL",
		},
		{
			name:       "defaultLoc used when no higher candidate matches",
			query:      "fr-FR",
			cookie:     "de-DE",
			acceptLang: "es-ES,it;q=0.8",
			defaultLoc: "ja-JP",
			want:       "ja-JP",
		},
		{
			name: "empty everything falls back to en-US",
			want: "en-US",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveLocale(tc.query, tc.cookie, tc.userPref, tc.acceptLang, tc.defaultLoc)
			if got != tc.want {
				t.Errorf("ResolveLocale(%q, %q, %q, %q, %q) = %q, want %q",
					tc.query, tc.cookie, tc.userPref, tc.acceptLang, tc.defaultLoc, got, tc.want)
			}
		})
	}
}

func TestTAndCatalog(t *testing.T) {
	if got := T("en-US", "login.ssoButton"); got != "Continue with SSO" {
		t.Errorf("en-US login.ssoButton = %q", got)
	}
	if got := T("ja-JP", "login.ssoButton"); got == "" || got == "login.ssoButton" || got == "Continue with SSO" {
		t.Errorf("ja-JP login.ssoButton unexpected: %q", got)
	}
	if got := T("he-IL", "login.ssoButton"); got == "" || got == "login.ssoButton" || got == "Continue with SSO" {
		t.Errorf("he-IL login.ssoButton unexpected: %q", got)
	}
	if got := T("ja-JP", "missing.key.example"); got != "missing.key.example" {
		t.Errorf("missing key = %q, want key itself", got)
	}

	cat := Catalog("he-IL")
	allRequiredKeys := make(map[string]struct{}, len(requiredPhase1Keys)+len(requiredPhase3Keys)+len(requiredPhase4Keys)+len(requiredPhase5Keys)+len(requiredPhase6Keys)+len(requiredPhase7Keys))
	for _, k := range requiredPhase1Keys {
		allRequiredKeys[k] = struct{}{}
	}
	for _, k := range requiredPhase3Keys {
		allRequiredKeys[k] = struct{}{}
	}
	for _, k := range requiredPhase4Keys {
		allRequiredKeys[k] = struct{}{}
	}
	for _, k := range requiredPhase5Keys {
		allRequiredKeys[k] = struct{}{}
	}
	for _, k := range requiredPhase6Keys {
		allRequiredKeys[k] = struct{}{}
	}
	for _, k := range requiredPhase7Keys {
		allRequiredKeys[k] = struct{}{}
	}
	if len(cat) != len(allRequiredKeys) {
		t.Errorf("Catalog(he-IL) len = %d, want %d", len(cat), len(allRequiredKeys))
	}
	for k := range allRequiredKeys {
		if strings.TrimSpace(cat[k]) == "" {
			t.Errorf("Catalog(he-IL) missing or empty key %q", k)
		}
	}
	cat["app.name"] = "mutated"
	if T("he-IL", "app.name") != "Fathom" {
		t.Errorf("Catalog returned shared map; mutation leaked")
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func diffKeys(a, b []string) []string {
	bSet := make(map[string]struct{}, len(b))
	for _, k := range b {
		bSet[k] = struct{}{}
	}
	var diff []string
	for _, k := range a {
		if _, ok := bSet[k]; !ok {
			diff = append(diff, k)
		}
	}
	return diff
}
