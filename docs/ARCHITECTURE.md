# Fathom Architecture

Fathom is a single-binary, privacy-first web and product analytics platform written in **Go 1.27** (`net/http`), backed by **PostgreSQL 17**, and rendered via server-side Go `html/template` and **Vanilla JS** (`internal/web/static/app.js`).

## 1. System Shape

```
                   +-----------------------------------------------------------------------------+
                   |                            Fathom Single Binary                           |
                   |                                                                           |
  Browser ---------+--> UI Handlers (html/template, i18n, CSRF, cookie)                        |
  API / MCP -------+--> REST & /mcp Handlers (Bearer API key, RBAC)                            |
  Tracker / Pixel -+--> Ingestion Pipeline (bot-first, GeoIP, UA)                              |
                   |                           |                                               |
                   |    +--------------+-------+--------+--------------------+--------+--------+---------+
                   |    v              v                v                    v        v        v         v
                   | MetadataStore  EventIngestor  AnalyticsStore   EventSessionStore ReportStore LinkPixelBoardShareStore ReplayErrorStore
                   |  (Postgres)    (PG v1 / CH?)   (PG v1 / CH?)     (PG v1 / CH?)   (PG v1 / CH?)  (Postgres)            (Postgres)
                   +----+--------------+----------------+--------------------+--------+--------+---------+
                        |              |                |                    |
                        +--------------+----------------+--------------------+
                                                        v
                                               PostgreSQL 17 (v1)
                                     [Optional future: ClickHouse / Kafka]
```

### Dependency Direction
`cmd/fathom` → `internal/server` → `internal/web`, `internal/httpapi`, `internal/mcp`, `internal/ingest`, `internal/tracker` → `internal/service` (auth, RBAC, analytics, i18n) → `internal/store` (interfaces) + `internal/export` → `internal/store/postgres` (implementations).
Handlers and templates **never** import SQL drivers or dialect builders directly.

---

## 2. Request Lifecycles

### A. Ingestion Hot Path (`/api/send`, `/api/batch`, `/api/record`, `/p/{slug}`, `/q/{slug}`)
Designed to reject junk traffic before spending CPU or database I/O:
1. **CORS & Method Guard:** Wildcard `Access-Control-Allow-Origin: *` is scoped **exclusively** to collection endpoints and public scripts (`/api/send`, `/api/batch`, `/api/record`, `/script.js`, `/recorder.js`).
2. **Body Size Cap & Parse:** Hard-bounded body reader (e.g., 64 KB for `/api/send`, 1 MB for `/api/record` & `/api/batch`).
3. **Bot & IP/ASN Filter First:** Evaluate `isbot(User-Agent)` and CIDR/`IGNORE_IP`/ASN blocklists *before* running GeoIP lookups, User-Agent parsing, or session UUID derivation. Rejected hits immediately return `{ "beep": "boop" }` with zero DB writes.
4. **Enrichment (Single-Pass):** Single lightweight Go UA parser (`browser`, `os`, `device`) + in-memory MaxMind GeoLite2 lookup (`country`, `region`, `city`, honoring CDN headers when configured behind `TRUSTED_PROXIES`).
5. **Deterministic Privacy Session Derivation:** Compute monthly/daily/weekly rotated `session_id` (UUIDv5 over `website_id`, IP, UA, salt, `FATHOM_APP_SECRET`) and 30-minute rolling `visit_id`.
6. **Batched Ingestion & Short-Link/Pixel Collection:** Both `/api/send` and `/api/batch` normalize payloads into `[]EventEnvelope` slices and hand them to `EventIngestor` — eliminating synthetic `Request` loops and enabling bulk `pgx.CopyFrom` / multi-row inserts. Public `GET /q/{slug}` (302 redirect) and `GET /p/{slug}` (43-byte 1×1 transparent GIF89a) run the same bot-first, IP/ASN block, UA, and GeoIP pipeline and record hits directly into `link_events` / `pixel_events` via `LinkPixelBoardShareStore` with `Cache-Control: no-store` and zero auth cookies.
7. **Bounded Replay Compression & Phase 7 Ingestion (`/api/record`, `/api/send` `type:"error"`):** `POST /api/record` (1 MB cap, `x-fathom-cache` HMAC verification, max 200 items per chunk) writes click/scroll heatmap events and enqueues replay chunks onto a bounded `RecordWorkerPool` (`internal/ingest/record.go`, default `4` workers / `256` queue slots via `FATHOM_RECORD_WORKERS` & `FATHOM_RECORD_QUEUE_SIZE`) using a `sync.Pool` of `gzip.Writer`s and draining gracefully on shutdown (`503` if saturated). `POST /api/send` `type:"error"` (`48 KB` cap) routes through `Service.IngestError`, which enforces a per-website per-minute quota (`FATHOM_ERRORS_PER_MINUTE`, default `120`, returning `429` + `Retry-After: 60`), scrubs PII (`ScrubPII` + `scrubJSONRaw`), parses up to 50 V8/Firefox/Safari frames (`ParseStackTrace`), and computes deterministic v1 SHA-256 fingerprints (`ComputeErrorFingerprint`).

### B. Browser Server-Rendered UI Path (100% OIDC)
1. **OIDC Login & Group Sync:** Browser authentication is 100% OpenID Connect (Authorization Code + PKCE `S256` + `state` + `nonce`, e.g., via Passage), with zero local passwords or local TOTP. On callback, Fathom verifies the ID token, syncs the user's global role (`admin` / `user` / `view-only`) from the IdP's configured `groups` claim (`fathom-admins`, `fathom-users`, `fathom-viewers`), and syncs `fathom-team-*` team memberships.
2. **Session Cookie Auth:** Successful OIDC callback sets an `HttpOnly; Secure; SameSite=Lax` opaque session cookie (stored SHA-256 hashed in PostgreSQL). `localStorage` is never used for session credentials.
3. **CSRF Protection:** All mutating browser requests verify `Origin` / `Sec-Fetch-Site` plus a synchronizer CSRF token.
4. **Server-Side Localization (`en-US`, `ja-JP`, `he-IL`):** Locale is resolved server-side from user preference / cookie / `Accept-Language`. The server renders `<html lang="..." dir="rtl|ltr">` directly and wraps embedded LTR tokens (URLs, domains, stack traces, metric deltas, code snippets) in `<bdi dir="ltr">`.
5. **URL-Driven Server Templates & Vanilla JS Progressive Enhancement:** Filters, date ranges, comparisons, chart modes, breakdown tabs, and saved segment/cohort selections live in URL query parameters. Every page renders complete HTML on the server via Go `html/template` (`internal/web`), while Vanilla JS (`internal/web/static/app.js`) progressively enhances the UI with `Cmd+K`/`Ctrl+K` site switching, trajectory chart & world map tooltips, click-to-filter navigation, and 10-second realtime `fetch` polling (`/api/realtime/{websiteId}`) with pause/resume controls.

### C. Programmatic REST API & MCP Path (`/api/*`, `/mcp`)
1. **Bearer API Keys:** `Authorization: Bearer fathom_<token>` authenticates against SHA-256 hashed `api_keys` rows without per-request PBKDF2 work.
2. **Default-Deny RBAC:** Global roles (`admin`, `user`, `view-only`) and team roles (`team-owner`, `team-manager`, `team-member`, `team-view-only`) are evaluated in the service layer. Callers receive `404` for resources they may not view.
3. **Phase 3 Analytics API, Filter Grammar, Export & World Map Coverage:**
   - **Analytics Endpoints:** `GET /api/websites/{websiteId}/stats`, `/pageviews`, `/metrics`, `/metrics/expanded`, `/values`, `/active`, `/daterange`, `/export`, `GET /api/realtime/{websiteId}`, and CRUD endpoints under `/api/websites/{websiteId}/segments`, `/cohorts`, and `/annotations`.
   - **Filter Grammar:** Web UI URLs use repeatable `filter=field:op:value` (plus shorthand `?country=US`) with `segmentId`/`cohortId`, while REST API endpoints accept `field=op.value` (or `field=value` for `eq`), typed property filters `epfN=<dataType>.<op>.<key>.<value>` (event) and `spfN=<dataType>.<op>.<key>.<value>` (session), `match=all|any`, `segment=<uuid>`, `cohort=<uuid>`, and `excludeBounce=true|1`. Every predicate compiles via `internal/store/postgres/filter_builder.go` into parameterized SQL (`$1, $2, ...`) with zero string interpolation of user values.
   - **CSV/ZIP Export Schema (`internal/export`):** All CSV cells are sanitized against spreadsheet formula injection (`SanitizeCSVCell` prefixes leading `=`, `+`, `-`, `@`, `\t`, or `\r` with `'`). `GET /api/websites/{websiteId}/export` returns either a raw ZIP (`?format=zip`) or JSON `{"zip": "<base64>"}` containing 7 `x,y` metric CSVs (`events.csv`, `pages.csv`, `referrers.csv`, `browsers.csv`, `os.csv`, `devices.csv`, `countries.csv`); the UI route `GET /websites/{websiteId}/export` streams a ZIP containing `summary.csv`, `timeseries.csv`, and expanded breakdown CSVs (`pages.csv`, `referrers.csv`, `countries.csv`, `browsers.csv`, `channels.csv`, `events.csv`).
   - **Stylized World Map & Full ISO Coverage:** `internal/web/worldmap.go` renders a stylized continent silhouette with 11 interactive choropleth country shapes (`CA`, `US`, `BR`, `GB`, `FR`, `NL`, `DE`, `IL`, `IN`, `JP`, `AU`) supporting localized tooltips and click-to-filter (`filter=country:eq:<code>`), while `/api/websites/{websiteId}/metrics?type=country`, the Countries breakdown table, and `country` filter predicates cover **all** ISO-3166 alpha-2 country codes.
4. **Phase 4 Events, Sessions, Property Pivots & Session Stitching:**
   - **Events & Event Data Endpoints:** `GET /api/websites/{websiteId}/events`, `/events/series`, `/events/stats`, `/event-data`, `/event-data/events`, `/event-data/fields`, `/event-data/properties`, `/event-data/stats`, `/event-data/values`, `/event-data/{eventId}`, `/event-data-pivot`, and `/event-data-pivot/{array-series,date-series,numeric-series,numeric-stats,property-series}`.
   - **Sessions & Session Data Endpoints:** `GET /api/websites/{websiteId}/sessions`, `/sessions/stats`, `/sessions/weekly`, `/sessions/{sessionId}`, `DELETE /api/websites/{websiteId}/sessions/{sessionId}`, `GET /api/websites/{websiteId}/sessions/{sessionId}/activity`, `/sessions/{sessionId}/properties`, `/session-data/properties`, `/session-data/values`, `/session-data-pivot`, and `/session-data/{stats,array-series,date-series,numeric-series,numeric-stats,property-series}`.
   - **Identity Stitching & Store Seam:** `session_links` stitching connects anonymous `session_id` records across `distinct_id` values with an identity collision guard in `/sessions/{sessionId}/activity`, backed by `EventSessionStore` (`internal/store/events_sessions.go`).
5. **Phase 5 Product Analytics Reports (`ReportStore`):**
   - **Funnels & Goals CRUD + Analytics:** `/api/websites/{websiteId}/funnels*` (saved CRUD, `/stats`, `/chart`, `/breakdown`, `/times`, plus ad-hoc `/funnels/stats`) and `/api/websites/{websiteId}/goals*` (saved CRUD, `/stats`, `/summary`, `/chart`, `/breakdown`, plus ad-hoc `/goals/stats`).
   - **Product Intelligence, Revenue & Core Web Vitals:** `GET /api/websites/{websiteId}/journeys`, `/retention`, `/breakdown`, `/attribution`, `/utm/metrics`, `/revenue/{stats,chart,metrics,sessions}`, and `/performance/{stats,chart,metrics}` (`lcp`, `inp`, `cls`, `fcp`, `ttfb`), plus the Astral Observatory Reports UI at `/websites/{websiteId}/reports` (`internal/web/reports.go`, `internal/web/templates/website_reports.html`).
   - **Revenue AOV & ARPU Definitions (Umami v3.5 Parity):** `GetRevenueStats` computes `Sum = sum(revenue)` across all matched `revenues` rows for the currency (including negative refund rows), `Count = count(revenue > 0)` (positive orders only, excluding refunds and zero-amount rows), `Average = Sum / Count` when `Count > 0` (`0` otherwise), `UniqueCount = count(distinct session_id)` across all matched revenue rows (including refunds), and `ARPU = Sum / total_filtered_sessions` when `total_filtered_sessions > 0` (`0` otherwise), where `total_filtered_sessions` is the count of distinct sessions matching the analytics filter (`event_type != 5`).
6. **Phase 6 Links, Pixels, Custom Boards, Home Dashboard & Public Shares (`LinkPixelBoardShareStore`):**
   - **Links & Pixels:** `/api/links*` and `/api/pixels*` CRUD, team listing, 12-hour list sparklines (`/charts`, capped at 50 IDs), stats, pageviews, breakdown metrics, and date range endpoints, backed by `links`, `pixels`, `link_events`, and `pixel_events`.
   - **Boards & Home Dashboard:** `/api/boards*` (including `/clone`) and `/api/dashboard` (`board_type = 'dashboard'`) with strict personal/team ownership validation across referenced websites, links, and pixels.
   - **Public Shares & HMAC Token Verification:** `GET /share/{slug}` and `/api/share/{slug}*` (`/stats`, `/pageviews`, `/metrics`, `/daterange`, `/board`) operate without auth cookies. Tokens are HMAC-SHA256 signed (`FATHOM_APP_SECRET` or per-process CSPRNG fallback), bound to `slug` + `shareId` + entity identity, and revalidated against live database state on every request (`VerifyPublicShareToken`), re-scoping board entities against active ownership and blocking `sessions` / `distinctId` on board shares.
7. **Phase 7 Replays, Heatmaps, Error Tracking & Streamable HTTP `/mcp` (`ReplayErrorStore`):**
   - **Replay Isolation (`<iframe sandbox="" referrerpolicy="no-referrer">`):** Fathom's bespoke zero-CDN `/recorder.js` captures DOM snapshots and `MutationObserver` events directly without external libraries. In the UI, `website_replay_detail.html` renders replay playback inside an isolated `<iframe id="replayViewportFrame" sandbox="" referrerpolicy="no-referrer">` CSP-hardened DOM snapshot/mutation replay player (without `allow-scripts` or `allow-same-origin`), and `internal/web/static/app.js` strips blocked tags (`script`, `iframe`, `object`, `embed`, etc.), `on*` event attributes, `srcdoc`, and unsafe URL schemes before setting `srcdoc`.
   - **Direct Service Calls for `/mcp`:** When `FATHOM_MCP_ENABLED=true`, `internal/mcp/mcp.go` mounts Streamable HTTP (`2025-03-26`) `GET/POST/DELETE /mcp` (returning `404` when disabled), enforces Bearer API key authentication (`Authorization: Bearer fathom_<token>`, no cookie fallback), and executes 23 read-only analytics tools directly against `*service.Service` with zero HTTP loopback calls.

---

## 3. Clean-Room PostgreSQL Schema Design

Fathom writes a clean-room PostgreSQL schema (`internal/store/postgres/migrations/0001_init.sql` through `0009_phase7_indexes.sql`, including `0004_events_sessions_indexes.sql`, `0005_product_reports.sql`, `0006_events_index_tuning.sql`, `0007_links_pixels_boards_shares.sql`, `0008_replays_errors.sql`, and `0009_phase7_indexes.sql` adding `website_events(website_id, visit_id)` and `0008` FK indexes) instead of carrying over Prisma's `relationMode = "prisma"` compromises:

- **Real Foreign Keys & Cascades:** Every child metadata and analytical table (`user_sessions`, `api_keys`, `team_users`, `user_pinned_websites`, `funnels`, `goals`, `segments`, `cohorts`, `annotations`, `links`, `pixels`, `boards`, `shares`, `sessions`, `session_links`, `website_events`, `event_data`, `session_data`, `revenues`, `link_events`, `pixel_events`, `session_replays`, `saved_replays`, `heatmap_events`, `error_issues`, `error_events`, `error_rate_limits`) declares real PostgreSQL `REFERENCES ... ON DELETE CASCADE` constraints (with `ON DELETE RESTRICT` on `websites.created_by` and `ON DELETE SET NULL` on `annotations.user_id`, `saved_replays.user_id`, and `error_issues.resolved_by`).
- **Website Reset Cascades:** `Store.ResetWebsiteData` (`internal/store/postgres/ingestor.go`) deletes all analytical and Phase 7 rows for the target `website_id` inside a single transaction (`revenues`, `event_data`, `website_events`, `session_data`, `session_links`, `saved_replays`, `session_replays`, `heatmap_events`, `error_events`, `error_issues`, `error_rate_limits`, `sessions`) and advances `websites.reset_at`.
- **Consistent UUIDs & Non-Null Timestamps:** All primary keys use `uuid` (application-generated UUIDv4); all `created_at` / `updated_at` columns are `timestamptz NOT NULL`.
- **Dedicated Typed Tables:** Separate `funnels`, `goals`, `segments`, `cohorts`, `annotations`, `links`, `pixels`, and `boards` (`board_type IN ('dashboard', 'mixed', 'website', 'pixel', 'link')`, with partial unique index for per-user home dashboards) replace Umami's overloaded legacy `report` and `segment` tables.
- **Explicit Share Targets:** `shares` uses explicit nullable typed FK columns (`website_id`, `link_id`, `pixel_id`, `board_id`) with a `CHECK` constraint enforcing exactly one non-null target, giving database-enforced `ON DELETE CASCADE`.
- **Unique & Normalized Constraints:** `team_users` enforces `UNIQUE (team_id, user_id)`; `users` enforces `UNIQUE (oidc_issuer, oidc_subject)`; `session_links` enforces `PRIMARY KEY (website_id, distinct_id, session_id)`; redundant duplicate indexes are removed.
- **Non-Partitioned v1 Schema with Lean Composite Indexes:** In v1, analytical tables (`sessions`, `session_links`, `website_events`, `event_data`, `session_data`, `revenues`, `link_events`, `pixel_events`, `session_replays`, `heatmap_events`, `error_issues`, `error_events`) are standard non-partitioned PostgreSQL tables paired with targeted composite and partial B-tree indexes (e.g., `(website_id, created_at)`, `(website_id, visit_id)` via `0009_phase7_indexes.sql`, `(website_id, session_id, created_at)`, `(website_id, event_type, created_at)`, `(link_id, created_at)`, `(pixel_id, created_at)`, `0008` foreign-key indexes, and partial `WHERE event_type = 2` / `WHERE distinct_id <> ''`), keeping v1 migrations simple and foreign-key integrity strict while leaving declarative monthly range partitioning as a future scale optimization.
- **Single Deletion Policy:** Consistent hard-delete with `ON DELETE CASCADE` (plus `reset_at` watermark filtering for website data resets), eliminating `CLOUD_MODE` soft-delete divergence.

---

## 4. Storage & Extensibility Seams (`internal/store`)

To keep PostgreSQL rock-solid on day one while leaving clean room for optional ClickHouse and Kafka later, handlers and services depend solely on seven interfaces (`internal/store/events_sessions.go` adds `EventSessionStore`, `internal/store/reports.go` adds `ReportStore`, `internal/store/links_pixels_boards_shares.go` adds `LinkPixelBoardShareStore`, and `internal/store/replays_errors.go` adds `ReplayErrorStore` alongside `MetadataStore`, `EventIngestor`, and `AnalyticsStore`):

```go
type MetadataStore interface {
    // Users, user_sessions, API keys, teams, websites, pins,
    // segments, cohorts, annotations, app_setting.
}

type EventIngestor interface {
    IngestEvents(ctx context.Context, batch []EventEnvelope) error
    IngestIdentify(ctx context.Context, batch []IdentifyEnvelope) error
    ClaimAnonymousSession(ctx context.Context, req ClaimSessionRequest) (bool, error)
    ResetWebsiteData(ctx context.Context, websiteID uuid.UUID, resetAt time.Time) error
}

type AnalyticsStore interface {
    ResetWebsiteData(ctx context.Context, websiteID uuid.UUID, resetAt time.Time) error
    GetWebsiteStats(ctx context.Context, filter AnalyticsFilter) (domain.StatsSummary, error)
    GetPageviewsSeries(ctx context.Context, filter AnalyticsFilter) (domain.PageviewsSeries, error)
    GetMetrics(ctx context.Context, metricType string, filter AnalyticsFilter) ([]domain.MetricRow, error)
    GetExpandedMetrics(ctx context.Context, metricType string, filter AnalyticsFilter) ([]domain.ExpandedMetricRow, error)
    GetValues(ctx context.Context, field string, filter AnalyticsFilter) ([]domain.ValueRow, error)
    GetActiveVisitors(ctx context.Context, websiteID uuid.UUID, since time.Time) (int64, error)
    GetDateRange(ctx context.Context, websiteID uuid.UUID) (domain.DateRange, error)
    GetRealtimeActivity(ctx context.Context, filter AnalyticsFilter) (domain.RealtimeData, error)
}

type EventSessionStore interface {
    // Phase 4 events, event_data pivots, sessions, weekly heatmap, session_links stitching, and session_data pivots
    // (defined in internal/store/events_sessions.go).
    ListWebsiteEvents(ctx context.Context, f AnalyticsFilter, page, pageSize, maxResults int) ([]domain.WebsiteEventRow, int, bool, error)
    GetEventsSeries(ctx context.Context, f AnalyticsFilter) ([]domain.EventSeriesPoint, error)
    GetWebsiteEventStats(ctx context.Context, f AnalyticsFilter) (domain.EventStatsSummary, error)
    ListEventData(ctx context.Context, f AnalyticsFilter, page, pageSize int) ([]domain.EventDataGroup, int, error)
    GetEventDataPivot(ctx context.Context, f AnalyticsFilter, pq PivotQuery, page, pageSize int) ([]domain.DataPivotRow, int, error)
    ListWebsiteSessions(ctx context.Context, f AnalyticsFilter, page, pageSize, maxResults int) ([]domain.WebsiteSessionRow, int, bool, error)
    GetWebsiteSessionStats(ctx context.Context, f AnalyticsFilter) (domain.SessionStats, error)
    GetWeeklyTraffic(ctx context.Context, f AnalyticsFilter) ([7][24]int64, error)
    GetWebsiteSession(ctx context.Context, websiteID, sessionID uuid.UUID) (domain.WebsiteSessionDetail, error)
    DeleteWebsiteSession(ctx context.Context, websiteID, sessionID uuid.UUID) error
    GetSessionActivity(ctx context.Context, websiteID uuid.UUID, sessionIDs []uuid.UUID, startAt, endAt time.Time) ([]domain.SessionActivityRow, error)
    GetSessionDataPivot(ctx context.Context, f AnalyticsFilter, pq PivotQuery, page, pageSize int) ([]domain.DataPivotRow, int, error)
}

type ReportStore interface {
    // Phase 5 funnels, goals, journeys, retention, breakdown, attribution, UTM, revenue, and Core Web Vitals
    // (defined in internal/store/reports.go).
}

type LinkPixelBoardShareStore interface {
    // Phase 6 links, pixels, link_events, pixel_events, boards, home dashboards, and public shares
    // (defined in internal/store/links_pixels_boards_shares.go).
}

type ReplayErrorStore interface {
    // Phase 7 recorder config, session_replays, saved_replays, heatmap_events, error_issues, error_events, and error_rate_limits
    // (defined in internal/store/replays_errors.go).
}
```

### Why This Seam Works for Future ClickHouse & Kafka
1. **`EventEnvelope` is always denormalized:** It carries both event fields (`url_path`, `referrer`, `event_name`, `properties`, `revenue`) and derived session attributes (`browser`, `os`, `device`, `screen`, `language`, `country`, `region`, `city`, `distinct_id`). `PostgresIngestor` upserts `sessions` and inserts `website_events` inside Postgres; a future `ClickHouseIngestor` writes straight to ClickHouse's denormalized `website_events` table; a future `KafkaIngestor` serializes the batch onto Kafka topics — all with **zero** `if clickhouseEnabled` branches in HTTP handlers.
2. **`AnalyticsFilter` AST:** Analytics readers accept a typed `AnalyticsFilter` struct (time range, unit, IANA timezone, column predicates, event/session property predicates, cohort criteria, `excludeBounce`, pagination/sort) instead of raw SQL fragments. Each backend translates the AST safely with parameterized queries.

---

## 5. Trust Boundaries & Outbound Network Policy

- **Untrusted Inputs:** Tracker payloads, query parameters, `User-Agent`, `Referer`, `X-Forwarded-For` (trusted only from configured `FATHOM_TRUSTED_PROXIES`), share slugs, and error stack frames.
- **Output Escaping:** All HTML renders through Go's `html/template` contextual auto-escaper; bespoke zero-CDN `recorder.js` DOM snapshot/mutation replay payloads are sanitized and rendered inside an isolated `<iframe sandbox="" referrerpolicy="no-referrer">` CSP-hardened replay player (never evaluated as HTML/script inside the Fathom admin origin), and error stack traces are strictly escaped.
- **Zero Outbound Requests:** Fathom makes **no** outbound HTTP requests (no build telemetry, no update checks, no hidden tracking pixels, no external CDNs).
