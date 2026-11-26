-- Sharded audit chain: rows are spread over several independent hash chains so concurrent writers do not all queue on
-- one advisory lock. Each row records the chain it belongs to; existing rows (and rows from writers that predate this
-- column) are chain 0, which is exactly the old single chain, so they verify unchanged.
-- ADD COLUMN with a constant default does not rewrite the table (PostgreSQL 11+).
ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS chain_shard SMALLINT NOT NULL DEFAULT 0;

-- Head lookup for one chain (latest row of that shard). Deliberately NOT a partial index on entry_hash: writeAudit sets
-- entry_hash with an UPDATE right after the INSERT, and an index that mentions entry_hash would make that UPDATE
-- non-HOT (every index touched again) while the chain lock is held.
CREATE INDEX IF NOT EXISTS audit_logs_chain_head ON audit_logs (chain_shard, id DESC);
