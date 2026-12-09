# Plan 0001: Fathom — Full Umami v3.5 Non-Cloud Parity Rewrite

## Scope & Principles

- **Goal:** Full functional parity with non-Cloud Umami v3.5.1 in clean-room **Go 1.27 + PostgreSQL 17 + HTMX + Vanilla JS**.
- **Explicitly Excluded:** Umami Cloud billing/Stripe, Google Ads, Search Console, Vercel feature flags, outbound telemetry/update pings, legacy `/compat/api/reports/*`, and ClickHouse/Kafka drivers in v1 (clean interfaces preserved for Phase 8+ extensions).
- **Locales (v1):** `en-US`, `ja-JP`, `he-IL` (covering LTR, CJK, and RTL).
- **Rule:** Every phase lands via vertical slices on its own branch, passes `make check`, and updates `docs/` and `PRODUCT-CHECKLIST.md`.

---

## Phased Roadmap & Gates

### Phase 0 — Repository Bootstrap & Harness *(Completed)*
- **Deliverables:** Baseline repo (`LICENSE`, `NOTICE`, `AGENTS.md`, `CODE_OF_CONDUCT.md`, `PRODUCT-CHECKLIST.md`, `Makefile`, `scripts/`), Go 1.27 HTTP skeleton (`/healthz`), `Dockerfile`, `docker-compose.yml`, dual-forge CI/nightly/release workflows, `docs/ARCHITECTURE.md`, `docs/OPERATIONS.md`, `ADR-0001`, and Plans `0001` & `0002`.
- **Gate:** `make check` passes; repository created and pushed to `github.com/crueber/fathom`.

### Phase 0.5 — UI Design Plan & 4-Mockup Critique Rounds *(Completed)*
- **Deliverables:** `docs/PLANS/0002-ui-design-plan.md` + 4 distinct standalone interactive HTML mockups (`docs/mockups/01..04-*.html` + `index.html`) supporting Light/Dark themes and `en-US`/`ja-JP`/`he-IL` (RTL) switching across Overview, Realtime, Events, Funnels, and Errors views.
- **Gate:** Critique rounds completed and design direction + token system locked by owner before writing production Go `html/template` views.

### Phase 1 — Schema, 100% OIDC Auth, Group Admin Control, API Keys, Teams & RBAC *(Completed)*
- **Database:** Embedded numbered PostgreSQL migrations (`0001_init.sql`) with real FKs, `ON DELETE CASCADE`, `app_setting`, `users` (`UNIQUE(oidc_issuer, oidc_subject)` — zero local passwords or 2FA tables), `user_session`, `api_key`, `teams` (`oidc_group`), `team_users` (`UNIQUE(team_id, user_id)`, `source` `'local'|'oidc'`), `websites`, `user_pinned_websites`, and clean typed metadata tables.
- **Auth & Security:** 100% OIDC (Authorization Code + PKCE `S256`, `state`, `nonce`, Passage-aligned), `HttpOnly; Secure; SameSite=Lax` opaque sessions, CSRF middleware, IdP group-driven global roles (`fathom-admins`/`fathom-users`/`fathom-viewers`) & `fathom-team-*` team membership sync, `/admin/sso` group & policy control, and Bearer personal API keys (`fathom_*`) for programmatic `/api/*` and `/mcp`.
- **Features & Endpoints:** `/auth/oidc/{login,callback}`, `/logout`, `/api/heartbeat`, `/api/auth/{verify,logout}`, `/api/me{,/api-keys,/websites}`, `/api/users/*`, `/api/teams/*` (including invite `accessCode` join), `/api/websites/*` (including `pin`), `/api/admin/{users,teams,websites,sso}` + Astral Observatory HTMX UI pages.
- **Gate:** Integration tests against real Postgres covering OIDC login/group role sync, RBAC default-deny (`404`), CSRF rejection, and `<= 10` Go dependencies.

### Phase 2 — Websites, High-Throughput Ingestion & Zero-Dep Tracker *(Completed)*
- **Ingestion:** `EventIngestor` interface + `PostgresIngestor` with `CopyFrom` / batched writes. `POST /api/send` (`event`, `identify`, `performance`, `error`), `POST /api/batch` (up to 500 items, single bulk pipeline). Bot (`isbot`) & IP/CIDR/ASN blocklists evaluated **before** GeoIP (`MaxMind`) & single Go UA parsing. Monthly/daily/weekly salt-rotated deterministic `session_id` & 30-min `visit_id`, plus advisory-lock anonymous-to-identified claiming.
- **Tracker:** Clean zero-dependency `script.js` (pageviews, SPA `history` hooks, `data-fathom-event*`, `identify()`, Core Web Vitals `TTFB/FCP/LCP/CLS/INP`, optional error capture, DNT, `beforeSend`) + configurable script alias & endpoint routes.
- **Websites:** CRUD, reset, team/user transfer, list sparklines (`/api/websites/*`).
- **Gate:** Benchmarks verifying pre-DB ingestion `< 10 ms` p99, bot short-circuit zero-allocation/zero-DB path, and E2E tracker delivery into Postgres.

### Phase 3 — Core Traffic Analytics, Universal Filter AST, Segments, Cohorts & Annotations *(Completed)*
- **Analytics Engine:** `AnalyticsFilter` AST + `AnalyticsStore` implementation on Postgres.
- **Features & Endpoints:** Overview stats (visitors, visits, pageviews, bounces, totaltime), Pageviews/Sessions time series, Compare mode (`prev` / `yoy`), DateRange bounds, Active visitors, Metrics + Expanded Metrics, Values across all 16 event & 9 session dimensions + Channels + Grouped Domains, Realtime 30-minute rolling view (Vanilla JS `fetch` 10s polling with pause/resume), streaming CSV/ZIP Export, plus dedicated `segments`, `cohorts`, and `annotations` CRUD & filtering.
- **UI:** Overview dashboard, interactive chart & SVG choropleth world map, filter builder, realtime feed, `en-US`/`ja-JP`/`he-IL` localized formatting.
- **Gate:** Filter AST contract tests verifying SQL parameterization (zero SQL injection) and parity against Umami v3.5 metric formulas (bounce rate, average duration, compare deltas).

### Phase 4 — Events, Sessions & Property Pivots *(Completed)*
- **Features & Endpoints:**
  - Events list, `/events/series`, `/events/stats`, `/event-data/{events,fields,properties,stats,values,[eventId]}`, and `/event-data-pivot/*` (array, date, numeric, property series & numeric stats).
  - Sessions list, `/sessions/stats`, `/sessions/weekly` (7×24 activity matrix), `/sessions/[sessionId]` detail & activity timeline, `session_link` (`distinctId`), and `/session-data/*` + `/session-data-pivot`.
- **Gate:** Tests covering typed EAV property queries (`string`, `number`, `date`, `array`), weekly timezone-aware bucketing, and session identity linking.

### Phase 5 — Product Analytics Reports *(Completed)*
- **Dedicated Schema & Endpoints:**
  - **Funnels:** Dedicated `funnel` table; ordered and strict-order step conversion + breakdown (`/funnels/*`).
  - **Goals:** Dedicated `goal` table; path and event goal progress + breakdown (`/goals/*`).
  - **Journeys, Retention, Breakdown, Attribution, UTM:** Multi-step user path visualization, N-day/week cohort retention matrix, multi-dimension breakdown, first/last-touch attribution, and UTM campaign metrics.
  - **Revenue & Web Performance:** `revenue` analytics (`stats`, `chart`, `metrics`, `sessions` across 53 currencies) and Core Web Vitals (`lcp`, `inp`, `cls`, `fcp`, `ttfb` percentiles & ratings).
- **Gate:** Golden dataset tests validating funnel strict vs ordered math, retention cohort percentages, revenue currency aggregation, and p75 Web Vitals calculations.

### Phase 6 — Short Links, Tracking Pixels, Custom Boards & Public Shares *(Completed)*
- **Features & Endpoints:**
  - Short Links (`GET /q/{slug}` 302 redirect + `LinkPixelBoardShareStore.RecordLinkEvent`, `/api/links/*`).
  - Tracking Pixels (`GET /p/{slug}` 1×1 transparent GIF + `LinkPixelBoardShareStore.RecordPixelEvent`, `/api/pixels/*`).
  - Custom Boards & Home Dashboard (`/api/boards/*` incl. clone, `/api/dashboard`).
  - Public Shares: Typed FK `shares` table supporting Websites (toggleable sections), Links, Pixels, and Boards at `/share/{slug}` and `/api/share/{slug}/*` with HMAC-SHA256 scoped tokens and zero auth cookies.
- **Gate:** Security tests proving share viewers cannot access unshared entity IDs (`404`) or mutate state.

### Phase 7 — Session Replays, Heatmaps, Error Tracking, MCP & Release Hardening *(Implementation Milestones Completed — Release Gates & Production Deploy Pending Owner)*
- **Session Replays & Heatmaps:** Bespoke zero-dependency `/recorder.js` (`internal/tracker/recorder.js` with DOM snapshot/mutation capture, `strict`/`balanced`/`minimal` masking, `blockSelector`, click/scroll heatmaps, and `error`/`unhandledrejection` capture), `POST /api/record` bounded gzip `RecordWorkerPool`, public `GET /api/websites/{id}/recorder` (`Cache-Control: public, max-age=300`), authenticated `GET /api/websites/{id}/recorder/config` and CSRF-protected `PATCH /api/websites/{id}/recorder`, saved replays, strictly isolated `<iframe sandbox="" referrerpolicy="no-referrer">` CSP-hardened DOM snapshot/mutation replay player with client-side HTML/attribute sanitizer, and scroll & click heatmap views (`0008_replays_errors.sql`, `0009_phase7_indexes.sql`, `ReplayErrorStore`).
- **Error Tracking:** `error_issues` + `error_events` + `error_rate_limits`, `POST /api/send` (`type:"error"`, `48 KB` cap) with PII scrubbing (`ScrubPII`), V8/Firefox/Safari stack parsing (`ParseStackTrace`), deterministic v1 SHA-256 fingerprinting (`ComputeErrorFingerprint`), `429 Retry-After: 60` rate limiting (`FATHOM_ERRORS_PER_MINUTE`), and issue resolution/ignore workflow (`/api/websites/{id}/errors/*`).
- **Remote MCP Endpoint:** `GET/POST/DELETE /mcp` Streamable HTTP (`2025-03-26`, `FATHOM_MCP_ENABLED`) calling `*service.Service` directly with Bearer API key RBAC across 23 read-only tools.
- **Hardening (Codebase):** Added `/robots.txt`, `/favicon.svg` + `/static/favicon.svg`, branded HTTP `404` boundary tests, codebase-verified items in `PRODUCT-CHECKLIST.md` (`5.`, `9.`–`12.`, `14.`–`16.`, `18.`–`20.`), and updated `v1.0.0` documentation.
- **Gate & Release Criteria:**
  - **CI & Codebase Gates:** `make check` (`fmt-check`, `lint`, `test`, `build`, `repo-check`, `product-check`), `make test-postgres` against PostgreSQL 17 (`.forgejo/workflows/ci.yml`), and Forgejo CI release gates (`.forgejo/workflows/release.yml` building `linux/amd64` + `linux/arm64` binaries with `SHA256SUMS` and container image checks).
  - **Owner / Production Deploy Gate:** Owner-supplied legal, consent, HTTPS/HSTS, and deploy answers (`PRODUCT-CHECKLIST.md` `## Answers` and items `1.`–`4.`, `6.`–`8.`, `13.`, `17.`), live-domain Lighthouse/axe accessibility & performance measurements, external link crawl, and `pg_dump` / `pg_restore` backup/restore rehearsal against the target PostgreSQL 17 deployment prior to cutting `v1.0.0`.

---

## Rejected Alternatives

- **Keeping Next.js/Node backend behind an HTMX proxy:** Leaves 1,100+ npm packages and Next.js attack surface in production.
- **Porting Umami's Prisma schema 1:1:** Perpetuates missing foreign keys, overloaded `report` JSON blobs, and 14-index write amplification.
- **Supporting ClickHouse & Kafka on day one:** Triples v1 testing matrix and complexity; clean Go interfaces preserve the extension path with zero handler lock-in.
