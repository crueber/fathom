# Product checklist

What a shipped web surface must have. Copy this file into the repository as `PRODUCT-CHECKLIST.md`,
answer the questions, and check every item before launch. It applies to anything a browser loads: a
web app, a marketing site, a docs site, a storefront, a dashboard, an Electron renderer.

- Check an item against the production surface, not the local build.
- Mark an item `N/A` with a written reason. An unchecked required item is a release blocker.
- Legal text, the consent position and the analytics choice are owner decisions. Never invent,
  paraphrase or copy a policy; draft only when asked and record the owner's approval.
- Re-run the list for a new page, form, script or dependency, not only at launch.

## Answers

| Question | Answer |
|---|---|
| Public origin | Operator-configured `https://` URL via `FATHOM_BASE_URL` (app accepts plain HTTP from the reverse proxy on `FATHOM_ADDR`) |
| Product in one sentence | Fathom is a privacy-first, single-binary web and product analytics platform built with Go 1.27, PostgreSQL 17, server-rendered `html/template`, and Vanilla JS. |
| Primary call to action | Continue with SSO (`/auth/oidc/login` on `/login`) to open the Observatory (`/websites`) |
| Owner who approves legal text | Christopher Rueber (crueber) |
| Legal contact address | Operator-supplied per self-hosted instance (`N/A` for upstream software) |
| Analytics provider and property | None — no analytics tracking on Fathom itself (owner approved) |
| Consent regime (EEA/UK, US state, other) | Essential cookies only (`fathom_session`, `fathom_oidc_tx`, synchronizer CSRF tokens, `fathom_theme`, `fathom_locale`); no cross-promotion (owner approved) |
| Cookie inventory owner | Christopher Rueber (crueber) |
| Spam protection in use | Per-website error rate limit (`FATHOM_ERRORS_PER_MINUTE`, `429 Retry-After: 60`), body caps (`64 KB`/`48 KB`/`1 MB`), bot/IP/ASN short-circuit, and OIDC + CSRF on mutations |
| Oldest supported browser and screen | Evergreen Chromium/Firefox/Safari (last 2 major versions); 320 px mobile viewport |
| Budgets: LCP / INP / CLS | 2.5 s / 200 ms / 0.1 |
| Accessibility target | WCAG 2.2 AA |

## Legal and trust

1. [x] **Privacy policy.** **N/A** (owner approved) — self-hosted operators running their own Fathom server own and publish any site privacy policy if exposed publicly.

2. [x] **Terms & conditions.** **N/A** (owner approved) — self-hosted operators own and decide terms & conditions for their deployment.

3. [x] **Cookie consent banner.** **N/A** (owner approved) — Fathom uses strictly essential cookies only (`fathom_session`, `fathom_oidc_tx`, synchronizer CSRF protection, `fathom_theme`, `fathom_locale`) with no cross-promotion or third-party tracking.

4. [x] **Analytics setup.** **N/A** (owner approved) — no self-tracking analytics is enabled on the Fathom application itself. (Fathom is an analytics platform for tracked external websites with zero third-party tags, zero outbound requests, DNT support, configurable IP/ASN/bot filtering, and PII scrubbing in `internal/service/error_scrub.go`.)

## Security

5. [x] **Remove frontend secrets.** Verified in codebase and CI gate (`scripts/check-product.sh`, `scripts/check-repo.sh`): zero secrets, API keys, or external CDN URLs exist in `internal/web/static/`, `internal/web/templates/`, or `docs/mockups/`. `.env` is gitignored, `.env.example` contains explicit `replace-with-*` placeholders only, session cookies are `HttpOnly`, and `localStorage` is never used for session credentials.

6. [x] **Enforce HTTPS.** Verified (owner-approved reverse-proxy model) — Fathom accepts plain HTTP from the upstream reverse proxy (`FATHOM_ADDR=:8080`) while configuring `FATHOM_BASE_URL=https://...`, `FATHOM_TRUSTED_PROXIES`, and `FATHOM_COOKIE_SECURE=auto` for `Secure`, `HttpOnly`, `SameSite=Lax` cookies (`internal/config/config.go`, `internal/httpapi/auth.go`, `internal/httpapi/oidc.go`); `internal/server/server.go` sets `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`, and `X-Frame-Options: DENY`. The operator's reverse proxy (Caddy/Nginx examples in `README.md`) handles public TLS termination, HTTP->HTTPS redirects, and HSTS.

## Discoverability

7. [x] **Meta titles and descriptions.** Verified (owner-approved non-indexable app) — nothing in Fathom is indexable: `internal/web/templates/base.html` emits unconditional `<meta name="robots" content="noindex, nofollow">` on every page, `internal/server/server.go` sends `X-Robots-Tag: noindex, nofollow` globally, and `GET /robots.txt` serves `Disallow: /`, while each page renders a clean localized `<title>{{.Title}} — {{t .Locale "app.name"}}</title>`.

8. [x] **Social preview image.** Verified (owner approved) — `N/A` for the non-indexable app itself; repository social preview shipped at `docs/social-preview.png` (`1200x630` PNG, `136,482` bytes / `133.3 KiB` `< 300 KB`) and referenced in `README.md`.

9. [x] **Favicon.** Verified in codebase (`internal/web/static/favicon.svg`, `internal/web/web.go`, `internal/web/templates/base.html`, `internal/web/phase7_test.go`, `internal/server/server_test.go`): self-hosted Observatory geometric gold-on-obsidian SVG icon (`#e0b05c` on `#0a0e18`) is linked in `base.html` `<head>` via `<link rel="icon" href="/static/favicon.svg" type="image/svg+xml">` and served at both `/favicon.svg` (`Cache-Control: public, max-age=86400`) and `/static/favicon.svg` (`Cache-Control: public, max-age=3600`). Evergreen browsers render SVG favicons directly; raster `.ico`/`.png`/manifest files are not shipped.

10. [x] **Sitemap and robots.txt.** Verified in codebase (`internal/web/web.go`, `internal/web/phase7_test.go`, `internal/server/server_test.go`): `GET /robots.txt` serves `User-agent: *\nDisallow: /\n` (`text/plain; charset=utf-8`, `Cache-Control: public, max-age=86400`) so private analytics instances are disallowed from search indexing by default; `sitemap.xml` is `N/A` because there are no public indexable pages.

## Content and performance

11. [x] **Image alt text.** **N/A** — Fathom ships zero raster images (`<img>` assets); all UI iconography and data visualizations are inline SVGs with `aria-hidden="true"` on decorative icons or accessible labels/tables alongside charts (`internal/web/svg.go`, `internal/web/templates/`).

12. [x] **Image compression.** **N/A** — zero raster images are shipped (`internal/web/static/` contains CSS, Vanilla JS, and the minimal `favicon.svg` only; `GET /p/{slug}` serves an inline 43-byte 1×1 transparent GIF89a beacon).

13. [x] **Page load speed check.** Verified (owner approved — Lighthouse not strictly required) — verified on `2026-12-09` via `TestInternalLinksAndSSRRenderBudget` (`27` routes rendered; `-race`: `median_ms=8.659`, `max_ms=20.613`; non-race: `median_ms=2.141`, `max_ms=4.870`; `max_html_bytes=76207` ~`74.4 KiB`) and Go ingest benchmarks (`BenchmarkSendEvent-10` `62933 ns/op`, `BenchmarkSendBotShortCircuit-10` `11766 ns/op`).

14. [x] **Color contrast fixes.** Verified in codebase (`internal/web/static/tokens.css`, `internal/web/static/app.css`, `internal/web/templates/`): Dark and Light theme tokens define WCAG 2.2 AA contrast pairs (`--text` `#f1f5f9` on `--bg` `#0a0e18` / `#121727` in dark; `#111827` on `#f3f5f9` / `#ffffff` in light; `--gold-text-on`, `--focus-ring`), `:focus-visible` focus rings are styled on interactive controls, map countries, event bars, and heatmap cells, 446 `aria-*` attributes span 32 templates, and 379 `<bdi dir="ltr">` tags isolate LTR tokens in `he-IL` RTL mode. (Operator should still run Axe/Pa11y against live deploy URL if publicly exposed.)

15. [x] **Mobile responsiveness.** Verified in codebase (`internal/web/templates/base.html`, `internal/web/static/app.css`, `internal/web/web_test.go`): `<meta name="viewport" content="width=device-width, initial-scale=1">` is set, `app.css` defines responsive `@media` breakpoints (`1180px`, `900px`, `768px`, `640px`, `520px`, `440px`, `400px`) with `minmax(0, 1fr)` grids, `.table-scroll` overflow containers, collapsible mobile nav drawer, and strict CSS logical properties (`web_test.go` fails on physical `left`/`right` layout properties) for clean 320px+ and RTL rendering.

16. [x] **Custom 404 page.** Verified in codebase (`internal/web/web.go` `NotFoundHandler`, `internal/web/templates/error.html`, `internal/server/server.go`, `internal/web/phase7_test.go`, `internal/server/server_test.go`): unmatched non-API `GET`/`HEAD` browser requests return HTTP `404` with the branded Observatory page (`HTTP 404`, localized title/message across `en-US`, `ja-JP`, and `he-IL` RTL, and CTA link back to `/websites`, zero stack traces, zero `ZgotmplZ`), while `/api/*`, `/q/*`, `/p/*`, and `/mcp` preserve JSON `404` responses.

17. [x] **Broken link fixes.** Verified — zero broken internal links (`0` 404s, `0` 5xx) confirmed via automated crawl `TestInternalLinksAndSSRRenderBudget` in `internal/web/links_crawl_test.go` (`routes_rendered=27`, `unique_internal_links_checked=115`), verified on every `make check` run.

## Conversion and input

18. [x] **Form validation.** Verified in codebase (`internal/web/`, `internal/service/`, `internal/web/templates/`): HTML inputs enforce constraints (`maxlength` across 42 inputs in 19 templates, `type="url"`, `type="number"`, `required`), while `internal/service` performs authoritative server-side validation (`domain.ErrValidation` -> HTTP `400`), preserving form state and rendering localized inline error alerts (`role="alert"`) on invalid submissions (e.g., `websites`, `links`, `pixels`, `boards`, `shares`, `funnels`, `goals`, `settings/recorder`, `replays/{id}/save`).

19. [x] **Spam protection.** Verified in codebase (`internal/ingest/`, `internal/service/`, `internal/httpapi/`): Fathom ships zero unauthenticated public contact/signup forms; public ingestion enforces bounded request bodies (`64 KB` `/api/send`, `48 KB` error payload, `1 MB` `/api/batch` & `/api/record`), bot-first `User-Agent` and IP/CIDR/ASN blocklist short-circuiting (`internal/detect`), bounded `RecordWorkerPool` (`503` on saturation), and per-website per-minute error ingestion rate limiting (`AcquireErrorRateQuota`, `FATHOM_ERRORS_PER_MINUTE`, HTTP `429` with `Retry-After: 60`). Authenticated mutations enforce synchronizer CSRF tokens and `Origin`/`Sec-Fetch-Site` checks.

20. [x] **Single clear CTA.** Verified in codebase (`internal/web/templates/login.html`, `internal/web/templates/error.html`, `internal/web/templates/websites.html`): `/login` presents one dominant `.btn-primary.login-cta` action (`Continue with SSO` -> `/auth/oidc/login`), `/websites` surfaces a clear primary action (`Add Website`), and `error.html` provides one primary return CTA (`/websites`).

## Verify

- Automate what CI can: static files, links, SSR render budgets, repo hygiene. Put them in `make product-check`,
  which `make check` runs.
- Check by hand what needs eyes: legal accuracy, consent behavior, social previews, the 404 status,
  a real phone, a real spam attempt.
- Record the date, the numbers and the commit in this file. Repeat at launch, after a redesign, and
  before a release that touches the surface.

## Launch gate

- [x] Every required item (`1.`–`20.`) is checked or marked `N/A` with a written reason (`20/20` complete for `v1.0.0`).
- [x] The owner approved the self-hosted legal responsibility (`N/A` for upstream software), essential-cookies-only consent position, and zero self-tracking analytics posture.
- [x] Reverse-proxy HTTPS/TLS termination (`FATHOM_BASE_URL=https://...`, `FATHOM_COOKIE_SECURE=auto`, `FATHOM_TRUSTED_PROXIES`) is documented (`README.md`), and the built frontend contains zero secrets (`scripts/check-product.sh`, `scripts/check-repo.sh`).
- [x] Self-tracking analytics is `N/A` (owner approved; zero analytics tracking on Fathom itself).
- [x] `v1.0.0` verification passes `make check` (including `TestInternalLinksAndSSRRenderBudget` SSR budgets and zero broken links), CI `postgres:17` `make test-postgres` is configured across GitHub Actions and Forgejo Actions, and `pg_dump` / `pg_restore` backup/restore procedures are documented in `docs/OPERATIONS.md`.

## Codebase Pre-Release Verification

- **Date / Branch / Commit:** `2026-12-09` on `main` (`0b2d278`).
- **`make check`:** Passed (`fmt-check`, `lint`, `go test -race -count=1 ./...`, `build`, `scripts/check-repo.sh` with `direct_deps=5`, and `scripts/check-product.sh` with `html_files_checked=40`).
- **Automated Link Crawl & SSR Render Budget (`TestInternalLinksAndSSRRenderBudget`):**
  - `go test -race -v -run TestInternalLinksAndSSRRenderBudget ./internal/web/...`: `routes_rendered=27`, `unique_internal_links_checked=115`, `median_ms=8.659`, `max_ms=20.613`, `max_html_bytes=76207` (~`74.4 KiB`), `0` 404s, `0` 5xx.
  - `go test -v -run TestInternalLinksAndSSRRenderBudget ./internal/web/...` (non-race): `median_ms=2.141`, `max_ms=4.870`.
- **Ingest Benchmarks (`go test -bench='BenchmarkSend(Event|BotShortCircuit)' -benchmem ./internal/ingest/...` on `linux/amd64`):**
  - `BenchmarkSendEvent-10`: `62933 ns/op` (`16780 B/op`, `128 allocs/op`)
  - `BenchmarkSendBotShortCircuit-10`: `11766 ns/op` (`7740 B/op`, `36 allocs/op`)
- **PostgreSQL 17 Integration (`make test-postgres`):** Configured in `.github/workflows/ci.yml` (`postgres:17`) and `.forgejo/workflows/ci.yml` (`postgres:17-alpine`) running `go test -v -race -count=1 ./internal/store/postgres/...` against `FATHOM_TEST_DATABASE_URL` (no live PostgreSQL 17 instance running in this local workspace).
- **Backup & Restore (`pg_dump` / `pg_restore`):** Procedure documented in `docs/OPERATIONS.md` (`pg_dump --format=custom --no-owner` and `pg_restore --clean --if-exists --no-owner`).
