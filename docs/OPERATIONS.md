# Fathom Operations Guide

## 1. Prerequisites

- **Local development:** Go 1.27+, GNU `make`, `bash`, and PostgreSQL 17 (once Phase 1 persistence lands).
- **Container deployment:** Docker or Podman with Compose support and PostgreSQL 17.
- **Hardware footprint (v1 target):** `< 64 MB` idle server RSS; single static Linux `amd64` or `arm64` binary.

## 2. Configuration

Copy `.env.example` to `.env` and populate secrets before running in a lab or production environment:

```bash
cp .env.example .env
openssl rand -hex 32  # use for FATHOM_APP_SECRET
```

| Variable | Required | Default | Description |
|---|---|---|---|
| `FATHOM_ADDR` | No | `:8080` | HTTP listen address |
| `FATHOM_BASE_URL` | Phase 1+ | `http://localhost:8080` | Canonical external URL for OIDC callback (`${FATHOM_BASE_URL}/auth/oidc/callback`) |
| `FATHOM_DATABASE_URL` | Phase 1+ | — | PostgreSQL 17 connection DSN |
| `FATHOM_APP_SECRET` | Phase 1+ | — | 32-byte hex key for session hashing, AES-GCM secret encryption, & tracker tokens |
| `FATHOM_OIDC_ISSUER` | Phase 1+ | — | OIDC provider issuer URL (e.g., Passage) |
| `FATHOM_OIDC_CLIENT_ID` | Phase 1+ | — | OIDC client ID |
| `FATHOM_OIDC_CLIENT_SECRET` | Phase 1+ | — | OIDC client secret |
| `FATHOM_OIDC_ADMIN_GROUP` | No | `fathom-admins` | IdP group granting `admin` role |
| `FATHOM_OIDC_USER_GROUP` | No | `fathom-users` | IdP group granting `user` role |
| `FATHOM_OIDC_VIEWER_GROUP` | No | `fathom-viewers` | IdP group granting `view-only` role |
| `FATHOM_OIDC_TEAM_PREFIX` | No | `fathom-team-` | IdP group prefix synced into Fathom teams |
| `FATHOM_OIDC_REQUIRE_GROUP` | No | `false` | Deny sign-in unless user holds a mapped role group |
| `FATHOM_OIDC_AUTO_PROVISION` | No | `true` | Auto-provision accounts on first OIDC login |
| `FATHOM_SESSION_HOURS` | No | `24` | Browser session lifetime in hours |
| `FATHOM_COOKIE_SECURE` | No | `auto` | Set `true` behind HTTPS, `false` for plain-HTTP local dev |
| `FATHOM_GEOLITE_CITY_PATH` | Optional | `/data/geo/GeoLite2-City.mmdb` | Local MaxMind City MMDB path |
| `FATHOM_GEOLITE_ASN_PATH` | Optional | `/data/geo/GeoLite2-ASN.mmdb` | Local MaxMind ASN MMDB path for ASN blocking |
| `FATHOM_TRUSTED_PROXIES` | Optional | empty | Comma-separated CIDRs trusted for forwarded client IPs |
| `FATHOM_CLIENT_IP_HEADER` | Optional | empty | Explicit reverse-proxy IP header when configured |
| `FATHOM_IGNORE_IP` | Optional | empty | Comma-separated IPs/CIDRs dropped (`403`) at ingestion |
| `FATHOM_IGNORE_ASN` | Optional | empty | Comma-separated ASNs (e.g. `AS13335,15169`) dropped (`403`) at ingestion |
| `FATHOM_DISABLE_BOT_CHECK` | No | `false` | Disable `User-Agent` bot filtering when `true` |
| `FATHOM_SALT_ROTATION` | No | `monthly` | Session salt rotation (`daily`, `weekly`, `monthly`, or fixed secret) |
| `FATHOM_ENABLE_CLIENT_SALT` | No | `false` | Mix tracker-supplied `salt` into session hash when `true` |
| `FATHOM_REMOVE_TRAILING_SLASH` | No | `false` | Strip trailing `/` on ingested URL paths (except `/`) |
| `FATHOM_COLLECT_API_ENDPOINT` | No | `/api/send` | Collection endpoint path embedded into `/script.js` |
| `FATHOM_TRACKER_SCRIPT_NAME` | Optional | empty | Comma-separated additional script route aliases (e.g. `/metrics.js`) |
| `FATHOM_ERRORS_PER_MINUTE` | No | `120` | Per-website error ingestion rate limit per minute (`1..100000`) |
| `FATHOM_ERRORS_DAILY_LIMIT` | No | `10000` | Per-website daily error ingestion quota (`0..1000000`; `0` disables) |
| `FATHOM_RECORD_QUEUE_SIZE` | No | `256` | Bounded replay worker queue size (`16..10000`) |
| `FATHOM_RECORD_WORKERS` | No | `4` | Background replay compression/persistence workers (`1..32`) |
| `FATHOM_DB_STATEMENT_TIMEOUT_MS` | No | `15000` | PostgreSQL runtime `statement_timeout` in milliseconds (`0..300000`; `0` disables) |
| `FATHOM_RETENTION_DAYS` | No | `90` | Retention days for unsaved replays, heatmaps, and errors (`0..3650`; `0` disables) |
| `FATHOM_DEFAULT_LOCALE` | No | `en-US` | Default UI locale (`en-US`, `ja-JP`, or `he-IL`) |
| `FATHOM_LOG_LEVEL` | No | `info` | Structured JSON log level (`debug`, `info`, `warn`, `error`) |

### Privacy, Retention & At-Rest Encryption

- **Balanced text capture (`maskLevel=balanced`, default):** `/recorder.js` masks all `<input>`, `<textarea>`, `<select>`, and `[data-fathom-mask]` values, as well as text inside `<textarea>`, `<select>`, `[contenteditable]` (unless `contenteditable="false"`), and `[data-fathom-mask]` subtrees, while capturing visible non-form DOM text so replays stay readable. URL-bearing attributes (`href`, `action`, `src`, `formaction`, `poster`, `data`, `xlink:href`, `cite`, `srcset`) and sensitive query/hash parameters are redacted on capture. Sites that render sensitive PII directly in regular DOM text should use `strict` masking, `data-fathom-mask`, or `blockSelector`.
- **Server-authoritative retention (`FATHOM_RETENTION_DAYS`):** Retention pruning deletes expired unsaved `session_replays` by server-recorded `created_at` (so client-supplied replay timestamps cannot bypass expiry), along with expired `heatmap_events`, `error_events`, empty `error_issues`, and `error_rate_limits`, while preserving explicitly saved replays. Pruning transactions apply a local `120000` ms `statement_timeout` above the normal runtime `FATHOM_DB_STATEMENT_TIMEOUT_MS` (`15000` ms).
- **At-rest encryption:** `FATHOM_APP_SECRET` encrypts sensitive stored settings (such as OIDC client secrets) via AES-GCM. Replay chunks are stored as gzip-compressed JSON and error payloads are PII-scrubbed prior to persistence rather than individually encrypted per column; operators should enable PostgreSQL volume/disk encryption (e.g., LUKS or encrypted host volumes) and restrict database network access.

## 3. Running Locally

```bash
make check   # format, vet, test -race, build, repo-check, product-check
make dev     # start server on :8080
curl -fsS http://localhost:8080/healthz
```

## 4. Homelab Container Deployment

```bash
docker compose up -d --build
docker compose ps
curl -fsS http://localhost:8080/healthz
```

Prebuilt multi-arch or Forgejo images pull from `ghcr.io/crueber/fathom:latest` once published by CI.

### GeoLite2 Provisioning (Zero Phone-Home)
Fathom never downloads third-party databases silently at build or boot time. To enable offline country/region/city lookups, place `GeoLite2-City.mmdb` (and optionally `GeoLite2-ASN.mmdb`) on the `/data/geo` volume and include MaxMind's attribution per `NOTICE`.

## 5. Migrations, Backups, and Recovery

- **Immutable migrations (Phase 1+):** Database schema migrations are numbered SQL files embedded in the binary and applied forward-only. Applied migration files are never edited after release.
- **Backup before upgrade:**
  ```bash
  pg_dump --format=custom --no-owner --file="fathom-$(date +%Y%m%d-%H%M%S).dump" "$FATHOM_DATABASE_URL"
  ```
- **Restore drill:**
  ```bash
  pg_restore --clean --if-exists --no-owner --dbname="$FATHOM_DATABASE_URL" fathom-YYYYMMDD-HHMMSS.dump
  ```
- **Rollback:** Stop the new binary, restore the pre-upgrade `pg_dump` snapshot if a schema migration ran, and start the previous pinned container tag. Never re-tag `latest` over an untested migration.

## 6. Monitoring & Healthchecks

- `GET /healthz` returns `200 OK` with `{"status":"ok","service":"fathom","version":"..."}` (extended in Phase 1 to verify PostgreSQL readiness).
- Logs emit structured JSON to `stdout` (`log/slog`) with zero secrets, raw tokens, or unredacted PII.
