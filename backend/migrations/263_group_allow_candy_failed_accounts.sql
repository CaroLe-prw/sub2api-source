ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS allow_candy_failed_accounts BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN groups.allow_candy_failed_accounts IS
    'Whether this group may keep scheduling OpenAI accounts paused by consecutive candy test failures';
