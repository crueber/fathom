-- 0003_analytics_indexes.sql: Phase 3 analytics indexes and annotation metadata columns

ALTER TABLE annotations ADD COLUMN IF NOT EXISTS user_id UUID NULL REFERENCES users(user_id) ON DELETE SET NULL;
ALTER TABLE annotations ADD COLUMN IF NOT EXISTS all_day BOOLEAN NOT NULL DEFAULT TRUE;

CREATE INDEX IF NOT EXISTS idx_segments_website_id ON segments (website_id);
CREATE INDEX IF NOT EXISTS idx_cohorts_website_id ON cohorts (website_id);
CREATE INDEX IF NOT EXISTS idx_annotations_website_date ON annotations (website_id, event_date DESC);
CREATE INDEX IF NOT EXISTS idx_website_events_website_event_type_created ON website_events (website_id, event_type, created_at);
