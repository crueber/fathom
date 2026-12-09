-- 0010_security_hardening.sql: Share creator tracking for revocation on member removal

ALTER TABLE shares
    ADD COLUMN IF NOT EXISTS created_by UUID NULL REFERENCES users(user_id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_shares_created_by
    ON shares (created_by)
    WHERE created_by IS NOT NULL;
