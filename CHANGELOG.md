# Changelog

All notable changes to Fathom will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.0.0] - 2026-12-09

### Added

- Initial repository baseline (`LICENSE`, `NOTICE`, `AGENTS.md`, `CODE_OF_CONDUCT.md`, `PRODUCT-CHECKLIST.md`, `Makefile`, `scripts/`).
- Go 1.27 HTTP server skeleton (`cmd/fathom`, `internal/server`) with `/healthz` endpoint and tests.
- Multi-stage `Dockerfile`, `docker-compose.yml`, and dual-forge CI/nightly/release workflows (`.forgejo/workflows/`, `.github/workflows/`).
- Architecture, operations, ADR-0001, Umami v3.5 rewrite plan, and UI design plan in `docs/`.
- Four interactive standalone HTML UI mockups (`docs/mockups/`) supporting dark/light themes and `en-US`, `ja-JP`, and `he-IL` (RTL) locales for Critique Round 1, plus Round 2 `r2-astral-observatory.html` with 1–2 click cross-team website switching.
- Phase 1 clean-room PostgreSQL schema & forward-only migrator (`internal/store/postgres`) with real foreign keys, `ON DELETE CASCADE`, and typed metadata tables.
- 100% OIDC authentication (`internal/oidc` PKCE `S256` + `state` + `nonce`) with IdP group-driven role mapping, `fathom-team-*` team membership sync, `/admin/sso` control panel, `HttpOnly` session cookies, CSRF enforcement, and personal Bearer API keys (`fathom_*`).
- Server-rendered i18n (`en-US`, `ja-JP`, `he-IL` RTL) and Astral Observatory UI shell (`internal/web`) with unified All Websites portfolio, Pinned Rail, `⌘K` Site Switcher, Teams, Profile, API Keys, and Admin pages.
- Phase 2 analytical PostgreSQL migration (`0002_analytics_ingestion.sql`), bulk `PostgresIngestor`, bot-first & IP/ASN/GeoIP/UA detection (`internal/detect`), high-throughput `/api/send` & `/api/batch` ingestion (`internal/ingest`), zero-dependency `/script.js` tracker (`internal/tracker`), and website edit/reset/transfer + copy-ready tracking snippet UI.
- Phase 3 core traffic analytics engine (`AnalyticsFilter` AST, parameterized Postgres queries, 15-channel attribution, grouped domains, `0003_analytics_indexes.sql`), period/compare/export (`encoding/csv` + `archive/zip`) helpers, `/api/websites/{id}/{stats,pageviews,metrics,metrics/expanded,values,active,daterange,export,segments,cohorts,annotations}` & `/api/realtime/{id}` REST endpoints, and Astral Observatory Overview, Realtime, Segments & Cohorts, Annotations, and Settings UI across `en-US`, `ja-JP`, and `he-IL` (RTL).
- Phase 4 Events & Sessions subsystem (`0004_events_sessions_indexes.sql`, `EventSessionStore` across Postgres & `MemStore`), `/api/websites/{id}/{events,events/series,events/stats,event-data*,event-data-pivot*,sessions,sessions/stats,sessions/weekly,sessions/{sessionId},sessions/{sessionId}/activity,sessions/{sessionId}/properties,session-data*,session-data-pivot}` REST endpoints, collision-guarded `session_links` stitching, and Astral Observatory Events, Sessions, 7x24 Weekly Heatmap, and Session Activity Timeline UI across `en-US`, `ja-JP`, and `he-IL` (RTL).
- Phase 5 Product Analytics Reports subsystem (`0005_product_reports.sql`, `ReportStore` across Postgres & `MemStore`), covering Funnels (ordered and strict conversion, chart, breakdown, step durations), Goals (path and event conversion, summary, chart, breakdown), Journeys, Cohort Retention, Multi-Dimension Breakdown, First/Last-Touch Attribution, UTM Metrics, multi-currency Revenue analytics, and Core Web Vitals (`lcp`, `inp`, `cls`, `fcp`, `ttfb`) under `/api/websites/{id}/{funnels,goals,journeys,retention,breakdown,attribution,utm,revenue,performance}*` and the Astral Observatory Reports UI (`/websites/{id}/reports`) across `en-US`, `ja-JP`, and `he-IL` (RTL).
- Phase 6 Short Links, Tracking Pixels, Custom Boards & Public Shares subsystem (`0007_links_pixels_boards_shares.sql`, `LinkPixelBoardShareStore` across Postgres & `MemStore`): unauthenticated `/q/{slug}` (302 redirect) and `/p/{slug}` (1×1 transparent GIF89a) collection endpoints, `/api/links*` and `/api/pixels*` CRUD & analytics, `/api/boards*` (including clone) and `/api/dashboard` portfolio summary, `/api/{websites,links,pixels,boards}/{id}/shares`, `/api/share*` + unauthenticated `/share/{slug}` and `/api/share/{slug}/{stats,pageviews,metrics,daterange,board}` with HMAC-SHA256 scoped share tokens, and 102 new localized i18n keys across `en-US`, `ja-JP`, and `he-IL` (RTL).
- Phase 7 Session Replays, Heatmaps, Error Tracking, Remote MCP & Release Hardening (`v1.0.0`):
  - Database migrations `0008_replays_errors.sql` (`websites.recorder_enabled`, `websites.replay_config`, `session_replays`, `saved_replays`, `heatmap_events`, `error_issues`, `error_events`, `error_rate_limits`) and `0009_phase7_indexes.sql` (`website_events(website_id, visit_id)` and `0008` foreign-key indexes), plus `ReplayErrorStore` across PostgreSQL and `MemStore` with full `ResetWebsiteData` cascades.
  - Zero-dependency `/recorder.js` (`internal/tracker/recorder.js`) with DOM snapshot & `MutationObserver` capture, `strict`/`balanced`/`minimal` masking, `blockSelector`, click & debounced scroll heatmaps, and `window` `error`/`unhandledrejection` capture.
  - `POST /api/record` (`internal/ingest/record.go`) backed by a bounded gzip `RecordWorkerPool` (`FATHOM_RECORD_WORKERS`, `FATHOM_RECORD_QUEUE_SIZE`) and `x-umami-cache` HMAC verification.
  - `POST /api/send` `type:"error"` (`48 KB` cap) with `ScrubPII` + recursive JSON scrubbing, V8/Firefox/Safari stack trace parsing (`ParseStackTrace`), deterministic v1 SHA-256 fingerprinting (`ComputeErrorFingerprint`), and per-website per-minute rate limiting (`FATHOM_ERRORS_PER_MINUTE`, HTTP `429` with `Retry-After: 60`).
  - REST endpoints (`GET /api/websites/{id}/recorder` public config, `GET /api/websites/{id}/recorder/config` and `PATCH /api/websites/{id}/recorder` authenticated config) and Astral Observatory UI for Website Recorder settings, Replays (with strictly isolated `<iframe sandbox="" referrerpolicy="no-referrer">` CSP-hardened DOM snapshot/mutation replay player and client-side DOM/attribute sanitizer), Click & Scroll Heatmaps, and Error Issues triage (`unresolved` / `resolved` / `ignored`).
  - Streamable HTTP `/mcp` (`2025-03-26`, `internal/mcp/mcp.go`) exposing 23 read-only analytics tools directly against `*service.Service` with Bearer API key RBAC (`FATHOM_MCP_ENABLED`, default `false` returning `404`).
  - `+157` Phase 7 i18n keys bringing all three locales (`en-US`, `ja-JP`, `he-IL` RTL) from `628` keys (including `+40` Phase 6 review localization keys) to `785` keys each.
  - Web hardening: self-hosted Astral Observatory `/favicon.svg` + `/static/favicon.svg`, default-private `GET /robots.txt` (`Disallow: /`), branded HTTP `404` HTML fallback preserving JSON `404` on `/api/*`, `/q/*`, `/p/*`, and `/mcp`, and codebase-verified hardening items in `PRODUCT-CHECKLIST.md` (with owner/production deploy checks preserved as `TODO` / `[ ]`).

### Fixed

- Forgejo CI `buildah` image push storage-driver mismatch (`--storage-driver vfs` + `--format docker`).
- Phase 4 review fixes: composite index tuning migration (`0006_events_index_tuning.sql`), git merge-conflict marker scan in `scripts/check-repo.sh`, masked 500 error handling in web handlers, and WCAG `:focus-visible` keyboard focus rings on interactive charts and heatmaps.
- Phase 5 audit fixes: enforced 1-year upper bound (`525600` minutes) on funnel `window`, UTF-8 rune-safe SVG label truncation in `BuildFunnelBarsSVG`, unified website subtabs via `buildWebsiteSubTabs`, and masked 500 error responses in web report delete handlers.
- Phase 6 audit fixes: enforced `distinctId` predicate and `sessions` metric rejection in `GetSharedMetrics` / `validateSharedQueryBase`, inactive personal board owner scoping in `collectScopedBoardEntities`, `GET /api/share/{slug}/board` endpoint, standalone `GetSharedRealtime` active-visitor loading on realtime-only website shares, `ExcludeBounce`/`Match` gating in `hasInteractiveShareFilters`, CSPRNG panic on entropy failure in `shareSigningKey`, `BoardTypeDashboard` exclusion from `DashboardSummary.BoardsCount`, 500-char URL `maxlength` in link templates, `shares` subview preservation in `app.js`, and 50-ID cap on entity chart queries.
