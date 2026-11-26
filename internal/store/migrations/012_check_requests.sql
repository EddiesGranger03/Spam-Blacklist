-- Request log: one row per checked item of /v1/check and /v1/check/batch.
--
-- Rows are written in the background by the Kafka consumer of topic check.requests (package aibus), never on the
-- check path. The checked value is never stored in clear: value_enc is sealed like entries (a URL is masked first,
-- query values replaced) and value_blind is a keyed hash to find every check of the same value.
--
-- Partitioned by day: the server creates tomorrow's partitions ahead and drops whole days past
-- REQUEST_LOG_RETENTION_DAYS (DROP TABLE, no row-by-row DELETE, no vacuum debt). The parent has no default partition
-- so a partition can always be created later; the writer creates the partition of a day before copying into it.
CREATE TABLE IF NOT EXISTS check_requests (
    ts          TIMESTAMPTZ NOT NULL,
    api_key_id  BIGINT      NOT NULL,
    endpoint    TEXT        NOT NULL,  -- check | batch
    type        TEXT        NOT NULL,  -- phone | url | other (as sent)
    result      TEXT        NOT NULL,  -- blacklisted | whitelisted | clean | invalid
    entry_id    BIGINT,
    risk_level  SMALLINT    NOT NULL DEFAULT 0, -- 0 none, 1 suspicious, 2 dangerous (URL pre-screening)
    lookalike   TEXT        NOT NULL DEFAULT '',
    value_blind BYTEA       NOT NULL,
    value_enc   BYTEA       NOT NULL,
    key_version SMALLINT    NOT NULL
) PARTITION BY RANGE (ts);

-- BRIN: a few KB per day, keeps time-range queries cheap without slowing the bulk COPY.
CREATE INDEX IF NOT EXISTS check_requests_ts_brin ON check_requests USING brin (ts);
