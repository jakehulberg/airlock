package operations

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func completedSource(t *testing.T, s *Store, a Agent) Task {
	t.Helper()
	ctx := context.Background()
	task := seedTask(t, s, a)
	w, err := s.Claim(ctx, "source", 4)
	if err != nil || w == nil {
		t.Fatalf("claim: %v", err)
	}
	if err = s.Output(ctx, w, "The deployment needs a readiness probe. Preserve the existing access policy."); err != nil {
		t.Fatal(err)
	}
	if err = s.Finish(ctx, w, 0, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec(ctx, `UPDATE attempts SET cleanup_pending=false WHERE id=$1`, w.Attempt); err != nil {
		t.Fatal(err)
	}
	return task
}
func TestFollowUpSnapshotAndExecution(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	a := seedAgent(t, s)
	source := completedSource(t, s, a)
	c, err := s.FollowUpContext(ctx, "owner", source.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c.ResultKind != "output" || c.Hash == "" {
		t.Fatal(c)
	}
	request := FollowUpRequest{Title: "Review readiness", Prompt: "Evaluate this recommendation independently.", AgentID: a.ID, ApprovalRequired: true, ContextHash: c.Hash, IdempotencyKey: "followup-one"}
	follow, err := s.CreateFollowUp(ctx, "owner", source.ID, request)
	if err != nil {
		t.Fatal(err)
	}
	if w, err := s.Claim(ctx, "too-early", 4); err != nil || w != nil {
		t.Fatalf("approval bypass: %v %v", w, err)
	}
	// Original output expiration must not change the reviewed receipt.
	if _, err = s.DB.Exec(ctx, `UPDATE attempts SET output='' WHERE task_id=$1`, source.ID); err != nil {
		t.Fatal(err)
	}
	duplicate, err := s.CreateFollowUp(ctx, "owner", source.ID, request)
	if err != nil || duplicate.ID != follow.ID {
		t.Fatalf("idempotency after expiration: %v %v", duplicate, err)
	}
	if err = s.Action(ctx, "owner", follow.ID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	w, err := s.Claim(ctx, "followup", 4)
	if err != nil || w == nil {
		t.Fatalf("claim followup: %v", err)
	}
	if !strings.HasPrefix(w.Task.Prompt, request.Prompt) || !strings.Contains(w.Task.Prompt, c.Result) || !strings.Contains(w.Task.Prompt, "untrusted reference data") {
		t.Fatal(w.Task.Prompt)
	}
	reopened, err := Open(ctx, s.DB.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.DB.Close()
	detail, err := reopened.Detail(ctx, "owner", follow.ID)
	if err != nil || detail["sourceContext"] == nil {
		t.Fatalf("receipt: %v", err)
	}
	parent, err := s.Detail(ctx, "owner", source.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(parent["followUps"].([]json.RawMessage)) != 1 {
		t.Fatal(parent)
	}
	// The receipt survives source metadata pruning too.
	if _, err = s.DB.Exec(ctx, `DELETE FROM attempts WHERE task_id=$1;`, source.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec(ctx, `DELETE FROM tasks WHERE id=$1`, source.ID); err != nil {
		t.Fatal(err)
	}
	detail, err = s.Detail(ctx, "owner", follow.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(detail["sourceContext"].(json.RawMessage)), `"sourceAvailable": false`) {
		t.Fatal(detail)
	}
}
func TestFollowUpGuards(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	a := seedAgent(t, s)
	source := completedSource(t, s, a)
	if _, err := s.FollowUpContext(ctx, "other", source.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	c, err := s.FollowUpContext(ctx, "owner", source.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := FollowUpRequest{Title: "Next", Prompt: "Review", AgentID: a.ID, ContextHash: c.Hash}
	if _, err = s.CreateFollowUp(ctx, "other", source.ID, req); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	req.ContextHash = "stale"
	if _, err = s.CreateFollowUp(ctx, "owner", source.ID, req); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	req.ContextHash = c.Hash
	req.AgentID = "foreign"
	if _, err = s.CreateFollowUp(ctx, "owner", source.ID, req); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	pending := seedTask(t, s, a)
	if _, err = s.FollowUpContext(ctx, "owner", pending.ID); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec(ctx, `UPDATE tasks SET approval_required=true WHERE id=$1`, source.ID); err != nil {
		t.Fatal(err)
	}
	c, err = s.FollowUpContext(ctx, "owner", source.ID)
	if err != nil {
		t.Fatal(err)
	}
	req.ContextHash = c.Hash
	req.AgentID = a.ID
	follow, err := s.CreateFollowUp(ctx, "owner", source.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	var state string
	if err = s.DB.QueryRow(ctx, `SELECT state FROM tasks WHERE id=$1`, follow.ID).Scan(&state); err != nil || state != "awaiting_approval" {
		t.Fatalf("inherited approval: %s %v", state, err)
	}
}
func TestFollowUpConcurrentIdempotencyAndBounds(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	a := seedAgent(t, s)
	source := completedSource(t, s, a)
	if _, err := s.DB.Exec(ctx, `UPDATE attempts SET output=$2 WHERE task_id=$1`, source.ID, strings.Repeat("界", 30000)); err != nil {
		t.Fatal(err)
	}
	c, err := s.FollowUpContext(ctx, "owner", source.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Truncated || len(c.Result) > 48<<10 || !utf8.ValidString(c.Result) {
		t.Fatal("invalid bounded context")
	}
	var wg sync.WaitGroup
	ids := make(chan string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := s.CreateFollowUp(ctx, "owner", source.ID, FollowUpRequest{Title: "Next", Prompt: "Review", AgentID: a.ID, ContextHash: c.Hash, IdempotencyKey: "same"})
			if err != nil {
				t.Error(err)
				return
			}
			ids <- v.ID
		}()
	}
	wg.Wait()
	close(ids)
	first := ""
	for id := range ids {
		if first == "" {
			first = id
		}
		if id != first {
			t.Fatal("duplicate followup")
		}
	}
	if _, err = s.DB.Exec(ctx, `UPDATE attempts SET result='{"finding":"use a probe"}' WHERE task_id=$1`, source.ID); err != nil {
		t.Fatal(err)
	}
	c, err = s.FollowUpContext(ctx, "owner", source.ID)
	if err != nil || c.ResultKind != "structured result" || c.Truncated {
		t.Fatalf("structured result: %+v %v", c, err)
	}
}
