-- 0004_events_sessions_indexes.sql: Phase 4 events, event_data, session_data, and session_links indexes

CREATE INDEX IF NOT EXISTS idx_event_data_website_event_id ON event_data (website_event_id);
CREATE INDEX IF NOT EXISTS idx_session_data_website_key ON session_data (website_id, data_key);
CREATE INDEX IF NOT EXISTS idx_session_links_website_distinct ON session_links (website_id, distinct_id);
