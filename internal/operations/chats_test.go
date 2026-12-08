package operations

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestChatReservationLifecycle(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	a := seedAgent(t, s)
	a.Instructions = "Remember the project requirements."
	if _, err := s.SaveAgent(ctx, "owner", a); err != nil {
		t.Fatal(err)
	}
	req := CreateChat{Title: "Project planning", AgentID: a.ID, IdempotencyKey: "chat-one"}
	c, err := s.ReserveChat(ctx, "owner", req, 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			again, e := s.ReserveChat(ctx, "owner", req, time.Hour)
			if e != nil || again.ID != c.ID {
				t.Errorf("duplicate reservation: %v %v", again, e)
			}
		}()
	}
	wg.Wait()
	if _, err = s.Chat(ctx, "other", c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("owner isolation", err)
	}
	if err = s.OpenChat(ctx, "owner", c.ID); err != nil {
		t.Fatal(err)
	}
	a.Instructions = "Changed role"
	s.SaveAgent(ctx, "owner", a)
	saved, err := s.Chat(ctx, "owner", c.ID)
	if err != nil || saved.Agent.Instructions != c.Agent.Instructions {
		t.Fatal("role not snapshotted", err)
	}
	if err = s.EndChat(ctx, "owner", c.ID, false); err != nil {
		t.Fatal(err)
	}
	if err = s.OpenChat(ctx, "owner", c.ID); !errors.Is(err, ErrConflict) {
		t.Fatal("reopened ending session", err)
	}
	if err = s.EndChat(ctx, "owner", c.ID, true); err != nil {
		t.Fatal(err)
	}
	saved, err = s.Chat(ctx, "owner", c.ID)
	if err != nil || saved.State != "ended" {
		t.Fatal(saved, err)
	}
}

func TestChatExpiryQuotaAndSource(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	a := seedAgent(t, s)
	source := completedSource(t, s, a)
	receipt, err := s.FollowUpContext(ctx, "owner", source.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := CreateChat{Title: "Discuss", AgentID: a.ID, IdempotencyKey: "source", SourceTaskID: source.ID, ContextHash: "stale"}
	if _, err = s.ReserveChat(ctx, "owner", req, time.Hour); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	req.ContextHash = receipt.Hash
	c, err := s.ReserveChat(ctx, "owner", req, time.Hour)
	if err != nil || c.SourceContext == nil || c.SourceContext.Result != receipt.Result {
		t.Fatal(c, err)
	}
	for range 9 {
		req.SourceTaskID = ""
		req.IdempotencyKey = ID()
		if _, err = s.ReserveChat(ctx, "owner", req, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	req.IdempotencyKey = ID()
	if _, err = s.ReserveChat(ctx, "owner", req, time.Hour); !errors.Is(err, ErrConflict) {
		t.Fatal("quota", err)
	}
	if _, err = s.DB.Exec(ctx, "UPDATE chat_sessions SET expires_at=now()-interval '1 minute' WHERE id=$1", c.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.OpenChat(ctx, "owner", c.ID); !errors.Is(err, ErrConflict) {
		t.Fatal("expired reopened", err)
	}
	if _, err = s.ReserveChat(ctx, "owner", req, time.Hour); err != nil {
		t.Fatal(err)
	}
}
