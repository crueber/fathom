-- 0009_phase7_indexes.sql: Phase 7 visit lookup and foreign-key indexes

CREATE INDEX IF NOT EXISTS idx_website_events_website_visit
    ON website_events (website_id, visit_id);

CREATE INDEX IF NOT EXISTS idx_session_replays_session
    ON session_replays (session_id);

CREATE INDEX IF NOT EXISTS idx_saved_replays_session
    ON saved_replays (session_id);

CREATE INDEX IF NOT EXISTS idx_saved_replays_user
    ON saved_replays (user_id)
    WHERE user_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_heatmap_events_session
    ON heatmap_events (session_id);

CREATE INDEX IF NOT EXISTS idx_error_issues_resolved_by
    ON error_issues (resolved_by)
    WHERE resolved_by IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_error_events_session
    ON error_events (session_id)
    WHERE session_id IS NOT NULL;
