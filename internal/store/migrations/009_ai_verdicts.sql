-- AI verdicts (POST /v1/ai/verdicts).
--
-- 1) api_keys.scopes: what a key may call. DEFAULT '{check}' keeps every existing key exactly as it was
--    (it can call /v1/check and /v1/check/batch, nothing else). 'ai_write' lets a key write AI verdicts.
--    A constant default is metadata-only on PostgreSQL 11+, so this does not rewrite or long-lock the table.
ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS scopes TEXT[] NOT NULL DEFAULT '{check}'
        CHECK (scopes <@ ARRAY['check', 'ai_write']::text[]);

-- 2) ai_entries: which blacklist entries an AI key wrote, and the entry's updated_at right after that write.
--    An entry is "AI-owned" only while blacklist_entries.updated_at still equals entry_updated_at: any admin
--    edit, import upsert or status change bumps updated_at, so the admin's version wins from then on.
--    A row whose entry no longer exists means someone removed the AI entry: the AI must not re-add it.
--    blacklist_entries is not touched (no new column, no trigger); value_hash/value_blind identify the key
--    without plaintext, exactly like blacklist_entries does.
CREATE TABLE IF NOT EXISTS ai_entries (
    id               BIGSERIAL   PRIMARY KEY,
    entry_id         BIGINT      NOT NULL,
    type             TEXT        NOT NULL,
    match_type       TEXT        NOT NULL,
    value_hash       BIGINT      NOT NULL,
    value_blind      BYTEA       NOT NULL DEFAULT ''::bytea,
    api_key_id       BIGINT      NOT NULL,
    key_name         TEXT        NOT NULL DEFAULT '',
    entry_updated_at TIMESTAMPTZ NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS ai_entries_key_uniq ON ai_entries (value_hash, type, match_type, value_blind);
CREATE INDEX IF NOT EXISTS ai_entries_entry_idx ON ai_entries (entry_id);

-- 3) ai_notifications: what admins review on /admin/ai. One OPEN row per (key, action): the same verdict sent
--    again bumps hits/last_seen_at instead of adding rows. value/reason are encrypted like entries
--    (key_version names the data key); value_hash/value_blind identify the key.
CREATE TABLE IF NOT EXISTS ai_notifications (
    id              BIGSERIAL   PRIMARY KEY,
    api_key_id      BIGINT      NOT NULL,
    key_name        TEXT        NOT NULL DEFAULT '',
    entry_id        BIGINT,
    type            TEXT        NOT NULL,
    match_type      TEXT        NOT NULL,
    value_hash      BIGINT      NOT NULL,
    value_blind     BYTEA       NOT NULL DEFAULT ''::bytea,
    value_enc       BYTEA       NOT NULL,
    reason_enc      BYTEA       NOT NULL,
    key_version     SMALLINT    NOT NULL,
    verdict         TEXT        NOT NULL,
    confidence      REAL        NOT NULL CHECK (confidence >= 0 AND confidence <= 1),
    model           TEXT        NOT NULL DEFAULT '',
    external_id     TEXT        NOT NULL DEFAULT '',
    action          TEXT        NOT NULL,
    hits            INT         NOT NULL DEFAULT 1,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    acknowledged_by TEXT,
    acknowledged_at TIMESTAMPTZ,
    resolution      TEXT
);
CREATE UNIQUE INDEX IF NOT EXISTS ai_notifications_open_uniq
    ON ai_notifications (value_hash, type, match_type, value_blind, action) WHERE acknowledged_at IS NULL;
CREATE INDEX IF NOT EXISTS ai_notifications_key_idx ON ai_notifications (value_hash, type, match_type);
CREATE INDEX IF NOT EXISTS ai_notifications_open_idx ON ai_notifications (id) WHERE acknowledged_at IS NULL;
CREATE INDEX IF NOT EXISTS ai_notifications_entry_idx ON ai_notifications (entry_id) WHERE entry_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ai_notifications_extid_idx
    ON ai_notifications (api_key_id, external_id) WHERE external_id <> '';
