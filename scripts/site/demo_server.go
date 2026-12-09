//go:build ignore

// demo_server launches an ephemeral in-memory Fathom instance pre-seeded with
// deterministic neutral-domain telemetry for capturing marketing screenshots.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/detect"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/httpapi"
	"github.com/crueber/fathom/internal/ingest"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/server"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
)

type demoOIDCProvider struct{}

func (demoOIDCProvider) IsConfigured(context.Context) bool { return true }
func (demoOIDCProvider) AuthCodeURL(context.Context, string, string, string) (string, error) {
	return "https://idp.example.com/authorize", nil
}
func (demoOIDCProvider) ExchangeAndVerify(context.Context, string, string, string) (oidc.Claims, error) {
	return oidc.Claims{}, nil
}
func (demoOIDCProvider) EndSessionURL(_ context.Context, postLogout string) string {
	return postLogout
}

func ptrF(v float64) *float64 { return &v }

func fingerprint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func main() {
	ctx := context.Background()
	st := service.NewMemStore()
	cfg := config.Config{
		AppSecret:            "demo-capture-secret-0123456789abcdef",
		CookieSecure:         false,
		SessionHours:         24,
		DefaultLocale:        "en-US",
		LogLevel:             "warn",
		SaltRotation:         "monthly",
		CollectAPIEndpoint:   "/api/send",
		MCPEnabled:           true,
		ErrorsPerMinute:      120,
		ErrorsDailyLimit:     10000,
		RecordQueueSize:      128,
		RecordWorkers:        2,
		DBStatementTimeoutMS: 15000,
		RetentionDays:        90,
		OIDC: config.OIDCConfig{
			AutoProvision: true,
			AdminGroup:    "fathom-admins",
			TeamPrefix:    "fathom-team-",
		},
	}

	svc := service.New(st, cfg)
	det, err := detect.New(cfg)
	if err != nil {
		log.Fatalf("detect.New: %v", err)
	}
	defer func() { _ = det.Close() }()

	ing := ingest.NewIngestor(st, st, det, cfg)
	app := server.NewAppWithIngest("v0.1.1", svc, demoOIDCProvider{}, ing, cfg)

	loginRes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:      "https://idp.example.com",
		Subject:     "demo-alex",
		Username:    "alex",
		Email:       "alex@example.com",
		DisplayName: "Alex Rivera",
		Groups:      []string{"fathom-admins", "fathom-team-platform", "fathom-team-marketing"},
	}, "203.0.113.10", "Mozilla/5.0")
	if err != nil {
		log.Fatalf("CompleteOIDCLogin: %v", err)
	}

	principal := domain.Principal{User: loginRes.User, AuthMethod: domain.AuthSession}
	teams, err := svc.ListMyTeams(ctx, principal)
	if err != nil || len(teams) < 2 {
		log.Fatalf("ListMyTeams: err=%v len=%d", err, len(teams))
	}
	var platformTeamID, marketingTeamID uuid.UUID
	for _, twr := range teams {
		switch twr.Team.Name {
		case "platform":
			platformTeamID = twr.Team.ID
		case "marketing":
			marketingTeamID = twr.Team.ID
		}
	}

	siteMain, err := svc.CreateWebsite(ctx, principal, "Product App", "app.example.com", nil)
	if err != nil {
		log.Fatalf("CreateWebsite main: %v", err)
	}
	siteDocs, err := svc.CreateWebsite(ctx, principal, "Developer Docs", "docs.example.com", &platformTeamID)
	if err != nil {
		log.Fatalf("CreateWebsite docs: %v", err)
	}
	siteShop, err := svc.CreateWebsite(ctx, principal, "Storefront", "shop.example.com", &marketingTeamID)
	if err != nil {
		log.Fatalf("CreateWebsite shop: %v", err)
	}
	siteStatus, err := svc.CreateWebsite(ctx, principal, "Status Portal", "status.example.com", &platformTeamID)
	if err != nil {
		log.Fatalf("CreateWebsite status: %v", err)
	}

	for _, id := range []uuid.UUID{siteMain.ID, siteDocs.ID, siteShop.ID} {
		if err := svc.SetWebsitePinned(ctx, principal, id, true); err != nil {
			log.Fatalf("SetWebsitePinned: %v", err)
		}
	}

	recCfg := domain.DefaultReplayConfig()
	recCfg.ReplayEnabled = true
	recCfg.HeatmapEnabled = true
	recCfg.SampleRate = 1.0
	recCfg.HeatmapSampleRate = 1.0
	if _, err := svc.UpdateWebsiteRecorderConfig(ctx, principal, siteMain.ID, true, recCfg); err != nil {
		log.Fatalf("UpdateWebsiteRecorderConfig: %v", err)
	}

	type geoEntry struct {
		country, region, city string
		weight                int
	}
	geos := []geoEntry{
		{"US", "US-CA", "San Jose", 26},
		{"US", "US-NY", "New York", 14},
		{"US", "US-WA", "Seattle", 10},
		{"DE", "DE-BE", "Berlin", 15},
		{"GB", "GB-ENG", "London", 14},
		{"JP", "JP-13", "Tokyo", 12},
		{"CA", "CA-ON", "Toronto", 11},
		{"FR", "FR-IDF", "Paris", 9},
		{"AU", "AU-NSW", "Sydney", 8},
		{"NL", "NL-NH", "Amsterdam", 8},
		{"SE", "SE-AB", "Stockholm", 6},
		{"BR", "BR-SP", "Sao Paulo", 6},
		{"SG", "SG-01", "Singapore", 6},
		{"IN", "IN-KA", "Bengaluru", 6},
		{"KR", "KR-11", "Seoul", 5},
		{"CH", "CH-ZH", "Zurich", 4},
		{"ES", "ES-MD", "Madrid", 4},
		{"IT", "IT-25", "Milan", 4},
		{"PL", "PL-14", "Warsaw", 3},
		{"NO", "NO-03", "Oslo", 3},
		{"IE", "IE-L", "Dublin", 3},
		{"IL", "IL-TA", "Tel Aviv", 3},
		{"MX", "MX-CMX", "Mexico City", 3},
		{"NZ", "NZ-AUK", "Auckland", 2},
	}
	geoRing := make([]geoEntry, 0, 200)
	for _, g := range geos {
		for i := 0; i < g.weight; i++ {
			geoRing = append(geoRing, g)
		}
	}

	pages := []string{
		"/", "/pricing", "/docs/quickstart", "/features/replays",
		"/blog/single-binary-analytics", "/changelog", "/security",
	}
	referrers := []string{
		"github.com", "news.ycombinator.com", "google.com", "lobste.rs",
		"dev.to", "reddit.com", "",
	}
	browsers := []string{"Chrome", "Firefox", "Safari", "Edge"}
	oses := []string{"macOS", "Linux", "Windows", "iOS", "Android"}
	devices := []string{"desktop", "desktop", "desktop", "laptop", "mobile"}
	langs := []string{"en-US", "de-DE", "ja-JP", "en-GB", "fr-FR", "he-IL"}
	screens := []string{"1440x900", "1920x1080", "2560x1440", "390x844"}

	now := time.Now().UTC()
	var mainBatch []store.EventEnvelope
	var secondaryBatch []store.EventEnvelope

	retentionSessions := make([]uuid.UUID, 0, 32)
	for i := 0; i < 32; i++ {
		retentionSessions = append(retentionSessions, uuid.New())
	}

	idx := 0
	for dayOffset := 59; dayOffset >= 0; dayOffset-- {
		baseVisits := 34
		if dayOffset < 30 {
			progress := 30 - dayOffset
			baseVisits = 52 + progress*2
			if dayOffset%7 == 1 || dayOffset%7 == 2 {
				baseVisits += 16
			}
		} else if dayOffset%7 == 1 {
			baseVisits += 10
		}

		dayBase := now.Add(-time.Duration(dayOffset)*24*time.Hour - 2*time.Hour)
		for v := 0; v < baseVisits; v++ {
			idx++
			g := geoRing[idx%len(geoRing)]
			sessID := uuid.New()
			if dayOffset <= 14 && v < 8 {
				sessID = retentionSessions[(v+dayOffset)%12]
			}
			visitID := uuid.New()
			t0 := dayBase.Add(time.Duration(v*7) * time.Minute)
			br := browsers[idx%len(browsers)]
			osName := oses[idx%len(oses)]
			dev := devices[idx%len(devices)]
			lang := langs[idx%len(langs)]
			scr := screens[idx%len(screens)]
			ref := referrers[idx%len(referrers)]

			entryPath := "/"
			if v%4 == 0 {
				entryPath = "/docs/quickstart"
			}
			mainBatch = append(mainBatch, store.EventEnvelope{
				EventID:        uuid.New(),
				WebsiteID:      siteMain.ID,
				SessionID:      sessID,
				VisitID:        visitID,
				EventType:      1,
				URLPath:        entryPath,
				ReferrerDomain: ref,
				PageTitle:      "Product App Analytics",
				Hostname:       "app.example.com",
				Browser:        br,
				OS:             osName,
				Device:         dev,
				Screen:         scr,
				Language:       lang,
				Country:        g.country,
				Region:         g.region,
				City:           g.city,
				CreatedAt:      t0,
			})

			if v%10 < 7 {
				mainBatch = append(mainBatch, store.EventEnvelope{
					EventID:   uuid.New(),
					WebsiteID: siteMain.ID,
					SessionID: sessID,
					VisitID:   visitID,
					EventType: 1,
					URLPath:   pages[1+(v%5)],
					PageTitle: "Pricing & Plans",
					Hostname:  "app.example.com",
					Browser:   br, OS: osName, Device: dev, Screen: scr, Language: lang,
					Country: g.country, Region: g.region, City: g.city,
					CreatedAt: t0.Add(45 * time.Second),
				})
				mainBatch = append(mainBatch, store.EventEnvelope{
					EventID:   uuid.New(),
					WebsiteID: siteMain.ID,
					SessionID: sessID,
					VisitID:   visitID,
					EventType: 1,
					URLPath:   "/pricing",
					PageTitle: "Pricing",
					Hostname:  "app.example.com",
					Browser:   br, OS: osName, Device: dev, Screen: scr, Language: lang,
					Country: g.country, Region: g.region, City: g.city,
					CreatedAt: t0.Add(95 * time.Second),
				})
			}
			if v%10 < 4 {
				mainBatch = append(mainBatch, store.EventEnvelope{
					EventID:   uuid.New(),
					WebsiteID: siteMain.ID,
					SessionID: sessID,
					VisitID:   visitID,
					EventType: 2,
					EventName: "signup_started",
					URLPath:   "/pricing",
					Hostname:  "app.example.com",
					Browser:   br, OS: osName, Device: dev, Screen: scr, Language: lang,
					Country: g.country, Region: g.region, City: g.city,
					CreatedAt: t0.Add(140 * time.Second),
				})
			}
			if v%10 < 2 {
				mainBatch = append(mainBatch, store.EventEnvelope{
					EventID:   uuid.New(),
					WebsiteID: siteMain.ID,
					SessionID: sessID,
					VisitID:   visitID,
					EventType: 2,
					EventName: "purchase",
					URLPath:   "/checkout",
					Hostname:  "app.example.com",
					Browser:   br, OS: osName, Device: dev, Screen: scr, Language: lang,
					Country: g.country, Region: g.region, City: g.city,
					Revenue: &store.RevenueRecord{
						EventName: "purchase",
						Currency:  "USD",
						Amount:    49.0,
					},
					CreatedAt: t0.Add(210 * time.Second),
				})
			}
			if v%5 == 0 {
				mainBatch = append(mainBatch, store.EventEnvelope{
					EventID:   uuid.New(),
					WebsiteID: siteMain.ID,
					SessionID: sessID,
					VisitID:   visitID,
					EventType: 5,
					URLPath:   entryPath,
					Hostname:  "app.example.com",
					TTFB:      ptrF(62 + float64(idx%45)),
					FCP:       ptrF(410 + float64(idx%190)),
					LCP:       ptrF(890 + float64(idx%420)),
					CLS:       ptrF(0.018 + float64(idx%4)*0.008),
					INP:       ptrF(44 + float64(idx%36)),
					Browser:   br, OS: osName, Device: dev, Screen: scr, Language: lang,
					Country: g.country, Region: g.region, City: g.city,
					CreatedAt: t0.Add(10 * time.Second),
				})
			}

			if v%4 == 0 {
				for si, sObj := range []domain.Website{siteDocs, siteShop, siteStatus} {
					if v%3 == si || si == 0 {
						secondaryBatch = append(secondaryBatch, store.EventEnvelope{
							EventID:        uuid.New(),
							WebsiteID:      sObj.ID,
							SessionID:      uuid.New(),
							VisitID:        uuid.New(),
							EventType:      1,
							URLPath:        "/",
							ReferrerDomain: "github.com",
							Hostname:       sObj.Domain,
							Browser:        br, OS: osName, Device: dev, Screen: scr, Language: lang,
							Country: g.country, Region: g.region, City: g.city,
							CreatedAt: t0,
						})
					}
				}
			}
		}
	}

	// Realtime events across the last 29 minutes
	for m := 29; m >= 0; m-- {
		count := 2
		if m < 5 {
			count = 4
		} else if m%3 == 0 {
			count = 3
		}
		for k := 0; k < count; k++ {
			g := geoRing[(m*7+k)%len(geoRing)]
			sid := uuid.New()
			vid := uuid.New()
			ts := now.Add(-time.Duration(m)*time.Minute - time.Duration(k*9)*time.Second)
			mainBatch = append(mainBatch, store.EventEnvelope{
				EventID:        uuid.New(),
				WebsiteID:      siteMain.ID,
				SessionID:      sid,
				VisitID:        vid,
				EventType:      1,
				URLPath:        pages[(m+k)%len(pages)],
				ReferrerDomain: referrers[(m+k)%4],
				Hostname:       "app.example.com",
				Browser:        browsers[(m+k)%len(browsers)],
				OS:             oses[(m+k)%len(oses)],
				Device:         devices[(m+k)%len(devices)],
				Screen:         "1440x900",
				Language:       "en-US",
				Country:        g.country,
				Region:         g.region,
				City:           g.city,
				CreatedAt:      ts,
			})
			if (m+k)%3 == 0 {
				mainBatch = append(mainBatch, store.EventEnvelope{
					EventID:   uuid.New(),
					WebsiteID: siteMain.ID,
					SessionID: sid,
					VisitID:   vid,
					EventType: 2,
					EventName: "docs_search",
					URLPath:   "/docs/quickstart",
					Hostname:  "app.example.com",
					Browser:   browsers[(m+k)%len(browsers)],
					OS:        oses[(m+k)%len(oses)],
					Device:    "desktop",
					Country:   g.country, Region: g.region, City: g.city,
					CreatedAt: ts.Add(3 * time.Second),
				})
			}
		}
	}

	if err := st.IngestEvents(ctx, mainBatch); err != nil {
		log.Fatalf("IngestEvents main: %v", err)
	}
	if err := st.IngestEvents(ctx, secondaryBatch); err != nil {
		log.Fatalf("IngestEvents secondary: %v", err)
	}

	if _, err := svc.CreateFunnel(ctx, principal, siteMain.ID, "Self-Hosted Conversion", "Landing through checkout completion", domain.FunnelParameters{
		Window: 60,
		Strict: false,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "path", Value: "/pricing"},
			{Type: "event", Value: "signup_started"},
			{Type: "event", Value: "purchase"},
		},
	}); err != nil {
		log.Fatalf("CreateFunnel: %v", err)
	}
	if _, err := svc.CreateGoal(ctx, principal, siteMain.ID, "Plan Purchase", "Completed checkout", domain.GoalParameters{
		Type: "event", Value: "purchase",
	}); err != nil {
		log.Fatalf("CreateGoal: %v", err)
	}

	var hmBatch []domain.HeatmapEventInput
	clusters := []struct {
		x, y   int
		sel    string
		weight int
	}{
		{720, 420, "a.btn-primary.start-trial", 58},
		{460, 420, "a.btn-outline.docs-cta", 36},
		{980, 420, "button.plan-enterprise", 44},
		{310, 82, "nav a[href='/docs/quickstart']", 28},
		{520, 82, "nav a[href='/features/replays']", 24},
		{710, 640, "button.faq-toggle", 31},
		{240, 290, "input#billing-annual", 22},
	}
	for i := 0; i < 180; i++ {
		c := clusters[i%len(clusters)]
		ox := (i*17)%34 - 17
		oy := (i*23)%26 - 13
		hmBatch = append(hmBatch, domain.HeatmapEventInput{
			HeatmapID: uuid.New(),
			WebsiteID: siteMain.ID,
			SessionID: uuid.New(),
			VisitID:   uuid.New(),
			EventType: domain.HeatmapEventClick,
			URLPath:   "/pricing",
			X:         c.x + ox,
			Y:         c.y + oy,
			ViewportW: 1440,
			ViewportH: 900,
			Selector:  c.sel,
			Device:    "desktop",
			CreatedAt: now.Add(-time.Duration(i*35) * time.Minute),
		})
	}
	for i := 0; i < 90; i++ {
		pct := 25
		if i%4 == 1 {
			pct = 55
		} else if i%4 == 2 {
			pct = 82
		} else if i%4 == 3 {
			pct = 100
		}
		hmBatch = append(hmBatch, domain.HeatmapEventInput{
			HeatmapID: uuid.New(),
			WebsiteID: siteMain.ID,
			SessionID: uuid.New(),
			VisitID:   uuid.New(),
			EventType: domain.HeatmapEventScroll,
			URLPath:   "/pricing",
			ScrollPct: pct,
			ViewportW: 1440,
			ViewportH: 900,
			Device:    "desktop",
			CreatedAt: now.Add(-time.Duration(i*45) * time.Minute),
		})
	}
	if err := st.RecordHeatmapEvents(ctx, hmBatch); err != nil {
		log.Fatalf("RecordHeatmapEvents: %v", err)
	}

	replayVisit := uuid.New()
	replayEvents, _ := json.Marshal([]map[string]any{
		{
			"type": "snapshot",
			"ts":   now.Add(-2 * time.Hour).UnixMilli(),
			"url":  "/pricing",
			"root": map[string]any{
				"tag":   "div",
				"attrs": map[string]string{"id": "app"},
				"children": []map[string]any{
					{"tag": "h1", "text": "Simple Self-Hosted Pricing"},
					{"tag": "button", "attrs": map[string]string{"class": "btn-primary"}, "text": "Deploy with Docker"},
				},
			},
		},
		{"type": "click", "ts": now.Add(-119 * time.Minute).UnixMilli(), "x": 720, "y": 420, "selector": "button.btn-primary"},
		{"type": "scroll", "ts": now.Add(-118 * time.Minute).UnixMilli(), "scrollY": 380, "scrollPct": 52},
	})
	if err := st.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		ReplayID:   uuid.New(),
		WebsiteID:  siteMain.ID,
		VisitID:    replayVisit,
		SessionID:  uuid.New(),
		ChunkIndex: 0,
		EventCount: 3,
		Events:     replayEvents,
		StartedAt:  now.Add(-2 * time.Hour),
		EndedAt:    now.Add(-117 * time.Minute),
		CreatedAt:  now.Add(-117 * time.Minute),
		Browser:    "Chrome",
		OS:         "macOS",
		Device:     "desktop",
		Country:    "US",
	}); err != nil {
		log.Fatalf("RecordReplayChunk: %v", err)
	}
	if _, err := svc.SaveReplay(ctx, principal, siteMain.ID, replayVisit, "Pricing checkout conversion", "User compares plans and clicks Docker deploy CTA"); err != nil {
		log.Fatalf("SaveReplay: %v", err)
	}

	// Seed multi-day grouped errors (directly into store so bar chart spans past 14 days cleanly)
	errSeeds := []struct {
		errType, msg, path, rel string
		days                    []int
		resolve                 bool
	}{
		{"TypeError", "Cannot read properties of undefined (reading 'dataset')", "/pricing", "v0.1.1", []int{12, 11, 9, 7, 5, 3, 2, 1, 0, 0}, false},
		{"ChunkLoadError", "Loading chunk 412 failed (timeout: /assets/report-panel.js)", "/reports", "v0.1.1", []int{10, 8, 6, 4, 2, 1, 0}, false},
		{"NetworkError", "Failed to fetch /api/export/zip: 504 Gateway Timeout", "/settings", "v0.1.0", []int{13, 12, 10, 9, 7}, true},
		{"RangeError", "Maximum call stack size exceeded in custom filter parser", "/events", "v0.1.0", []int{6, 4, 1}, false},
	}
	for _, es := range errSeeds {
		fp := fingerprint(es.errType, es.msg, es.path)
		var issueID uuid.UUID
		for idxDay, d := range es.days {
			sid := uuid.New()
			vid := uuid.New()
			ts := now.Add(-time.Duration(d)*24*time.Hour - time.Duration(idxDay%4+1)*time.Hour)
			iss, _, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
				EventID:     uuid.New(),
				WebsiteID:   siteMain.ID,
				Fingerprint: fp,
				ErrorType:   es.errType,
				Message:     es.msg,
				SampleStack: fmt.Sprintf("%s: %s\n    at eval (https://app.example.com/assets/app.js:142:19)\n    at HTMLButtonElement.onClick (https://app.example.com/assets/app.js:88:7)", es.errType, es.msg),
				SessionID:   &sid,
				VisitID:     &vid,
				URLPath:     es.path,
				Browser:     browsers[idxDay%len(browsers)],
				OS:          oses[idxDay%len(oses)],
				Device:      "desktop",
				Country:     geos[idxDay%6].country,
				Release:     es.rel,
				Environment: "production",
				Severity:    "error",
				CreatedAt:   ts,
			})
			if err != nil {
				log.Fatalf("RecordErrorEvent: %v", err)
			}
			issueID = iss.ID
		}
		if es.resolve && issueID != uuid.Nil {
			_, _ = svc.UpdateErrorIssueStatus(ctx, principal, siteMain.ID, issueID, domain.ErrorStatusResolved)
		}
	}

	_, _ = svc.CreateLink(ctx, principal, "Release Announcement", "https://app.example.com/blog/single-binary-analytics", "v011-launch", nil)
	_, _ = svc.CreateLink(ctx, principal, "Docker Compose Quickstart", "https://app.example.com/docs/quickstart", "docker-guide", &platformTeamID)
	_, _ = svc.CreatePixel(ctx, principal, "Monthly Changelog Email", "changelog-mail", nil)
	_, _ = svc.CreateBoard(ctx, principal, "mixed", "Executive Traffic Board", "30-day multi-property health", domain.BoardParameters{}, nil)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /__demo_login", func(w http.ResponseWriter, r *http.Request) {
		theme := r.URL.Query().Get("theme")
		if theme == "light" || theme == "dark" {
			_, _ = svc.UpdateProfile(r.Context(), principal, loginRes.User.DisplayName, "en-US", theme)
		}
		httpapi.SetSessionCookie(w, loginRes.RawSessionToken, cfg)
		nextPath := r.URL.Query().Get("next")
		if nextPath == "" {
			nextPath = "/dashboard"
		}
		http.Redirect(w, r, nextPath, http.StatusFound)
	})
	mux.Handle("/", app)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: mux}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("serve err: %v", err)
		}
	}()

	info, _ := json.Marshal(map[string]any{
		"baseURL":       "http://" + ln.Addr().String(),
		"siteID":        siteMain.ID.String(),
		"replayVisitID": replayVisit.String(),
	})
	fmt.Println(string(info))

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-sigCtx.Done()
	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
}
