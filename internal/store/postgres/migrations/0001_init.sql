-- 0001_init.sql: Clean-room Fathom PostgreSQL schema (100% OIDC + API keys + typed metadata tables)

CREATE TABLE IF NOT EXISTS app_setting (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS users (
    user_id       UUID PRIMARY KEY,
    oidc_issuer   TEXT NOT NULL,
    oidc_subject  TEXT NOT NULL,
    username      TEXT NOT NULL UNIQUE,
    email         TEXT NOT NULL DEFAULT '',
    display_name  TEXT NOT NULL DEFAULT '',
    role          TEXT NOT NULL CHECK (role IN ('admin', 'user', 'view-only')),
    oidc_groups   JSONB NOT NULL DEFAULT '[]'::jsonb,
    locale        TEXT NOT NULL DEFAULT 'en-US' CHECK (locale IN ('en-US', 'ja-JP', 'he-IL')),
    theme         TEXT NOT NULL DEFAULT 'dark' CHECK (theme IN ('dark', 'light')),
    is_active     BOOLEAN NOT NULL DEFAULT TRUE,
    last_login_at TIMESTAMPTZ NULL,
    created_at    TIMESTAMPTZ NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL,
    UNIQUE (oidc_issuer, oidc_subject)
);

CREATE TABLE IF NOT EXISTS user_sessions (
    session_id   UUID PRIMARY KEY,
    user_id      UUID NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    token_hash   TEXT NOT NULL UNIQUE,
    csrf_token   TEXT NOT NULL,
    ip_address   TEXT NOT NULL DEFAULT '',
    user_agent   TEXT NOT NULL DEFAULT '',
    expires_at   TIMESTAMPTZ NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_user_sessions_user_id ON user_sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_user_sessions_expires_at ON user_sessions(expires_at);

CREATE TABLE IF NOT EXISTS api_keys (
    api_key_id   UUID PRIMARY KEY,
    user_id      UUID NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    key_prefix   TEXT NOT NULL,
    key_hash     TEXT NOT NULL UNIQUE,
    last_used_at TIMESTAMPTZ NULL,
    expires_at   TIMESTAMPTZ NULL,
    created_at   TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_api_keys_user_id ON api_keys(user_id);

CREATE TABLE IF NOT EXISTS teams (
    team_id     UUID PRIMARY KEY,
    name        TEXT NOT NULL,
    access_code TEXT NOT NULL UNIQUE,
    oidc_group  TEXT NULL UNIQUE,
    created_at  TIMESTAMPTZ NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS team_users (
    team_user_id UUID PRIMARY KEY,
    team_id      UUID NOT NULL REFERENCES teams(team_id) ON DELETE CASCADE,
    user_id      UUID NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    role         TEXT NOT NULL CHECK (role IN ('team-owner', 'team-manager', 'team-member', 'team-view-only')),
    source       TEXT NOT NULL DEFAULT 'local' CHECK (source IN ('local', 'oidc')),
    created_at   TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL,
    UNIQUE (team_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_team_users_user_id ON team_users(user_id);

CREATE TABLE IF NOT EXISTS websites (
    website_id UUID PRIMARY KEY,
    name       TEXT NOT NULL,
    domain     TEXT NOT NULL,
    share_id   TEXT NOT NULL DEFAULT '',
    user_id    UUID NULL REFERENCES users(user_id) ON DELETE CASCADE,
    team_id    UUID NULL REFERENCES teams(team_id) ON DELETE CASCADE,
    created_by UUID NOT NULL REFERENCES users(user_id) ON DELETE RESTRICT,
    reset_at   TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK ((user_id IS NOT NULL) <> (team_id IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_websites_user_id ON websites(user_id) WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_websites_team_id ON websites(team_id) WHERE team_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS user_pinned_websites (
    user_id    UUID NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    website_id UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id, website_id)
);

-- Dedicated typed tables replacing Umami's overloaded report & segment tables (populated in Phases 3-6)
CREATE TABLE IF NOT EXISTS funnels (
    funnel_id  UUID PRIMARY KEY,
    website_id UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    strict     BOOLEAN NOT NULL DEFAULT FALSE,
    window_sec INTEGER NOT NULL DEFAULT 3600,
    steps      JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS goals (
    goal_id    UUID PRIMARY KEY,
    website_id UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    goal_type  TEXT NOT NULL CHECK (goal_type IN ('path', 'event')),
    goal_value TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS segments (
    segment_id UUID PRIMARY KEY,
    website_id UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    filters    JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS cohorts (
    cohort_id  UUID PRIMARY KEY,
    website_id UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    definition JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS annotations (
    annotation_id UUID PRIMARY KEY,
    website_id    UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    title         TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    event_date    TIMESTAMPTZ NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS links (
    link_id    UUID PRIMARY KEY,
    name       TEXT NOT NULL,
    url        TEXT NOT NULL,
    slug       TEXT NOT NULL UNIQUE,
    user_id    UUID NULL REFERENCES users(user_id) ON DELETE CASCADE,
    team_id    UUID NULL REFERENCES teams(team_id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK ((user_id IS NOT NULL) <> (team_id IS NOT NULL))
);

CREATE TABLE IF NOT EXISTS pixels (
    pixel_id   UUID PRIMARY KEY,
    name       TEXT NOT NULL,
    slug       TEXT NOT NULL UNIQUE,
    user_id    UUID NULL REFERENCES users(user_id) ON DELETE CASCADE,
    team_id    UUID NULL REFERENCES teams(team_id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK ((user_id IS NOT NULL) <> (team_id IS NOT NULL))
);

CREATE TABLE IF NOT EXISTS boards (
    board_id   UUID PRIMARY KEY,
    name       TEXT NOT NULL,
    user_id    UUID NULL REFERENCES users(user_id) ON DELETE CASCADE,
    team_id    UUID NULL REFERENCES teams(team_id) ON DELETE CASCADE,
    layout     JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK ((user_id IS NOT NULL) <> (team_id IS NOT NULL))
);

-- Typed foreign keys for shares instead of unkeyed polymorphic entity_id + share_type
CREATE TABLE IF NOT EXISTS shares (
    share_id   UUID PRIMARY KEY,
    slug       TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    website_id UUID NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    link_id    UUID NULL REFERENCES links(link_id) ON DELETE CASCADE,
    pixel_id   UUID NULL REFERENCES pixels(pixel_id) ON DELETE CASCADE,
    board_id   UUID NULL REFERENCES boards(board_id) ON DELETE CASCADE,
    parameters JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK (
        ((website_id IS NOT NULL)::int +
         (link_id IS NOT NULL)::int +
         (pixel_id IS NOT NULL)::int +
         (board_id IS NOT NULL)::int) = 1
    )
);
