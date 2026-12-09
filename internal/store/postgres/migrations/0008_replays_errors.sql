-- 0008_replays_errors.sql: Phase 7 session replays, heatmaps, error tracking, and recorder config

ALTER TABLE websites
    ADD COLUMN IF NOT EXISTS recorder_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS replay_config JSONB NOT NULL DEFAULT '{}'::jsonb;

CREATE TABLE IF NOT EXISTS session_replays (
    replay_id   UUID PRIMARY KEY,
    website_id  UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    visit_id    UUID NOT NULL,
    session_id  UUID NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
    chunk_index INTEGER NOT NULL DEFAULT 0,
    event_count INTEGER NOT NULL DEFAULT 0,
    events      BYTEA NOT NULL,
    started_at  TIMESTAMPTZ NOT NULL,
    ended_at    TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL,
    UNIQUE (website_id, visit_id, chunk_index)
);

CREATE INDEX IF NOT EXISTS idx_session_replays_website_started
    ON session_replays(website_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_session_replays_website_visit
    ON session_replays(website_id, visit_id);

CREATE TABLE IF NOT EXISTS saved_replays (
    saved_replay_id UUID PRIMARY KEY,
    website_id      UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    visit_id        UUID NOT NULL,
    session_id      UUID NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
    user_id         UUID NULL REFERENCES users(user_id) ON DELETE SET NULL,
    name            VARCHAR(100) NOT NULL DEFAULT '',
    notes           VARCHAR(500) NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL,
    UNIQUE (website_id, visit_id)
);

CREATE TABLE IF NOT EXISTS heatmap_events (
    heatmap_id UUID PRIMARY KEY,
    website_id UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    session_id UUID NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
    visit_id   UUID NOT NULL,
    url_path   VARCHAR(500) NOT NULL DEFAULT '',
    event_type SMALLINT NOT NULL CHECK (event_type IN (1, 2)),
    x          INTEGER NOT NULL DEFAULT 0,
    y          INTEGER NOT NULL DEFAULT 0,
    viewport_w INTEGER NOT NULL DEFAULT 0,
    viewport_h INTEGER NOT NULL DEFAULT 0,
    scroll_pct INTEGER NOT NULL DEFAULT 0,
    selector   VARCHAR(200) NOT NULL DEFAULT '',
    device     VARCHAR(20) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_heatmap_events_website_path_created
    ON heatmap_events(website_id, url_path, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_heatmap_events_website_type_created
    ON heatmap_events(website_id, event_type, created_at DESC);

CREATE TABLE IF NOT EXISTS error_issues (
    issue_id      UUID PRIMARY KEY,
    website_id    UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    fingerprint   CHAR(64) NOT NULL,
    error_type    VARCHAR(120) NOT NULL DEFAULT '',
    message       VARCHAR(500) NOT NULL DEFAULT '',
    sample_stack  TEXT NOT NULL DEFAULT '',
    status        VARCHAR(20) NOT NULL DEFAULT 'unresolved' CHECK (status IN ('unresolved', 'resolved', 'ignored')),
    first_seen_at TIMESTAMPTZ NOT NULL,
    last_seen_at  TIMESTAMPTZ NOT NULL,
    occurrences   INTEGER NOT NULL DEFAULT 1,
    resolved_at   TIMESTAMPTZ NULL,
    resolved_by   UUID NULL REFERENCES users(user_id) ON DELETE SET NULL,
    UNIQUE (website_id, fingerprint)
);

CREATE INDEX IF NOT EXISTS idx_error_issues_website_status_last_seen
    ON error_issues(website_id, status, last_seen_at DESC);

CREATE TABLE IF NOT EXISTS error_events (
    error_event_id UUID PRIMARY KEY,
    issue_id       UUID NOT NULL REFERENCES error_issues(issue_id) ON DELETE CASCADE,
    website_id     UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    session_id     UUID NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
    visit_id       UUID NULL,
    url_path       VARCHAR(500) NOT NULL DEFAULT '',
    browser        VARCHAR(20) NOT NULL DEFAULT '',
    os             VARCHAR(20) NOT NULL DEFAULT '',
    device         VARCHAR(20) NOT NULL DEFAULT '',
    country        CHAR(2) NOT NULL DEFAULT '',
    release        VARCHAR(100) NOT NULL DEFAULT '',
    environment    VARCHAR(50) NOT NULL DEFAULT '',
    severity       VARCHAR(20) NOT NULL DEFAULT 'error',
    message        VARCHAR(500) NOT NULL DEFAULT '',
    frames         JSONB NOT NULL DEFAULT '[]'::jsonb,
    breadcrumbs    JSONB NOT NULL DEFAULT '[]'::jsonb,
    context        JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at     TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_error_events_issue_created
    ON error_events(issue_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_error_events_website_created
    ON error_events(website_id, created_at DESC);

CREATE TABLE IF NOT EXISTS error_rate_limits (
    website_id    UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    bucket_minute TIMESTAMPTZ NOT NULL,
    request_count INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (website_id, bucket_minute)
);
