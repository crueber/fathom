-- 0005_product_reports.sql: Phase 5 product reports schema additions & indexes

ALTER TABLE funnels ADD COLUMN IF NOT EXISTS description TEXT NOT NULL DEFAULT '';
ALTER TABLE goals ADD COLUMN IF NOT EXISTS description TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_funnels_website_id ON funnels (website_id);
CREATE INDEX IF NOT EXISTS idx_goals_website_id ON goals (website_id);
CREATE INDEX IF NOT EXISTS idx_revenues_website_currency_created ON revenues (website_id, UPPER(currency), created_at);
CREATE INDEX IF NOT EXISTS idx_website_events_website_perf_created ON website_events (website_id, created_at) WHERE event_type = 5;
