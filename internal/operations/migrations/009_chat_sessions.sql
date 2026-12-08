CREATE TABLE chat_sessions (
 id text PRIMARY KEY,
 owner text NOT NULL,
 title text NOT NULL,
 agent jsonb NOT NULL,
 claim_name text NOT NULL UNIQUE,
 state text NOT NULL DEFAULT 'provisioning' CHECK(state IN ('provisioning','open','ending','ended')),
 source_context jsonb,
 idempotency_key text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 ended_at timestamptz,
 UNIQUE(owner,idempotency_key)
);
CREATE INDEX chat_sessions_owner ON chat_sessions(owner,created_at DESC);
