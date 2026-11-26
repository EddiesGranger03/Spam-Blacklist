-- URL review queue: unlisted URLs that the server's pre-screening wants the AI team to look at.
--
-- One row per MASKED URL (query values are replaced before anything is stored), so the same link checked many times is
-- one row with a hit counter. URL, block target and reasons are encrypted like entries; url_blind is a keyed hash used
-- only to find the row again. Rows are transient: they expire (URL_REVIEW_TTL) and the number of open rows is capped
-- (URL_REVIEW_MAX_PENDING). An answered row stays until it expires so the same link is not analysed twice.
CREATE TABLE IF NOT EXISTS url_review_queue (
    id            BIGSERIAL   PRIMARY KEY,
    url_blind     BYTEA       NOT NULL,
    url_enc       BYTEA       NOT NULL,
    target_enc    BYTEA       NOT NULL,
    reasons_enc   BYTEA       NOT NULL,
    key_version   SMALLINT    NOT NULL,
    match_type    TEXT        NOT NULL CHECK (match_type IN ('exact', 'prefix', 'domain')),
    level         SMALLINT    NOT NULL CHECK (level BETWEEN 0 AND 2), -- 0 sample, 1 suspicious, 2 dangerous
    score         REAL        NOT NULL,
    hits          BIGINT      NOT NULL DEFAULT 1,
    attempts      INT         NOT NULL DEFAULT 0,
    leased_until  TIMESTAMPTZ,
    leased_by     BIGINT,
    done_at       TIMESTAMPTZ,
    verdict       TEXT,
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at    TIMESTAMPTZ NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS url_review_queue_blind_uniq ON url_review_queue (url_blind);
-- Pull order: most concerning first. hits is deliberately not indexed so counting a repeat stays a cheap (HOT) update.
CREATE INDEX IF NOT EXISTS url_review_queue_pull_idx ON url_review_queue (level DESC, score DESC, id) WHERE done_at IS NULL;
CREATE INDEX IF NOT EXISTS url_review_queue_expiry_idx ON url_review_queue (expires_at);
