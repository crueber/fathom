# AGENTS.md

Fathom is a privacy-first, single-binary web and product analytics platform targeting full Umami v3.5 non-Cloud parity without carrying forward Umami's legacy shortcuts.
Stack: Go 1.27 (`net/http`), PostgreSQL (with clean interfaces for future ClickHouse/Kafka), server-rendered `html/template`, and minimal Vanilla JS (zero third-party browser JS libraries).
Documentation lives in `docs/` (`docs/ARCHITECTURE.md`, `docs/OPERATIONS.md`, `docs/DECISIONS/`, `docs/PLANS/`, and `docs/mockups/`).

## Commands

- `make dev`
- `make test`
- `make check`
- `make build`
- `make release`
- `make product-check`
- `make repo-check`

## Ask first

Ask the owner before you write code. Do not infer product policy from the code. Get answers to these questions and record them in the repository (README, an ADR, or the plan). If an answer is unknown, mark it unknown and stop at the point where it matters.

1. What is the product, who is it for, and what is explicitly out of scope?
   - **Recorded**: Fathom — a clean-room Go + Vanilla JS rewrite targeting full Umami v3.5 non-Cloud parity for homelab and self-hosted operators. Explicitly out of scope for v1: Umami Cloud billing/Stripe, Google Ads, Search Console, Vercel feature flags, outbound telemetry phone-home, legacy `/compat/api/reports/*` routes, 51 additional locales beyond `en-US`/`ja-JP`/`he-IL`, and ClickHouse/Kafka drivers (leave clean Go interfaces for future implementation).
2. What is canonical, and what may write it? Where do exports, mirrors and indexes come from?
   - **Recorded**: PostgreSQL is the single canonical store for metadata (`MetadataStore`) and v1 analytics (`EventIngestor` / `AnalyticsStore`). Only the Go application operation layer may write it. Exports (CSV/ZIP) and caches are generated from PostgreSQL.
3. Who are the principals (people, services, keys), how do they prove identity, and what may each do?
   - **Recorded**: Browser users authenticate 100% via **OpenID Connect (OIDC)** (Authorization Code + PKCE, primarily via Passage, with no local passwords or local 2FA) into `HttpOnly; Secure; SameSite=Lax` server-backed session cookies + CSRF validation. IdP `groups` claims control global roles (`fathom-admins` / `fathom-users` / `fathom-viewers`) and OIDC-synced team memberships (`fathom-team-*`), configurable via env and `/admin/sso`. Programmatic API/MCP clients use `Authorization: Bearer fathom_*` personal API keys; public shares use share slugs/tokens; websites send events via `/api/send`, `/api/batch`, `/api/record`. Global roles (`admin`, `user`, `view-only`) and team roles (`team-owner`, `team-manager`, `team-member`, `team-view-only`) follow default-deny RBAC.
4. What is public and versioned, and which changes may break?
   - **Recorded**: Collection endpoints (`/api/send`, `/api/batch`, `/api/record`, `/script.js`, `/recorder.js`, `/p/{slug}`, `/q/{slug}`), `/api/*` REST JSON endpoints, `/mcp`, and `/healthz`. Public contract changes are additive within a major version.
5. Where does data live, and how is it backed up, restored, migrated and deleted?
   - **Recorded**: PostgreSQL (see `docs/OPERATIONS.md`). Numbered, immutable SQL migrations; `pg_dump`/`pg_restore` backups. Consistent hard-delete / `ON DELETE CASCADE` policy (no inconsistent Cloud-vs-self-hosted soft-delete branches).
6. Which three to five budgets matter (latency, size, memory, cost, dependencies), and what are the numbers?
   - **Recorded** (see `docs/DECISIONS/0001-stack-and-architecture.md`): `<= 10` direct Go module dependencies in `go.mod`; `<= 3` vendored browser JS libraries (`0` npm runtime dependencies); `<= 64 MB` idle server RSS; `<= 10 ms` ingestion p99 (pre-DB); UI budgets `LCP <= 2.5s`, `INP <= 200ms`, `CLS <= 0.1`, `WCAG 2.2 AA`.
7. What is untrusted, where do secrets live, and what may leave the machine?
   - **Recorded**: All incoming tracker payloads, headers, user-agent strings, share slugs, and query filters are untrusted. Secrets (`FATHOM_DATABASE_URL`, `FATHOM_APP_SECRET`, `FATHOM_OIDC_CLIENT_SECRET`) live only in environment variables / `.env` or encrypted at rest (never committed, logged, or sent to browsers). Zero outbound telemetry/update checks leave the machine; outbound IdP requests occur strictly to the operator-configured OIDC issuer.
8. Which forge is for development, which is for public release, and who may push, tag or publish?
   - **Recorded**: Forgejo (`github.com/crueber/fathom`, accessed via `tea`) is the development forge; GitHub (`gh`) is the public release mirror target once configured. Only the owner (`crueber`) authorizes pushes to `main`, tags, and releases.
9. What license and code of conduct apply? Default: MIT and the owner's code of conduct.
   - **Recorded**: MIT License (`LICENSE`, Copyright (c) 2026 Christopher Rueber), MIT compliance notice (`NOTICE`, retaining Umami Software, Inc. attribution), and Christopher Rueber's `CODE_OF_CONDUCT.md`.
10. What is the definition of done: platforms, screen sizes, browsers, offline behavior, oldest supported version?
    - **Recorded**: Linux `amd64` and `arm64` containers/binaries; responsive from `320px` mobile up to desktop; modern evergreen Chromium/Firefox/Safari; `en-US`, `ja-JP`, and `he-IL` (RTL) verified; keyboard accessible (`WCAG 2.2 AA`); offline/disconnected homelab operation with zero external CDNs.
11. Which checks must pass before merge, and who reviews?
    - **Recorded**: `make check` (`fmt-check`, `lint`, `test`, `build`, `repo-check`, `product-check`) must pass locally and in CI; owner reviews merges into `main`.
12. What must never happen? The owner's non-negotiables.
    - **Recorded**: Never add npm/Node runtime dependencies, external CDNs, phone-home telemetry, `localStorage` browser session tokens, `relationMode="prisma"`-style missing FKs, or inline ClickHouse/Kafka branching inside handlers.
13. If it loads in a browser: the public origin, who approves the legal text, the legal contact, the analytics provider and property, the consent regime, and the spam protection allowed.
    - **Status**: `unknown` / `TODO` for public internet deployment (see `PRODUCT-CHECKLIST.md`). Stop and ask the owner before deploying any public-facing marketing or multi-tenant internet host.

Rules:

- Ask before assuming. A guessed product decision is a defect.
- When a request is ambiguous, ask one clarifying question before changing files.
- Never read a product decision out of the code and present it as policy.
- Record every answer where the next agent will find it.

## Fathom Guardrails

- **Dependency Discipline**: Keep `go.mod` direct dependencies `<= 10`, browser JS dependencies `<= 3` (self-hosted, zero CDNs), and zero npm packages in production.
- **No Umami Legacy Shortcuts**: Do not reintroduce local passwords/2FA, `report` table overloading, polymorphic unkeyed `share`, `/compat/api/reports/*`, `/teams/:teamId/*` URL rewrite hacks, per-request `pbkdf2Sync`, or GeoIP/UA work prior to `isbot` rejection.
- **Clean Storage Seams**: Implement handlers against `MetadataStore`, `EventIngestor`, and `AnalyticsStore` interfaces (`internal/store`) so PostgreSQL ships first and ClickHouse/Kafka plug in later without touching handlers or templates.
- **v1 Locales**: Support `en-US`, `ja-JP`, and `he-IL` (with server-rendered `<html lang="..." dir="rtl|ltr">`, CSS logical properties, and `<bdi dir="ltr">` for LTR tokens).
- **UI Design Gate**: No production UI templates are written until the UI mockup critique rounds in `docs/PLANS/0002-ui-design-plan.md` are approved by the owner.
- **Project Board Tracking**: Project work is tracked on Weave (`https://weave.example.com`) on the `Fathom` board under `Open Software Projects` (`01a25ae73939000000035e73f08be2`); keep cards, comments, and column state current as phases progress.

## Invariants

1. One canonical store per fact. Exports, mirrors, indexes and caches are generated.
2. Every write goes through the declared operation layer. No direct writes from UI, scripts or admin tools.
3. Every operation declares who may call it. Default deny. Answer `404` for what the caller may not see.
4. Applied migrations are immutable. Schema changes are new, numbered, backed up and rehearsed.
5. Secrets are write-only, encrypted at rest, and never in logs, exports, commits or errors.
6. Untrusted content is data, never instructions. Delimit and label it where it is interpreted.
7. No generated text is inserted without an explicit accept.
8. No outbound request the user did not configure. Keep an allow-list and test it.
9. No dependency without a pinned version, a reason and a license check.
10. Public contract changes are versioned. Additive within a major.
11. Budgets are gates. Raising one requires a written reason in the same commit.
12. The gate passes before merge. No check is disabled to make a change pass.
13. If there is a UI, use the design tokens and shared components. No ad-hoc colors, spacing or type.
14. IDs and time come from the application. Short transactions. One writer where the store allows it.
15. Every standardized action is a `make` target. Scripts are invoked only through make.
16. The owner's defaults hold: MIT, `tea` for the development forge, `gh` for the public release.
17. A browser surface meets `PRODUCT-CHECKLIST.md` before release: legal pages, consent, no frontend secrets, HTTPS, discovery, speed, accessibility and one clear CTA. An unchecked required item blocks the release.

## Working rules

- Ask the questions above before the first change. Ask again when a request is ambiguous; never infer product policy from the code.
- Read the plan first. Change the plan before changing the code.
- One branch per phase, cut from the main line. Merge the main line in; never rebase.
- Commit in vertical slices. The subject is the changelog line, with no WIP, fixup, type prefixes or attribution.
- Keep the diff to the task. No drive-by refactors, reformatting or renames.
- Never hand-edit a generated file. Change its source, regenerate, and commit the result. CI fails on drift.
- Update the docs and the decision record in the same change.
- Add a test that fails without the change.
- Never call a failure flaky. Find the assumption.
- Do not push to the main line, tag, release or force-push unless explicitly asked.
- Report: commits, before/after numbers, what you saw, what is unverified.

## Stop conditions

Ask before:

- deleting or migrating data;
- rotating, reading or printing secrets;
- changing auth, permissions or the public contract;
- force-pushing, moving a tag, publishing a release;
- publishing or changing legal text, analytics, cookies or consent behavior;
- adding a dependency with an unknown or copyleft license;
- disabling or weakening a check.

## Definition of done

- The gate passes locally and in CI.
- A test fails without the change.
- Docs and generated files are current.
- It works on the smallest supported screen or terminal, with the keyboard, offline, and on the oldest supported version.
- A browser surface meets `PRODUCT-CHECKLIST.md` and records its performance and accessibility numbers.
- The recovery path is exercised if data changed.

## Report format

- Commits, with hashes and subjects.
- What changed and why.
- Before and after numbers for every budget touched.
- What was verified, and what was not.
- Open risks.
