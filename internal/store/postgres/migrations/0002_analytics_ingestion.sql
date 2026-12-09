-- 0002_analytics_ingestion.sql: Phase 2 analytical ingestion schema with real FKs and lean indexes

CREATE TABLE IF NOT EXISTS sessions (
    session_id  UUID PRIMARY KEY,
    website_id  UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    browser     VARCHAR(20) NOT NULL DEFAULT '',
    os          VARCHAR(20) NOT NULL DEFAULT '',
    device      VARCHAR(20) NOT NULL DEFAULT '',
    screen      VARCHAR(11) NOT NULL DEFAULT '',
    language    VARCHAR(35) NOT NULL DEFAULT '',
    country     CHAR(2) NOT NULL DEFAULT '',
    region      VARCHAR(20) NOT NULL DEFAULT '',
    city        VARCHAR(50) NOT NULL DEFAULT '',
    distinct_id VARCHAR(50) NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_sessions_website_created
    ON sessions(website_id, created_at);
CREATE INDEX IF NOT EXISTS idx_sessions_website_distinct_id
    ON sessions(website_id, distinct_id)
    WHERE distinct_id <> '';

CREATE TABLE IF NOT EXISTS session_links (
    website_id  UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    session_id  UUID NOT NULL,
    distinct_id VARCHAR(50) NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (website_id, distinct_id, session_id)
);

CREATE INDEX IF NOT EXISTS idx_session_links_website_session
    ON session_links(website_id, session_id);

CREATE TABLE IF NOT EXISTS website_events (
    event_id        UUID PRIMARY KEY,
    website_id      UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    session_id      UUID NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
    visit_id        UUID NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    url_path        VARCHAR(500) NOT NULL DEFAULT '',
    url_query       VARCHAR(500) NOT NULL DEFAULT '',
    utm_source      VARCHAR(255) NOT NULL DEFAULT '',
    utm_medium      VARCHAR(255) NOT NULL DEFAULT '',
    utm_campaign    VARCHAR(255) NOT NULL DEFAULT '',
    utm_content     VARCHAR(255) NOT NULL DEFAULT '',
    utm_term        VARCHAR(255) NOT NULL DEFAULT '',
    referrer_path   VARCHAR(500) NOT NULL DEFAULT '',
    referrer_query  VARCHAR(500) NOT NULL DEFAULT '',
    referrer_domain VARCHAR(500) NOT NULL DEFAULT '',
    page_title      VARCHAR(500) NOT NULL DEFAULT '',
    gclid           VARCHAR(255) NOT NULL DEFAULT '',
    fbclid          VARCHAR(255) NOT NULL DEFAULT '',
    msclkid         VARCHAR(255) NOT NULL DEFAULT '',
    ttclid          VARCHAR(255) NOT NULL DEFAULT '',
    li_fat_id       VARCHAR(255) NOT NULL DEFAULT '',
    twclid          VARCHAR(255) NOT NULL DEFAULT '',
    event_type      SMALLINT NOT NULL DEFAULT 1,
    event_name      VARCHAR(50) NOT NULL DEFAULT '',
    tag             VARCHAR(50) NOT NULL DEFAULT '',
    hostname        VARCHAR(100) NOT NULL DEFAULT '',
    lcp             NUMERIC(10,1) NULL,
    inp             NUMERIC(10,1) NULL,
    cls             NUMERIC(10,4) NULL,
    fcp             NUMERIC(10,1) NULL,
    ttfb            NUMERIC(10,1) NULL
);

CREATE INDEX IF NOT EXISTS idx_website_events_website_created
    ON website_events(website_id, created_at);
CREATE INDEX IF NOT EXISTS idx_website_events_website_session_created
    ON website_events(website_id, session_id, created_at);
CREATE INDEX IF NOT EXISTS idx_website_events_website_created_event_name
    ON website_events(website_id, created_at, event_name)
    WHERE event_type = 2;

CREATE TABLE IF NOT EXISTS event_data (
    event_data_id    UUID PRIMARY KEY,
    website_id       UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    website_event_id UUID NOT NULL REFERENCES website_events(event_id) ON DELETE CASCADE,
    data_key         VARCHAR(500) NOT NULL,
    string_value     VARCHAR(500) NULL,
    number_value     NUMERIC(19,4) NULL,
    date_value       TIMESTAMPTZ NULL,
    data_type        SMALLINT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_event_data_website_created_key
    ON event_data(website_id, created_at, data_key);

CREATE TABLE IF NOT EXISTS session_data (
    session_data_id UUID PRIMARY KEY,
    website_id      UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    session_id      UUID NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
    data_key        VARCHAR(500) NOT NULL,
    string_value    VARCHAR(500) NULL,
    number_value    NUMERIC(19,4) NULL,
    date_value      TIMESTAMPTZ NULL,
    data_type       SMALLINT NOT NULL,
    distinct_id     VARCHAR(50) NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL,
    UNIQUE (session_id, data_key)
);

CREATE TABLE IF NOT EXISTS revenues (
    revenue_id UUID PRIMARY KEY,
    website_id UUID NOT NULL REFERENCES websites(website_id) ON DELETE CASCADE,
    session_id UUID NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
    event_id   UUID NOT NULL REFERENCES website_events(event_id) ON DELETE CASCADE,
    event_name VARCHAR(50) NOT NULL,
    currency   VARCHAR(10) NOT NULL,
    revenue    NUMERIC(19,4) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_revenues_website_created
    ON revenues(website_id, created_at);
