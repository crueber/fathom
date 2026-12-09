-- 0006_events_index_tuning.sql: Drop redundant session_links index covered by PK and tune event_data lookup index

DROP INDEX IF EXISTS idx_session_links_website_distinct;
CREATE INDEX IF NOT EXISTS idx_event_data_event_website_created ON event_data (website_event_id, website_id, created_at);
