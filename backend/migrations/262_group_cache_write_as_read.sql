ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS cache_write_as_read BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN groups.cache_write_as_read IS
    'Whether cache write tokens from OpenAI API key accounts in this group are recorded and billed as cache reads';
