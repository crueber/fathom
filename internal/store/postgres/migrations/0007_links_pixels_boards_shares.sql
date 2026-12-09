-- 0007_links_pixels_boards_shares.sql: Phase 6 links, pixels, boards, shares schema additions & event tables

ALTER TABLE boards
    ADD COLUMN IF NOT EXISTS board_type TEXT NOT NULL DEFAULT 'mixed'
    CHECK (board_type IN ('dashboard', 'mixed', 'website', 'pixel', 'link'));

ALTER TABLE boards
    ADD COLUMN IF NOT EXISTS description TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_boards_user_dashboard
    ON boards(user_id)
    WHERE board_type = 'dashboard' AND user_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_links_user_id ON links(user_id) WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_links_team_id ON links(team_id) WHERE team_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_pixels_user_id ON pixels(user_id) WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_pixels_team_id ON pixels(team_id) WHERE team_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_boards_user_id ON boards(user_id) WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_boards_team_id ON boards(team_id) WHERE team_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_shares_website_id ON shares(website_id) WHERE website_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_shares_link_id ON shares(link_id) WHERE link_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_shares_pixel_id ON shares(pixel_id) WHERE pixel_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_shares_board_id ON shares(board_id) WHERE board_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS link_events (
    event_id        UUID PRIMARY KEY,
    link_id         UUID NOT NULL REFERENCES links(link_id) ON DELETE CASCADE,
    session_id      UUID NOT NULL,
    visit_id        UUID NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    url_path        VARCHAR(500) NOT NULL DEFAULT '',
    url_query       VARCHAR(500) NOT NULL DEFAULT '',
    utm_source      VARCHAR(255) NOT NULL DEFAULT '',
    utm_medium      VARCHAR(255) NOT NULL DEFAULT '',
    utm_campaign    VARCHAR(255) NOT NULL DEFAULT '',
    utm_content     VARCHAR(255) NOT NULL DEFAULT '',
    utm_term        VARCHAR(255) NOT NULL DEFAULT '',
    referrer_domain VARCHAR(500) NOT NULL DEFAULT '',
    hostname        VARCHAR(100) NOT NULL DEFAULT '',
    browser         VARCHAR(20) NOT NULL DEFAULT '',
    os              VARCHAR(20) NOT NULL DEFAULT '',
    device          VARCHAR(20) NOT NULL DEFAULT '',
    screen          VARCHAR(11) NOT NULL DEFAULT '',
    language        VARCHAR(35) NOT NULL DEFAULT '',
    country         CHAR(2) NOT NULL DEFAULT '',
    region          VARCHAR(20) NOT NULL DEFAULT '',
    city            VARCHAR(50) NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_link_events_link_created ON link_events(link_id, created_at);

CREATE TABLE IF NOT EXISTS pixel_events (
    event_id        UUID PRIMARY KEY,
    pixel_id        UUID NOT NULL REFERENCES pixels(pixel_id) ON DELETE CASCADE,
    session_id      UUID NOT NULL,
    visit_id        UUID NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    url_path        VARCHAR(500) NOT NULL DEFAULT '',
    url_query       VARCHAR(500) NOT NULL DEFAULT '',
    utm_source      VARCHAR(255) NOT NULL DEFAULT '',
    utm_medium      VARCHAR(255) NOT NULL DEFAULT '',
    utm_campaign    VARCHAR(255) NOT NULL DEFAULT '',
    utm_content     VARCHAR(255) NOT NULL DEFAULT '',
    utm_term        VARCHAR(255) NOT NULL DEFAULT '',
    referrer_domain VARCHAR(500) NOT NULL DEFAULT '',
    hostname        VARCHAR(100) NOT NULL DEFAULT '',
    browser         VARCHAR(20) NOT NULL DEFAULT '',
    os              VARCHAR(20) NOT NULL DEFAULT '',
    device          VARCHAR(20) NOT NULL DEFAULT '',
    screen          VARCHAR(11) NOT NULL DEFAULT '',
    language        VARCHAR(35) NOT NULL DEFAULT '',
    country         CHAR(2) NOT NULL DEFAULT '',
    region          VARCHAR(20) NOT NULL DEFAULT '',
    city            VARCHAR(50) NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_pixel_events_pixel_created ON pixel_events(pixel_id, created_at);
