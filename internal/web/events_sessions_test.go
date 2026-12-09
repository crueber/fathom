package web_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/crueber/fathom/internal/web"
	"github.com/google/uuid"
)

type phase4Seed struct {
	sess1ID   uuid.UUID
	sess2ID   uuid.UUID
	sess3ID   uuid.UUID
	pvEventID uuid.UUID
	ev1ID     uuid.UUID
	ev2ID     uuid.UUID
}

func seedPhase4EventsAndSessions(t *testing.T, st *service.MemStore, siteID uuid.UUID) phase4Seed {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()

	s1 := uuid.New()
	s2 := uuid.New()
	s3 := uuid.New()
	v1 := uuid.New()
	v2 := uuid.New()
	v3 := uuid.New()
	pvID := uuid.New()
	ev1ID := uuid.New()
	ev2ID := uuid.New()

	strPtr := func(v string) *string { return &v }
	numPtr := func(v float64) *float64 { return &v }
	renewAt := now.Add(30 * 24 * time.Hour).Truncate(time.Second)

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID:        pvID,
			WebsiteID:      siteID,
			SessionID:      s1,
			VisitID:        v1,
			EventType:      1,
			URLPath:        "/pricing",
			Hostname:       "obs.example.com",
			ReferrerDomain: "google.com",
			Browser:        "Chrome",
			OS:             "macOS",
			Device:         "desktop",
			Country:        "US",
			City:           "Seattle",
			Language:       "en-US",
			Screen:         "1920x1080",
			CreatedAt:      now.Add(-45 * time.Minute),
		},
		{
			EventID:        ev1ID,
			WebsiteID:      siteID,
			SessionID:      s1,
			VisitID:        v1,
			EventType:      2,
			EventName:      "purchase",
			URLPath:        "/checkout",
			Hostname:       "obs.example.com",
			ReferrerDomain: "google.com",
			Browser:        "Chrome",
			OS:             "macOS",
			Device:         "desktop",
			Country:        "US",
			City:           "Seattle",
			Language:       "en-US",
			Screen:         "1920x1080",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("pro"), DataType: store.DataTypeString},
				{Key: "amount", NumberValue: numPtr(150), DataType: store.DataTypeNumber},
				{Key: "vip", StringValue: strPtr("true"), DataType: store.DataTypeBoolean},
				{Key: "renew_at", DateValue: &renewAt, DataType: store.DataTypeDate},
			},
			CreatedAt: now.Add(-40 * time.Minute),
		},
		{
			EventID:   ev2ID,
			WebsiteID: siteID,
			SessionID: s2,
			VisitID:   v2,
			EventType: 2,
			EventName: "purchase",
			URLPath:   "/checkout",
			Hostname:  "obs.example.com",
			Browser:   "Safari",
			OS:        "iOS",
			Device:    "mobile",
			Country:   "US",
			City:      "Austin",
			Language:  "en-US",
			Screen:    "390x844",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("enterprise"), DataType: store.DataTypeString},
				{Key: "amount", NumberValue: numPtr(350), DataType: store.DataTypeNumber},
			},
			CreatedAt: now.Add(-25 * time.Minute),
		},
		{
			EventID:   uuid.New(),
			WebsiteID: siteID,
			SessionID: s3,
			VisitID:   v3,
			EventType: 1,
			URLPath:   "/docs",
			Hostname:  "obs.example.com",
			Browser:   "Firefox",
			OS:        "Linux",
			Device:    "desktop",
			Country:   "JP",
			City:      "Tokyo",
			Language:  "ja-JP",
			Screen:    "2560x1440",
			CreatedAt: now.Add(-10 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}

	// Stitch s1 and s2 under distinct_id "alice@example.com"
	if err := st.IngestIdentify(ctx, []store.IdentifyEnvelope{
		{
			WebsiteID:  siteID,
			SessionID:  s1,
			DistinctID: "alice@example.com",
			Browser:    "Chrome",
			OS:         "macOS",
			Device:     "desktop",
			Country:    "US",
			City:       "Seattle",
			Properties: []store.DataProperty{
				{Key: "tier", StringValue: strPtr("gold"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: numPtr(12), DataType: store.DataTypeNumber},
			},
			CreatedAt: now.Add(-38 * time.Minute),
		},
		{
			WebsiteID:  siteID,
			SessionID:  s2,
			DistinctID: "alice@example.com",
			Browser:    "Safari",
			OS:         "iOS",
			Device:     "mobile",
			Country:    "US",
			City:       "Austin",
			Properties: []store.DataProperty{
				{Key: "tier", StringValue: strPtr("gold"), DataType: store.DataTypeString},
			},
			CreatedAt: now.Add(-24 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestIdentify: %v", err)
	}

	return phase4Seed{
		sess1ID:   s1,
		sess2ID:   s2,
		sess3ID:   s3,
		pvEventID: pvID,
		ev1ID:     ev1ID,
		ev2ID:     ev2ID,
	}
}

func TestPhase4TabsOnExistingWebsiteViews(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p4-tabs", "p4tabs", "p4tabs@example.com", "Tabs Owner", []string{"fathom-users"})
	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Tabs Site", "tabs.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedPhase4EventsAndSessions(t, st, site.ID)

	base := "/websites/" + site.ID.String()
	for _, path := range []string{
		base,
		base + "/realtime",
		base + "/segments",
		base + "/annotations",
		base + "/settings",
	} {
		rr := doReq(t, h.mux, http.MethodGet, path, owner.RawSessionToken, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rr.Code)
		}
		html := rr.Body.String()
		assertNoInlineScriptsOrHandlers(t, html)
		if !strings.Contains(html, base+"/events") || !strings.Contains(html, base+"/sessions") {
			t.Fatalf("GET %s missing Events/Sessions tabs in view-tabs-strip", path)
		}
	}
}

func TestPhase4EventsPageInspectorAndFilters(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p4-ev", "p4ev", "p4ev@example.com", "Events Owner", []string{"fathom-users"})
	outsider := h.loginUser(t, "sub-p4-ev-out", "p4evout", "p4evout@example.com", "Outsider", []string{"fathom-users"})

	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Events Site", "events.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seed := seedPhase4EventsAndSessions(t, st, site.ID)
	basePath := "/websites/" + site.ID.String()

	// 1. Default Events page renders KPIs, stacked series SVG, property summary, and events table
	evRR := doReq(t, h.mux, http.MethodGet, basePath+"/events?range=7d", owner.RawSessionToken, nil)
	if evRR.Code != http.StatusOK {
		t.Fatalf("GET /events status = %d, want 200", evRR.Code)
	}
	evHTML := evRR.Body.String()
	assertNoInlineScriptsOrHandlers(t, evHTML)
	if strings.Contains(evHTML, "ZgotmplZ") {
		t.Fatalf("events HTML contains ZgotmplZ")
	}
	for _, want := range []string{
		`Total events`,
		`Unique event names`,
		`event-bar-seg`,
		`purchase`,
		`/pricing`,
		`/docs`,
		`inspect=` + seed.ev1ID.String(),
		`events-legend-row`,
		`swatch-0`,
		`plan`,
		`amount`,
	} {
		if !strings.Contains(evHTML, want) {
			t.Fatalf("events HTML missing %q", want)
		}
	}

	// 2. ?inspect=<eventId> displays decoded typed EventDataItem properties
	inspRR := doReq(t, h.mux, http.MethodGet, basePath+"/events?inspect="+seed.ev1ID.String(), owner.RawSessionToken, nil)
	if inspRR.Code != http.StatusOK {
		t.Fatalf("GET /events?inspect=... status = %d, want 200", inspRR.Code)
	}
	inspHTML := inspRR.Body.String()
	assertNoInlineScriptsOrHandlers(t, inspHTML)
	for _, want := range []string{
		`id="eventInspectorHeading"`,
		`<bdi dir="ltr">` + seed.ev1ID.String() + `</bdi>`,
		`<bdi dir="ltr">plan</bdi>`,
		`<bdi dir="ltr">pro</bdi>`,
		`<bdi dir="ltr">amount</bdi>`,
		`<bdi dir="ltr">150</bdi>`,
		`<bdi dir="ltr">vip</bdi>`,
		`<bdi dir="ltr">true</bdi>`,
	} {
		if !strings.Contains(inspHTML, want) {
			t.Fatalf("inspected events HTML missing %q", want)
		}
	}

	// 3. Direct /events/{eventId} route also renders inspector
	directRR := doReq(t, h.mux, http.MethodGet, basePath+"/events/"+seed.ev1ID.String(), owner.RawSessionToken, nil)
	if directRR.Code != http.StatusOK || !strings.Contains(directRR.Body.String(), `id="eventInspectorHeading"`) {
		t.Fatalf("GET /events/{eventId} failed: code=%d", directRR.Code)
	}

	// 4. Property numeric stats inspector (?property=amount&event=purchase&dataType=2)
	numRR := doReq(t, h.mux, http.MethodGet, basePath+"/events?property=amount&event=purchase&dataType=2", owner.RawSessionToken, nil)
	if numRR.Code != http.StatusOK {
		t.Fatalf("GET /events?property=amount status = %d, want 200", numRR.Code)
	}
	numHTML := numRR.Body.String()
	if strings.Contains(numHTML, "ZgotmplZ") {
		t.Fatalf("numeric inspector events HTML contains ZgotmplZ")
	}
	for _, want := range []string{`Numeric Summary`, `500`, `250`, `150`, `350`, `name="dataType" value="2"`} {
		if !strings.Contains(numHTML, want) {
			t.Fatalf("numeric inspector HTML missing %q", want)
		}
	}

	// 5. eventType=1 filters to pageviews only
	pvRR := doReq(t, h.mux, http.MethodGet, basePath+"/events?eventType=1", owner.RawSessionToken, nil)
	if pvRR.Code != http.StatusOK {
		t.Fatalf("GET /events?eventType=1 status = %d, want 200", pvRR.Code)
	}
	pvHTML := pvRR.Body.String()
	lastTbody := strings.LastIndex(pvHTML, "<tbody>")
	if lastTbody == -1 {
		t.Fatalf("eventType=1 missing events table tbody")
	}
	eventsTableHTML := pvHTML[lastTbody:]
	if !strings.Contains(eventsTableHTML, `/pricing`) || !strings.Contains(eventsTableHTML, `/docs`) {
		t.Fatalf("eventType=1 missing expected pageview paths in events table")
	}
	if strings.Contains(eventsTableHTML, `purchase`) || strings.Contains(eventsTableHTML, `Custom event`) {
		t.Fatalf("eventType=1 must exclude custom event 'purchase' from events table")
	}

	// 5b. ?q=purchase filters events by search query
	qRR := doReq(t, h.mux, http.MethodGet, basePath+"/events?q=purchase", owner.RawSessionToken, nil)
	if qRR.Code != http.StatusOK {
		t.Fatalf("GET /events?q=purchase status = %d, want 200", qRR.Code)
	}
	qHTML := qRR.Body.String()
	if !strings.Contains(qHTML, `purchase`) {
		t.Fatalf("GET /events?q=purchase missing purchase event")
	}
	if strings.Contains(qHTML, `/pricing`) || strings.Contains(qHTML, `/docs`) {
		t.Fatalf("GET /events?q=purchase should exclude non-matching pageviews")
	}

	// 5c. ?page=999999999999 clamps cleanly to 100000 and returns 200
	evOverflowRR := doReq(t, h.mux, http.MethodGet, basePath+"/events?page=999999999999", owner.RawSessionToken, nil)
	if evOverflowRR.Code != http.StatusOK {
		t.Fatalf("GET /events?page=999999999999 status = %d, want 200", evOverflowRR.Code)
	}
	evOverflowHTML := evOverflowRR.Body.String()
	if !strings.Contains(evOverflowHTML, "page=100000") {
		t.Fatalf("GET /events?page=999999999999 did not clamp page links to 100000")
	}
	if !strings.Contains(evOverflowHTML, "No events recorded for this period.") {
		t.Fatalf("GET /events?page=999999999999 did not render empty events state")
	}

	// 6. RTL he-IL renders dir="rtl" with <bdi dir="ltr"> isolation
	heRR := doReq(t, h.mux, http.MethodGet, basePath+"/events?lang=he-IL", owner.RawSessionToken, nil)
	if heRR.Code != http.StatusOK || !strings.Contains(heRR.Body.String(), `<html lang="he-IL" dir="rtl"`) {
		t.Fatalf("he-IL /events did not render RTL")
	}
	if !strings.Contains(heRR.Body.String(), `<bdi dir="ltr">events.example.com</bdi>`) {
		t.Fatalf("he-IL /events missing <bdi dir=\"ltr\"> domain isolation")
	}
	assertNoInlineScriptsOrHandlers(t, heRR.Body.String())

	// 7. Outsider receives 404
	outRR := doReq(t, h.mux, http.MethodGet, basePath+"/events", outsider.RawSessionToken, nil)
	if outRR.Code != http.StatusNotFound {
		t.Fatalf("outsider GET /events = %d, want 404", outRR.Code)
	}
}

func TestPhase4SessionsHeatmapDetailStitchedAndDeleteRBAC(t *testing.T) {
	h, st := newAnalyticsHarness(t)

	_ = h.loginUser(t, "sub-p4-boot", "p4boot", "p4boot@example.com", "Boot Admin", []string{"fathom-admins"})
	owner := h.loginUser(t, "sub-p4-own", "p4own", "p4own@example.com", "Owner", []string{"fathom-users"})
	viewer := h.loginUser(t, "sub-p4-view", "p4view", "p4view@example.com", "Viewer", []string{"fathom-viewers"})
	outsider := h.loginUser(t, "sub-p4-out", "p4out", "p4out@example.com", "Outsider", []string{"fathom-users"})

	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	team, err := h.svc.CreateTeam(context.Background(), ownerP, "Sessions Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	viewerP, _ := h.svc.AuthenticateSession(context.Background(), viewer.RawSessionToken)
	if _, err := h.svc.JoinTeamByAccessCode(context.Background(), viewerP, team.AccessCode); err != nil {
		t.Fatalf("JoinTeamByAccessCode: %v", err)
	}

	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Sessions Site", "sessions.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seed := seedPhase4EventsAndSessions(t, st, site.ID)
	basePath := "/websites/" + site.ID.String()

	// 1. Sessions list renders 5 KPIs, 7x24 heatmap SVG, properties panel, and links to /sessions/{id}
	sessListRR := doReq(t, h.mux, http.MethodGet, basePath+"/sessions?range=30d", owner.RawSessionToken, nil)
	if sessListRR.Code != http.StatusOK {
		t.Fatalf("GET /sessions status = %d, want 200", sessListRR.Code)
	}
	sessListHTML := sessListRR.Body.String()
	assertNoInlineScriptsOrHandlers(t, sessListHTML)
	for _, want := range []string{
		`Weekly Activity Heatmap`,
		`heatmap-svg`,
		`heatmap-cell`,
		`data-day="0"`,
		`data-hour="23"`,
		`Sun`,
		`Sat`,
		`tier`,
		basePath + `/sessions/` + seed.sess1ID.String(),
		basePath + `/sessions/` + seed.sess3ID.String(),
	} {
		if !strings.Contains(sessListHTML, want) {
			t.Fatalf("sessions list HTML missing %q", want)
		}
	}

	// 2. Session detail renders metadata grid, stitched identity badge, chronological timeline (including stitched s2 event!), and properties
	detailRR := doReq(t, h.mux, http.MethodGet, basePath+"/sessions/"+seed.sess1ID.String(), owner.RawSessionToken, nil)
	if detailRR.Code != http.StatusOK {
		t.Fatalf("GET /sessions/{id} status = %d, want 200", detailRR.Code)
	}
	detailHTML := detailRR.Body.String()
	assertNoInlineScriptsOrHandlers(t, detailHTML)
	for _, want := range []string{
		`Stitched identity`,
		`<bdi dir="ltr">alice@example.com</bdi>`,
		`Chrome`,
		`macOS`,
		`Seattle`,
		`google.com`,
		`session-timeline`,
		`/pricing`,
		`purchase`,
		`<bdi dir="ltr">tier</bdi>`,
		`<bdi dir="ltr">gold</bdi>`,
		`<bdi dir="ltr">seats</bdi>`,
		`<bdi dir="ltr">12</bdi>`,
		basePath + `/sessions/` + seed.sess1ID.String() + `/delete`,
	} {
		if !strings.Contains(detailHTML, want) {
			t.Fatalf("session detail HTML missing %q", want)
		}
	}

	// 3. Session detail with ?inspect=<eventId> decodes event properties inline
	detailInspRR := doReq(t, h.mux, http.MethodGet, basePath+"/sessions/"+seed.sess1ID.String()+"?inspect="+seed.ev1ID.String(), owner.RawSessionToken, nil)
	if detailInspRR.Code != http.StatusOK || !strings.Contains(detailInspRR.Body.String(), `id="sessionEventInspectHeading"`) {
		t.Fatalf("session detail ?inspect failed: code=%d", detailInspRR.Code)
	}

	// 4. RTL he-IL renders dir="rtl" on /sessions and /sessions/{id}
	heSessRR := doReq(t, h.mux, http.MethodGet, basePath+"/sessions?lang=he-IL", owner.RawSessionToken, nil)
	if heSessRR.Code != http.StatusOK || !strings.Contains(heSessRR.Body.String(), `<html lang="he-IL" dir="rtl"`) {
		t.Fatalf("he-IL /sessions did not render RTL")
	}
	assertNoInlineScriptsOrHandlers(t, heSessRR.Body.String())

	heDetailRR := doReq(t, h.mux, http.MethodGet, basePath+"/sessions/"+seed.sess1ID.String()+"?lang=he-IL", owner.RawSessionToken, nil)
	if heDetailRR.Code != http.StatusOK || !strings.Contains(heDetailRR.Body.String(), `<html lang="he-IL" dir="rtl"`) {
		t.Fatalf("he-IL /sessions/{id} did not render RTL")
	}
	assertNoInlineScriptsOrHandlers(t, heDetailRR.Body.String())

	// 5. Viewer cannot see delete button and receives 403 on POST delete even with valid CSRF
	viewerDetailRR := doReq(t, h.mux, http.MethodGet, basePath+"/sessions/"+seed.sess1ID.String(), viewer.RawSessionToken, nil)
	if viewerDetailRR.Code != http.StatusOK {
		t.Fatalf("viewer GET /sessions/{id} = %d, want 200", viewerDetailRR.Code)
	}
	if strings.Contains(viewerDetailRR.Body.String(), `/delete`) {
		t.Fatalf("viewer must not see session delete form")
	}

	viewerDelRR := doReq(t, h.mux, http.MethodPost, basePath+"/sessions/"+seed.sess3ID.String()+"/delete", viewer.RawSessionToken, url.Values{
		"_csrf": {viewer.Session.CSRFToken},
	})
	if viewerDelRR.Code != http.StatusForbidden {
		t.Fatalf("viewer POST delete session = %d, want 403", viewerDelRR.Code)
	}

	// 6. Missing CSRF receives 403
	noCSRFRR := doReq(t, h.mux, http.MethodPost, basePath+"/sessions/"+seed.sess3ID.String()+"/delete", owner.RawSessionToken, url.Values{})
	if noCSRFRR.Code != http.StatusForbidden {
		t.Fatalf("POST delete session without CSRF = %d, want 403", noCSRFRR.Code)
	}

	// 7. Outsider cannot view or delete
	outRR := doReq(t, h.mux, http.MethodGet, basePath+"/sessions/"+seed.sess3ID.String(), outsider.RawSessionToken, nil)
	if outRR.Code != http.StatusNotFound {
		t.Fatalf("outsider GET /sessions/{id} = %d, want 404", outRR.Code)
	}

	// 8. Owner with valid CSRF deletes sess3 -> 303 redirect, notice=deleted flash, and subsequent GET returns 404
	delRR := doReq(t, h.mux, http.MethodPost, basePath+"/sessions/"+seed.sess3ID.String()+"/delete", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	})
	if delRR.Code != http.StatusSeeOther || delRR.Header().Get("Location") != basePath+"/sessions?notice=deleted" {
		t.Fatalf("owner POST delete session = (%d, %q), want (303, %q)", delRR.Code, delRR.Header().Get("Location"), basePath+"/sessions?notice=deleted")
	}

	noticeRR := doReq(t, h.mux, http.MethodGet, delRR.Header().Get("Location"), owner.RawSessionToken, nil)
	if noticeRR.Code != http.StatusOK {
		t.Fatalf("GET /sessions?notice=deleted status = %d, want 200", noticeRR.Code)
	}
	noticeHTML := noticeRR.Body.String()
	if !strings.Contains(noticeHTML, `<div class="alert alert-success" role="status">Session deleted.</div>`) {
		t.Fatalf("GET /sessions?notice=deleted missing 'Session deleted.' success alert")
	}
	if strings.Contains(noticeHTML, `Delete Session`) {
		t.Fatalf("GET /sessions?notice=deleted must not render 'Delete Session'")
	}

	// 9. /sessions?page=999999999999 clamps cleanly to 100000 and returns 200
	sessOverflowRR := doReq(t, h.mux, http.MethodGet, basePath+"/sessions?page=999999999999", owner.RawSessionToken, nil)
	if sessOverflowRR.Code != http.StatusOK {
		t.Fatalf("GET /sessions?page=999999999999 status = %d, want 200", sessOverflowRR.Code)
	}
	if !strings.Contains(sessOverflowRR.Body.String(), "No sessions recorded for this period.") {
		t.Fatalf("GET /sessions?page=999999999999 did not render empty sessions state")
	}

	afterDelRR := doReq(t, h.mux, http.MethodGet, basePath+"/sessions/"+seed.sess3ID.String(), owner.RawSessionToken, nil)
	if afterDelRR.Code != http.StatusNotFound {
		t.Fatalf("GET deleted session = %d, want 404", afterDelRR.Code)
	}
}

type failingDialStore struct {
	*service.MemStore
	err error
}

func (f *failingDialStore) GetWebsiteStats(context.Context, store.AnalyticsFilter) (domain.StatsSummary, error) {
	return domain.StatsSummary{}, f.err
}

func (f *failingDialStore) GetRealtimeActivity(context.Context, store.AnalyticsFilter) (domain.RealtimeData, error) {
	return domain.RealtimeData{}, f.err
}

func (f *failingDialStore) GetWebsiteEventStats(context.Context, store.AnalyticsFilter) (domain.EventStatsSummary, error) {
	return domain.EventStatsSummary{}, f.err
}

func (f *failingDialStore) ListSegments(context.Context, uuid.UUID, string, int, int) ([]domain.Segment, int, error) {
	return nil, 0, f.err
}

func (f *failingDialStore) ListAnnotations(context.Context, uuid.UUID, *time.Time, *time.Time, string, int, int) ([]domain.Annotation, int, error) {
	return nil, 0, f.err
}

func TestSSRInternalErrorsMaskDetails(t *testing.T) {
	rawErr := fmt.Errorf("pg query failed: %w", errors.New("dial tcp 10.0.0.5:5432: connect: connection refused"))
	st := &failingDialStore{
		MemStore: service.NewMemStore(),
		err:      rawErr,
	}
	cfg := config.Config{
		Addr:          ":8080",
		BaseURL:       "http://localhost:8080",
		AppSecret:     "0123456789abcdef0123456789abcdef",
		SessionHours:  24,
		DefaultLocale: "en-US",
		OIDC: config.OIDCConfig{
			Issuer:        "https://idp.example.com",
			ClientID:      "fathom-web",
			ClientSecret:  "secret",
			Scopes:        "openid profile email groups",
			GroupsClaim:   "groups",
			EmailClaim:    "email",
			NameClaim:     "name",
			UsernameClaim: "preferred_username",
			AdminGroup:    "fathom-admins",
			UserGroup:     "fathom-users",
			ViewerGroup:   "fathom-viewers",
			TeamPrefix:    "fathom-team-",
			AutoProvision: true,
			FromEnv:       map[string]bool{"issuer": true},
		},
	}
	svc := service.New(st, cfg)
	mux := http.NewServeMux()
	web.Register(mux, web.Deps{
		Service:   svc,
		Config:    cfg,
		OIDCReady: func(context.Context) bool { return true },
		Auth: func(r *http.Request) (domain.Principal, bool) {
			c, err := r.Cookie("fathom_session")
			if err != nil || c.Value == "" {
				return domain.Principal{}, false
			}
			p, err := svc.AuthenticateSession(r.Context(), c.Value)
			if err != nil {
				return domain.Principal{}, false
			}
			return p, true
		},
	})

	h := &testHarness{svc: svc, cfg: cfg, mux: mux}
	owner := h.loginUser(t, "sub-500", "u500", "u500@example.com", "User 500", []string{"fathom-users"})
	ownerP, _ := svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := svc.CreateWebsite(context.Background(), ownerP, "Err Site", "err.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	base := "/websites/" + site.ID.String()
	for _, path := range []string{
		base,
		base + "/realtime",
		base + "/events",
		base + "/export",
		base + "/segments",
		base + "/annotations",
	} {
		rr := doReq(t, mux, http.MethodGet, path, owner.RawSessionToken, nil)
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("GET %s status = %d, want 500", path, rr.Code)
		}
		body := rr.Body.String()
		if strings.Contains(body, "dial tcp") || strings.Contains(body, "5432") || strings.Contains(body, "connection refused") {
			t.Fatalf("GET %s leaked internal error details: %q", path, body)
		}
		if !strings.Contains(body, "internal server error") {
			t.Fatalf("GET %s body = %q, want 'internal server error'", path, body)
		}
	}
}
