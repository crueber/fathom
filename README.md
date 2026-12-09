<p align="center">
  <img src="docs/social-preview.png" alt="Fathom — privacy-first, single-binary web & product analytics" width="840">
</p>
<h1 align="center">Fathom</h1>
<p align="center"><b>Zero third-party cookies. Five direct Go dependencies. Full web &amp; product analytics in one container — plus a native MCP server for AI agents.</b></p>
<p align="center">Self-hosted web and product analytics in Go 1.27 and PostgreSQL 17 with zero npm packages, zero external CDNs, and 100% OIDC authentication.</p>

<p align="center">
  <a href="https://crueber.github.io/fathom/"><b>Website:</b> crueber.github.io/fathom</a> &middot;
  <a href="#identity-provider-setup-100-oidc"><b>Auth:</b> OIDC Required</a> &middot;
  <a href="#quick-start-with-docker-compose"><b>Database:</b> PostgreSQL 17</a> &middot;
  <a href="#why-fathom"><b>Frontend:</b> Go SSR + Vanilla JS (0 CDNs)</a> &middot;
  <a href="#ai-agents--streamable-http-mcp"><b>Agents:</b> Streamable HTTP <code>/mcp</code></a> &middot;
  <a href="#license--attribution"><b>License:</b> MIT</a>
</p>

*Named after the classic RPG divination spell — built to see clearly into your traffic without hauling a dungeon full of JavaScript dependencies.*

## Why Fathom

- **Tiny attack surface:** ~19 MB static Go binary, 5 direct Go dependencies (`go.mod`), zero npm packages, and zero external CDNs in the UI (server-rendered Go `html/template` + Vanilla JS).
- **Complete Umami v3.5 non-Cloud parity:** Traffic & Realtime, Events & Session Timelines with `session_links` stitching, Funnels / Goals / Journeys / Retention / Attribution / UTM / Revenue / Core Web Vitals, Short Links (`/q/{slug}`), Tracking Pixels (`/p/{slug}`), Custom Boards & Public Shares (`/share/{slug}`), Session Replays (`<iframe sandbox="" referrerpolicy="no-referrer">` + `/recorder.js`), Click & Scroll Heatmaps, PII-scrubbed Error Tracking, and `en-US` / `ja-JP` / `he-IL` (full RTL).
- **1–2 click Observatory navigation:** Unified portfolio across personal and team websites, pinned rail, and instant `⌘K` switcher preserving your active sub-view and date range.
- **Built for homelabs & self-hosters:** ~33 MB RAM idle, OIDC group RBAC (works seamlessly with [Passage](https://github.com/crueber/passage), Authentik, Authelia, or Keycloak), and 23 read-only MCP tools.

## Quick Start with Docker Compose

Prebuilt multi-arch images (`linux/amd64` + `linux/arm64`) are published to **[GitHub Packages](https://github.com/crueber/fathom/pkgs/container/fathom)** (`ghcr.io/crueber/fathom:latest`, `vX.Y.Z`, `sha-…`), with standalone binaries on **[GitHub Releases](https://github.com/crueber/fathom/releases/latest)**. No clone or local build required:

```sh
mkdir fathom && cd fathom
curl -fsSLO https://raw.githubusercontent.com/crueber/fathom/main/docker-compose.prod.yml
curl -fsSLO https://raw.githubusercontent.com/crueber/fathom/main/.env.example
cp .env.example .env
# Generate secrets: openssl rand -hex 32 (FATHOM_APP_SECRET) and a Postgres password
# Set FATHOM_BASE_URL (e.g. https://analytics.example.com) and OIDC variables
docker compose -f docker-compose.prod.yml up -d
```

- **Upgrades:** `docker compose -f docker-compose.prod.yml pull && docker compose -f docker-compose.prod.yml up -d` (forward-only embedded SQL migrations apply automatically on startup).
- **Backups:** Back up PostgreSQL before upgrading with `pg_dump --format=custom --no-owner` and restore with `pg_restore --clean --if-exists --no-owner` — see [docs/OPERATIONS.md](docs/OPERATIONS.md).
- **Pinning Versions:** Set `FATHOM_TAG=v1.0.0` in `.env` (or pull `ghcr.io/crueber/fathom:v1.0.0` explicitly) instead of tracking `:latest`. Set `FATHOM_IMAGE` to pull from a custom mirror or `FATHOM_PORT` to change the host port (default `8080`).
- **Build from Source:** Clone this repository and run `docker compose up -d --build` (uses `docker-compose.yml`), or compile locally with `make build`.

## Reverse Proxy & HTTPS Setup

Fathom listens on **plain HTTP** (`FATHOM_ADDR=:8080`) behind your reverse proxy so upstream connections from Caddy, Nginx, or Traefik work directly without managing TLS certificates inside the container. Set:

- `FATHOM_BASE_URL=https://analytics.example.com`
- `FATHOM_COOKIE_SECURE=auto` (automatically sets `Secure; HttpOnly; SameSite=Lax` when `FATHOM_BASE_URL` starts with `https://`)
- `FATHOM_TRUSTED_PROXIES=loopback,private` (or your proxy's specific CIDR) so OIDC callbacks, cookie flags, and client IP / GeoIP detection stay accurate.

### Caddy

```caddyfile
analytics.example.com {
    header Strict-Transport-Security "max-age=31536000; includeSubDomains"
    reverse_proxy 127.0.0.1:8080
}
```

### Nginx

```nginx
server {
    listen 80;
    server_name analytics.example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl http2;
    server_name analytics.example.com;

    ssl_certificate     /etc/letsencrypt/live/analytics.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/analytics.example.com/privkey.pem;
    add_header Strict-Transport-Security "max-age=31536000; includeSubDomains" always;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

## Identity Provider Setup (100% OIDC)

Fathom has no local passwords — browser sign-in uses OpenID Connect (PKCE `S256` + `state` + `nonce`). Register an OIDC application at your IdP with:

- **Redirect URI:** `${FATHOM_BASE_URL}/auth/oidc/callback`
- **Scopes:** `openid profile email groups`
- **Group mapping via `groups` claim:**
  - `fathom-admins` &rarr; instance `admin`
  - `fathom-users` &rarr; standard `user`
  - `fathom-viewers` &rarr; `view-only`
  - `fathom-team-<slug>` &rarr; automatically synced into Fathom team membership

Need a minimal self-hosted OIDC provider? **[Passage](https://github.com/crueber/passage)** works out of the box alongside Authentik, Authelia, and Keycloak. Admins can also inspect or override SSO settings at `/admin/sso`.

Once signed in, create personal Bearer API keys (`fathom_...`) under **Settings -> API keys** (`/settings/api-keys`) for programmatic REST API and `/mcp` access.

## Tracking Your Websites (`/script.js` & `/recorder.js`)

Add Fathom's zero-dependency tracker script (and optionally the session/heatmap/error recorder) to any site:

```html
<!-- Traffic, custom events, UTM & Core Web Vitals -->
<script defer src="https://analytics.example.com/script.js" data-website-id="YOUR_WEBSITE_ID"></script>

<!-- Optional: Session replays, click/scroll heatmaps & JS error tracking -->
<script defer src="https://analytics.example.com/recorder.js" data-website-id="YOUR_WEBSITE_ID"></script>
```

You can customize collection paths via `FATHOM_COLLECT_API_ENDPOINT` and add script aliases via `FATHOM_TRACKER_SCRIPT_NAME`.

- **Public recorder config (`GET /api/websites/{websiteId}/recorder`):** Unauthenticated endpoint with wildcard CORS (`*`) and `Cache-Control: public, max-age=300` read by `recorder.js` to fetch sampling, `maskLevel`, `maxDuration`, and `blockSelector` rules.
- **Authenticated recorder management (`GET /api/websites/{websiteId}/recorder/config` & `PATCH /api/websites/{websiteId}/recorder`):** `Cache-Control: no-store` endpoints (`PATCH` also CSRF-protected) for website managers to configure replay/heatmap capture.

## AI Agents & Streamable HTTP `/mcp`

Fathom includes a native Streamable HTTP (`2025-03-26`) MCP server exposing **23 read-only analytics tools** (`list_websites`, `get_website_stats`, `get_pageviews`, `get_metrics`, `get_realtime`, `list_events`, `list_sessions`, `get_funnel_stats`, `get_goal_stats`, `get_retention`, `get_journeys`, `get_attribution`, `get_revenue_stats`, `get_performance_stats`, `list_errors`, `list_replays`, and more).

The `/mcp` endpoint is disabled (`404`) by default. Enable it with `FATHOM_MCP_ENABLED=true` and authenticate requests with a personal API key (`fathom_...`) from **Settings -> API keys**:

```sh
curl -fsS -X POST https://analytics.example.com/mcp \
  -H "Authorization: Bearer fathom_<your-api-key>" \
  -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

## Configuration Reference

| Variable | Default | Purpose |
|---|---|---|
| `FATHOM_ADDR` | `:8080` | HTTP listen address inside the container/process |
| `FATHOM_BASE_URL` | `http://localhost:8080` | Canonical public URL for OIDC redirects and snippets |
| `FATHOM_DATABASE_URL` | — | Required PostgreSQL 17 connection DSN (auto-built from `POSTGRES_PASSWORD` in `docker-compose.prod.yml`) |
| `POSTGRES_PASSWORD` | — | PostgreSQL password used by Docker Compose (`docker-compose.prod.yml`) |
| `FATHOM_APP_SECRET` | — | Required 32-byte hex secret (`openssl rand -hex 32`) |
| `FATHOM_OIDC_ISSUER` / `_CLIENT_ID` / `_CLIENT_SECRET` | — | OIDC provider credentials (`${FATHOM_BASE_URL}/auth/oidc/callback`) |
| `FATHOM_OIDC_SCOPES` | `openid profile email groups` | Requested OIDC scopes |
| `FATHOM_OIDC_GROUPS_CLAIM` | `groups` | ID token / UserInfo claim containing role and team groups |
| `FATHOM_OIDC_ADMIN_GROUP` / `_USER_GROUP` / `_VIEWER_GROUP` | `fathom-admins` / `fathom-users` / `fathom-viewers` | OIDC group names mapped to Fathom roles |
| `FATHOM_OIDC_TEAM_PREFIX` | `fathom-team-` | OIDC group prefix synced to Fathom teams |
| `FATHOM_OIDC_REQUIRE_GROUP` | `false` | Deny login unless user holds a mapped role group |
| `FATHOM_OIDC_AUTO_PROVISION` | `true` | Auto-create Fathom accounts on first OIDC sign-in |
| `FATHOM_SESSION_HOURS` | `24` | Browser session lifetime in hours (`1..720`) |
| `FATHOM_COOKIE_SECURE` | `auto` | Set `Secure` cookies automatically when `FATHOM_BASE_URL` is `https://` |
| `FATHOM_TRUSTED_PROXIES` | empty | Comma-separated CIDRs, IPs, or `loopback`/`linklocal`/`private` presets |
| `FATHOM_CLIENT_IP_HEADER` | empty | Explicit proxy IP header override (e.g. `CF-Connecting-IP`) |
| `FATHOM_GEOLITE_CITY_PATH` / `_ASN_PATH` | `/data/geo/GeoLite2-*.mmdb` | Optional local MaxMind MMDB files (zero silent downloads) |
| `FATHOM_IGNORE_IP` / `FATHOM_IGNORE_ASN` | empty | Comma-separated IPs/CIDRs or ASNs dropped (`403`) at ingestion |
| `FATHOM_DISABLE_BOT_CHECK` | `false` | Disable `User-Agent` bot filtering when `true` |
| `FATHOM_SALT_ROTATION` | `monthly` | Session salt rotation (`daily`, `weekly`, `monthly`, or fixed secret) |
| `FATHOM_ENABLE_CLIENT_SALT` | `false` | Mix tracker-supplied `salt` into session hash when `true` |
| `FATHOM_REMOVE_TRAILING_SLASH` | `false` | Normalize trailing `/` on ingested paths (except `/`) |
| `FATHOM_COLLECT_API_ENDPOINT` | `/api/send` | Collection endpoint embedded in `/script.js` and `/recorder.js` |
| `FATHOM_TRACKER_SCRIPT_NAME` | empty | Comma-separated additional script route aliases (e.g. `/metrics.js`) |
| `FATHOM_MCP_ENABLED` | `false` | Enable the Streamable HTTP `/mcp` endpoint (`2025-03-26`) |
| `FATHOM_ERRORS_PER_MINUTE` | `120` | Per-website error ingestion rate limit per minute (`1..100000`) |
| `FATHOM_RECORD_QUEUE_SIZE` | `256` | Bounded replay gzip queue capacity (`16..10000`) |
| `FATHOM_RECORD_WORKERS` | `4` | Concurrent gzip worker goroutines for `/api/record` (`1..32`) |
| `FATHOM_DEFAULT_LOCALE` | `en-US` | Default UI locale (`en-US`, `ja-JP`, `he-IL`) |
| `FATHOM_LOG_LEVEL` | `info` | Structured JSON log level (`debug`, `info`, `warn`, `error`) |

See [.env.example](.env.example) for a copy-ready template.

## Development / From Source

Requires **Go 1.27+** and GNU `make`:

```sh
make check          # format, go vet, go test -race, build, repo-check, product-check
make dev            # run server locally on :8080 (GET /healthz)
make build          # compile ./bin/fathom

# Run PostgreSQL integration tests against PostgreSQL 17
FATHOM_TEST_DATABASE_URL="postgres://fathom:fathom_test@localhost:5432/fathom_test?sslmode=disable" make test-postgres
```

Architecture & planning docs:
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — request lifecycles, schema design, trust boundaries
- [docs/OPERATIONS.md](docs/OPERATIONS.md) — deployment, GeoLite2 provisioning, backups, migrations
- [docs/DECISIONS/0001-stack-and-architecture.md](docs/DECISIONS/0001-stack-and-architecture.md) — budgets and Umami v3.5 shortcuts explicitly rejected
- [docs/PLANS/0001-fathom-v35-rewrite.md](docs/PLANS/0001-fathom-v35-rewrite.md) — phased build roadmap
- [docs/PLANS/0002-ui-design-plan.md](docs/PLANS/0002-ui-design-plan.md) — design tokens, RTL/CJK rules, UI patterns
- [docs/mockups/index.html](docs/mockups/index.html) — standalone interactive HTML mockups

## License & Attribution

Fathom is released under the [MIT License](LICENSE) (Copyright (c) 2026 Christopher Rueber).

Fathom is a clean-room implementation inspired by [Umami](https://github.com/umami-software/umami) (MIT License, Copyright (c) 2022 Umami Software, Inc.). See [NOTICE](NOTICE) for full third-party copyright and attribution notices.
