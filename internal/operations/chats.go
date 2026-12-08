package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Chat struct {
	ID            string         `json:"id"`
	Title         string         `json:"title"`
	Agent         Agent          `json:"agent"`
	ClaimName     string         `json:"claimName"`
	State         string         `json:"state"`
	Created       time.Time      `json:"created"`
	Expires       time.Time      `json:"expires"`
	SourceContext *SourceContext `json:"sourceContext,omitempty"`
}
type CreateChat struct {
	Title          string `json:"title"`
	AgentID        string `json:"agentId"`
	TTLMinutes     int    `json:"ttlMinutes"`
	IdempotencyKey string `json:"idempotencyKey"`
	SourceTaskID   string `json:"sourceTaskId,omitempty"`
	ContextHash    string `json:"contextHash,omitempty"`
}

const chatColumns = `id,title,agent,claim_name,state,created_at,expires_at,source_context`

func scanChat(row pgx.Row) (Chat, error) {
	var c Chat
	var agent, source []byte
	err := row.Scan(&c.ID, &c.Title, &agent, &c.ClaimName, &c.State, &c.Created, &c.Expires, &source)
	if err == pgx.ErrNoRows {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	if err = json.Unmarshal(agent, &c.Agent); err != nil {
		return c, err
	}
	if source != nil {
		if err = json.Unmarshal(source, &c.SourceContext); err != nil {
			return c, err
		}
	}
	return c, nil
}
func (s *Store) Chat(ctx context.Context, owner, id string) (Chat, error) {
	return scanChat(s.DB.QueryRow(ctx, `SELECT `+chatColumns+` FROM chat_sessions WHERE owner=$1 AND id=$2`, owner, id))
}
func (s *Store) ChatByClaim(ctx context.Context, owner, claim string) (Chat, error) {
	return scanChat(s.DB.QueryRow(ctx, `SELECT `+chatColumns+` FROM chat_sessions WHERE owner=$1 AND claim_name=$2`, owner, claim))
}
func (s *Store) Chats(ctx context.Context, owner string) ([]Chat, error) {
	rows, err := s.DB.Query(ctx, `SELECT id,title,agent,claim_name,state,created_at,expires_at,NULL FROM chat_sessions WHERE owner=$1 ORDER BY created_at DESC LIMIT 200`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Chat{}
	for rows.Next() {
		c, err := scanChat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ReserveChat commits the session identity before provisioning. Retrying creation
// uses the same claim name; a failed Kubernetes request cannot create duplicates.
func (s *Store) ReserveChat(ctx context.Context, owner string, r CreateChat, ttl time.Duration) (Chat, error) {
	var c Chat
	if strings.TrimSpace(r.Title) == "" || len(r.Title) > 800 || r.IdempotencyKey == "" || len(r.IdempotencyKey) > 200 || ttl < time.Minute {
		return c, fmt.Errorf("%w: title, agent, session lifetime and request key are required", ErrInvalid)
	}
	err := s.Transaction(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,29))`, owner); err != nil {
			return err
		}
		prior, err := scanChat(tx.QueryRow(ctx, `SELECT `+chatColumns+` FROM chat_sessions WHERE owner=$1 AND idempotency_key=$2`, owner, r.IdempotencyKey))
		if err == nil {
			c = prior
			return nil
		}
		if err != ErrNotFound {
			return err
		}
		var count int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM chat_sessions WHERE owner=$1 AND state<>'ended' AND expires_at>now()`, owner).Scan(&count); err != nil {
			return err
		}
		if count >= 10 {
			return fmt.Errorf("%w: end an existing chat before starting another; at most 10 sessions may be open", ErrConflict)
		}
		var definition []byte
		if err = tx.QueryRow(ctx, `SELECT definition FROM agents WHERE owner=$1 AND id=$2 AND (definition->>'enabled')::boolean`, owner, r.AgentID).Scan(&definition); err == pgx.ErrNoRows {
			return fmt.Errorf("%w: agent unavailable", ErrInvalid)
		} else if err != nil {
			return err
		}
		if err = json.Unmarshal(definition, &c.Agent); err != nil {
			return err
		}
		var receipt []byte
		if r.SourceTaskID != "" {
			source, err := sourceContext(ctx, tx, owner, r.SourceTaskID)
			if err != nil {
				return err
			}
			if source.Hash != r.ContextHash {
				return fmt.Errorf("%w: review the source context again", ErrConflict)
			}
			c.SourceContext = &source
			receipt = jsonBytes(source)
		}
		c.ID = ID()
		c.Title = strings.TrimSpace(r.Title)
		c.ClaimName = "airlock-chat-" + c.ID
		c.State = "provisioning"
		c.Created = time.Now().UTC()
		c.Expires = c.Created.Add(ttl)
		_, err = tx.Exec(ctx, `INSERT INTO chat_sessions(id,owner,title,agent,claim_name,source_context,idempotency_key,created_at,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, c.ID, owner, c.Title, definition, c.ClaimName, receipt, r.IdempotencyKey, c.Created, c.Expires)
		if err != nil {
			return err
		}
		return audit(ctx, tx, owner, "chat.created", c.ID)
	})
	return c, err
}
func (s *Store) OpenChat(ctx context.Context, owner, id string) error {
	tag, err := s.DB.Exec(ctx, `UPDATE chat_sessions SET state='open' WHERE owner=$1 AND id=$2 AND state='provisioning' AND expires_at>now()`, owner, id)
	if err == nil && tag.RowsAffected() == 0 {
		c, e := s.Chat(ctx, owner, id)
		if e != nil {
			return e
		}
		if c.State != "open" || !time.Now().Before(c.Expires) {
			return ErrConflict
		}
	}
	return err
}
func (s *Store) EndChat(ctx context.Context, owner, id string, finished bool) error {
	state := "ending"
	if finished {
		state = "ended"
	}
	tag, err := s.DB.Exec(ctx, `UPDATE chat_sessions SET state=$3,ended_at=COALESCE(ended_at,now()) WHERE owner=$1 AND id=$2 AND state<>'ended'`, owner, id, state)
	if err == nil && tag.RowsAffected() == 0 {
		_, err = s.Chat(ctx, owner, id)
	}
	return err
}

// ChatPrompt snapshots the role for the life of a conversation. Role edits only
// affect new chats. The UI stores each user's message without this hidden prefix.
func ChatPrompt(c Chat, message string) string {
	prompt := c.Agent.Instructions + "\n\n" + message
	if c.SourceContext != nil {
		prompt += contextPrompt(jsonBytes(c.SourceContext))
	}
	return prompt
}

// ChatAgents lists only eligible role definitions, without loading task history.
func (s *Store) ChatAgents(ctx context.Context, owner string) ([]Agent, error) {
	rows, err := s.DB.Query(ctx, `SELECT definition FROM agents WHERE owner=$1 AND (definition->>'enabled')::boolean ORDER BY updated_at DESC LIMIT 200`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	agents := []Agent{}
	for rows.Next() {
		var b []byte
		var agent Agent
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &agent); err != nil {
			return nil, err
		}
		agents = append(agents, agent)
	}
	return agents, rows.Err()
}
