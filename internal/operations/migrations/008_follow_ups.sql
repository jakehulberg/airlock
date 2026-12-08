-- One bounded, immutable source receipt per follow-up. Source pruning does not
-- delete the receipt or the independently runnable follow-up.
CREATE TABLE task_context (
 task_id text PRIMARY KEY REFERENCES tasks ON DELETE CASCADE,
 source_task_id text REFERENCES tasks ON DELETE SET NULL,
 receipt jsonb NOT NULL,
 CHECK(octet_length(receipt::text) <= 524288)
);
CREATE INDEX task_context_source ON task_context(source_task_id);
