# ADR-0001: Stack, Scope, Budgets, and Rejected Umami Legacy Shortcuts

- **Status:** Accepted
- **Date:** 2026-12-09
- **Deciders:** Christopher Rueber (`crueber`)

## Context

Umami v3.5.1 is MIT-licensed and functionally comprehensive, but carries a heavy Node.js/Next.js/React runtime footprint (`62` direct dependencies, `31` devDependencies, `1,148` packages in `pnpm-lock.yaml`, umbrella UI dependencies such as `@umami/react-zen`, `d3-*` + `topojson-client` for a single world map, and Next.js standalone overhead). In addition, Umami v3.5 retains substantial schema, routing, security, and ingestion compromises accumulated across major versions.

Fathom is a clean-room rewrite starting from a blank repository at `github.com/crueber/fathom`, targeting full non-Cloud Umami v3.5 parity with minimal attack surface and clean architecture.

## Decision

1. **Backend & Runtime:** **Go 1.27** using standard-library `net/http` (`ServeMux` pattern routing), compiling to a single static binary (`CGO_ENABLED=0`) in an Alpine container. Zero Node.js or npm packages in production.
2. **Database Strategy:** **PostgreSQL 17 only** in v1, accessed via `pgx/v5` with parameterized SQL and real foreign keys, hidden behind `MetadataStore`, `EventIngestor`, and `AnalyticsStore` interfaces so optional **ClickHouse** and **Kafka** drivers can be implemented later without touching handlers or templates.
3. **Frontend Stack:** Server-rendered Go `html/template` + minimal **Vanilla JS** (zero third-party browser JS libraries, zero CDNs, zero bundler required in runtime). A formal UI Design Plan and 4-mockup critique cycle precedes any production UI template code.
4. **Localization Scope (v1):** **`en-US`**, **`ja-JP`**, and **`he-IL`** only in v1 (~596 core keys excluding Cloud-only `ads` and `searchConsole` namespaces). These three exercise Latin LTR, CJK typography/compact units, and RTL mirroring/BiDi isolation. Additional locales are deferred until post-parity.
5. **Licensing & Attribution:** Fathom is MIT-licensed (`Copyright (c) 2026 Christopher Rueber`) and includes Umami Software, Inc.'s MIT copyright and permission notice in `NOTICE`.

## Budgets (CI & Review Gates)

| Budget | Target | Enforcement |
|---|---|---|
| Go direct dependencies (`go.mod`) | `<= 10` | `make repo-check` (`scripts/check-repo.sh`) |
| Production npm runtime packages | `0` | Architectural invariant + `Dockerfile` |
| Self-hosted browser JS libraries | `<= 3` (currently `0` — bespoke Vanilla JS only) | `make product-check` + `PRODUCT-CHECKLIST.md` |
| Idle server memory (RSS) | `<= 64 MB` | Nightly benchmark / container stats |
| Pre-DB ingestion latency (p99) | `<= 10 ms` | Go benchmarks (`make bench`) |
| Web Core Vitals & Accessibility | LCP `<= 2.5s`, INP `<= 200ms`, CLS `<= 0.1`, WCAG 2.2 AA | `PRODUCT-CHECKLIST.md` |

## Umami v3.5 Legacy Shortcuts Explicitly Rejected

| Area | Umami v3.5 Shortcut / Compromise | Fathom Replacement |
|---|---|---|
| **Schema FKs** | `relationMode = "prisma"` (no real Postgres FKs; manual 30s delete loops) | Real Postgres `FOREIGN KEY ... ON DELETE CASCADE` |
| **Overloaded tables** | `report` table multiplexes funnels & goals via `Json` blobs; `segment` multiplexes segments & cohorts | Dedicated typed `funnels`, `goals`, `segments`, `cohorts` tables |
| **ID & timestamp drift** | Mix of `uuid` and `cuid()`, nullable `createdAt`, missing `UNIQUE(team_id, user_id)` | Uniform `uuid` PKs, `timestamptz NOT NULL`, explicit `UNIQUE` constraints |
| **Polymorphic shares** | Unkeyed `entityId` + integer `shareType` | Explicit typed nullable FK columns with single-target `CHECK` |
| **Write amplification** | 14 B-tree indexes on `website_event`, 11 on `session`, duplicate `@unique` indexes | Monthly declarative Postgres partitions + minimal composite/BRIN indexes |
| **Soft-delete split** | Hard-delete in self-hosted vs `deletedAt` in Cloud; `getPixels` misses filter | Single consistent hard-delete + cascade policy |
| **Legacy API routes** | `/compat/api/reports/*` (13 route files + `next.config.ts` rewrites) | Clean v3.5 resource endpoints only |
| **Team URL rewrite hack** | `/teams/:teamId/:path*` rewritten to `/:path*` with client path parsing | First-class server-routed team/workspace paths |
| **Cloud/Flag bloat** | `CLOUD_MODE` across 34+ files, Stripe billing, Vercel Flags SDK, `ads`/`search-console` | Completely omitted |
| **Telemetry phone-home** | `scripts/telemetry.js`, `postbuild.js`, `/telemetry.js` (`i.umami.is/a.png`), `UPDATES_URL` | Zero outbound requests |
| **Browser session auth** | Local password + Bearer JWT in `localStorage` (XSS-stealable) | **100% OIDC** (Authorization Code + PKCE via Passage, IdP group role/team sync) + `HttpOnly; Secure; SameSite=Lax` cookies + CSRF; Bearer reserved for API keys |
| **Per-request PBKDF2** | `crypto.pbkdf2Sync(..., 10000, 'sha512')` on every authenticated request | Opaque SHA-256 hashed session tokens + OIDC ID-token verification at sign-in |
| **Sync CPU stalls** | `gzipSync` on replay uploads, `bcrypt.*Sync` on auth | Async / worker-pooled compression; zero local password hashing |
| **Ingestion ordering** | MaxMind GeoIP + *two* UA parsers (`detect-browser` & `ua-parser-js`) run *before* `isbot()` | Bot + IP/ASN blocklist check **first**; single Go UA parser |
| **Batch ingestion** | `/api/batch` loops sequentially constructing synthetic `Request` objects | Shared `[]EventEnvelope` batch ingestor with bulk Postgres inserts |
| **Permissive CORS** | `Access-Control-Allow-Origin: *` on all `/api/*` endpoints | `*` restricted strictly to collection endpoints & tracker scripts |
| **Inline CH/Kafka branching** | `runQuery({ PRISMA, CLICKHOUSE })` & `if kafka.enabled` across 80 SQL files | `EventIngestor` & `AnalyticsStore` interfaces with typed `AnalyticsFilter` AST |
| **Client-side i18n fetch** | SSR locked to `en-US`, client fetches & deep-merges 54 JSON files | Server-rendered `en-US` / `ja-JP` / `he-IL` with `<html dir="rtl|ltr">` |

## Consequences

- **Positive:** Dramatically smaller attack surface, single-binary homelab deployment, fast ingestion, clean database integrity, and first-class RTL/CJK rendering.
- **Trade-offs:** Permanent clean-room divergence from upstream Umami TypeScript/Prisma code (acceptable, as Umami v3.5 parity is the baseline and future features are implemented directly in Go).
