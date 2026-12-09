# Plan 0002: Fathom UI Design Plan & Mockup Critique Process

No production Go `html/template` UI code is written until the visual language, layout hierarchy, interaction model, and accessibility/i18n behavior are validated through **4 full interactive mockups** and iterative **critique rounds**.

---

## 1. Design Principles & Non-Negotiables

1. **Zero Build, Zero CDN, Minimal JS:**
   - Pure CSS with custom properties (`--fathom-*` design tokens) — no Tailwind runtime, no Node build pipeline in production.
   - Server-rendered Go `html/template` pages with standard links and forms (no client-side SPA framework or third-party JS libraries).
   - Bespoke Vanilla JS reserved for progressive enhancement: Realtime `fetch` polling, interactive SVG charts and choropleth world map tooltips, filter pill serialization, heatmaps, and the sandboxed session replay player.
2. **First-Class i18n & l10n (`en-US`, `ja-JP`, `he-IL`):**
   - **Strict CSS Logical Properties:** Use `margin-inline-start`, `padding-inline-end`, `border-inline-start`, `inset-inline-start`, `text-align: start` everywhere — never `left`/`right` for layout flow so `he-IL` (`dir="rtl"`) mirrors cleanly without overrides.
   - **BiDi Isolation:** Wrap embedded LTR identifiers inside RTL prose — URLs (`/pricing`), domain names (`app.example.com`), user agents, stack traces, numbers, and deltas (`+14.2%`) — in `<bdi dir="ltr">`.
   - **CJK Resilience (`ja-JP`):** Adequate line height (`1.5+`), non-cramped button/tab padding, and locale-aware number/date formatting (`Intl.NumberFormat` compact notation).
3. **Accessibility & Responsiveness (`PRODUCT-CHECKLIST.md`):**
   - `WCAG 2.2 AA` contrast (`>= 4.5:1` body text, `>= 3:1` UI controls and focus rings) in both **Light** and **Dark** themes.
   - Visible keyboard focus rings (`:focus-visible`), `44×44px` minimum touch targets on mobile, and clean single-column/scrollable behavior down to **`320px`**.
   - Tabular numerals (`font-variant-numeric: tabular-nums`) on all KPI counters, timestamps, and table columns.

---

## 2. Shared Functional Surface Across All 4 Mockups

Every mockup renders a complete, self-contained interactive browser prototype (`docs/mockups/*.html`) featuring:
- **Mockup Preview Control Bar** (pinned/floating, clearly separated from app chrome):
  - Theme switch: **Light** / **Dark**
  - Locale switch: **`en-US` (English)** / **`ja-JP` (日本語)** / **`he-IL` (עברית — switches `<html dir="rtl">`)**
- **5 Interactive Product Views** (demonstrating full v3.5 domain breadth):
  1. **Overview:** KPI metric bar (Visitors, Visits, Pageviews, Bounce Rate, Visit Duration with period-over-period deltas), interactive time-series comparison SVG chart with hover tooltip, interactive SVG choropleth World Map with country tooltip, and tabbed breakdown tables (Pages, Referrers, Browsers, Countries).
  2. **Realtime:** Active visitor pulse counter, live 30-minute bar sparkline, and streaming event log table (`<bdi dir="ltr">` URLs & countries).
  3. **Events:** Custom event summary metrics, event timeline bars, and event property breakdown table.
  4. **Funnels:** Multi-step conversion funnel visualization (`Landing → Pricing → Signup → Activated`) with strict vs ordered conversion drop-off bars.
  5. **Errors:** Error issues triage list (`unresolved` / `resolved` / `ignored`), occurrences, affected sessions, and stack-trace detail preview.
- **Interactive Controls:** Date range selector (`24h`, `7d`, `30d`, `90d`) updating KPIs & chart series, filter chips (add/remove filter pill), site switcher, and responsive layout down to `320px`.

---

## 3. The Four Design Directions (Critique Round 1)

| # | Mockup File | Aesthetic & Layout Philosophy | Key Differentiator |
|---|---|---|---|
| **01** | `docs/mockups/01-astral-observatory.html` | **Astral Observatory** — Editorial telemetry; refined slate/indigo with subtle warm-gold signal highlights (`#d4a24c`) | Collapsible left navigation rail; balanced 2-column chart + world map telemetry grid; understated RPG-observatory poise |
| **02** | `docs/mockups/02-terminal-cartographer.html` | **Terminal Cartographer** — High-density operator command deck; charcoal/graphite dark-first with crisp alabaster light mode | 1px hairline grid rules, monospace tabular metrics, keyboard shortcut hints (`/` filter, `1-4` range), split-pane live inspector |
| **03** | `docs/mockups/03-nordic-ledger.html` | **Nordic Ledger** — Calm Swiss-editorial clarity; warm paper light-first with deep ink dark mode | Top horizontal navigation + site breadcrumb (no permanent sidebar), generous whitespace, full-width analytical canvas |
| **04** | `docs/mockups/04-scry-workbench.html` | **Scry Workbench** — Modular bento workbench; obsidian/stone surfaces with deep emerald/jade signal accents | Dual workspace+section rail, modular bento cards, tactile filter chips, slide-over detail drawer for sessions/errors |

---

## 4. Critique Rubric (Rounds 1–N)

When reviewing the 4 mockups in `docs/mockups/index.html`, evaluate each against:
1. **Information Hierarchy & Signal-to-Noise:** Do primary KPIs, time-series trends, and top breakdowns read in `< 3` seconds without visual clutter?
2. **Navigation Ergonomics:** Left rail (`01`/`04`) vs top bar (`03`) vs dense command bar (`02`) — which scales best across Fathom's ~25 website sub-views (Overview, Events, Sessions, Funnels, Goals, Journeys, Retention, Revenue, Performance, Replays, Heatmaps, Errors)?
3. **Dark & Light Mode Craft:** Are both themes equally intentional and legible (`WCAG 2.2 AA`), or does one feel like an afterthought?
4. **RTL (`he-IL`) & CJK (`ja-JP`) Integrity:** Toggle `עברית` and `日本語` in each mockup — check directional mirroring, chart/icon alignment, `<bdi>` URL rendering, and button/tab wrapping.
5. **Mobile (`320px`) & Keyboard Ergonomics:** Resize viewport to `320px` and tab through controls — check overflow, target sizes, and drawer/nav ergonomics.
6. **Character:** Does the aesthetic give Fathom subtle identity without compromising serious daily analytical utility?

**Outcome of Critique Rounds:** Either select a winning direction (with targeted refinements for Round 2) or synthesize a hybrid (e.g., layout of `01` + density/shortcuts of `02` + palette of `04`) into the canonical `internal/web/static/tokens.css` and Go `html/template` layout.

---

## 5. Critique Round 1 Decision & Round 2 Requirements

**Selected Aesthetic Direction:** **01 — Astral Observatory** (slate & deep indigo surfaces, warm-gold `#d4a24c` / `#e0b05c` signal highlights, teal `#2dd4bf` secondary series, collapsible left navigation rail).

### Core Round 2 UX Invariant: 1–2 Click Cross-Account & Cross-Team Website Access
Umami forces users to switch workspace/team context first (and uses `/teams/:teamId/*` URL rewrites) before viewing team-owned websites. Fathom eliminates that friction completely:

1. **Flat Canonical Routing with Explicit Ownership Context:** Every accessible website lives at `/websites/{websiteId}/...` regardless of whether it belongs to the user's personal account or a team. Team/ownership context and role (`Personal`, `Team · Owner`, `Team · Manager`, `Team · View-Only`) are displayed as color-coded workspace badges, never hidden behind mode-switching walls.
2. **Unified "All Websites" Portfolio (`Websites`):** Lists every accessible website across Personal and all Teams in one searchable, filterable view with scope pills (`All`, `Pinned`, `Personal`, and one pill per Team), Cards/Table toggle, live active visitor counts, inline sparklines, star/pin toggles, and **1-click** open into Overview plus direct 1-click shortcuts to `Realtime` and `Errors`.
3. **Instant Searchable Site Switcher Popover (`⌘K` / `Ctrl+K` or Header Pill):** Opens from any view, groups sites by `Pinned`, `Personal`, and each `Team`, filters live by domain or team name, supports keyboard navigation (`ArrowUp`/`ArrowDown`/`Enter`/`Escape`) and inline star/pin toggles, and switches directly to the target website **while preserving the active sub-view and date range** (2 clicks from anywhere).
4. **Pinned Quick-Switch List in Left Rail:** Top of the sidebar pins starred websites across Personal and Teams with color-coded workspace dots and live active visitor counts for **1-click** hopping from anywhere in the app.

**Round 2 Deliverable:** `docs/mockups/r2-astral-observatory.html` (preserving `01`–`04` unchanged as the Round 1 archive).
