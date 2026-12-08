package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFollowUpHTTPJourney(t *testing.T) {
	t.Setenv("AIRLOCK_PREVIEW_FOLLOWUPS", "1")
	server := httptest.NewServer(previewHandler(t))
	defer server.Close()
	request := func(method, path string, body any, status int) map[string]any {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, server.URL+"/operations/api"+path, rd)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, b)
		}
		if !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
			t.Fatal("API must return JSON")
		}
		var result map[string]any
		if err = json.NewDecoder(resp.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	snapshot := request("GET", "", nil, 200)
	source := snapshot["tasks"].([]any)[0].(map[string]any)
	id := source["id"].(string)
	receipt := request("GET", "/tasks/"+id+"/follow-up-context", nil, 200)
	body := map[string]any{"title": "Independent review", "prompt": "Challenge the recommendation.", "agentId": source["agent_id"], "contextHash": receipt["hash"], "approvalRequired": true, "idempotencyKey": "browser-followup"}
	created := request("POST", "/tasks/"+id+"/follow-ups", body, 200)
	nextID := created["id"].(string)
	detail := request("GET", "/tasks/"+nextID, nil, 200)
	if detail["task"].(map[string]any)["state"] != "awaiting_approval" || detail["sourceContext"].(map[string]any)["sourceId"] != id {
		t.Fatal(detail)
	}
	err := request("GET", "/tasks/"+nextID+"/follow-up-context", nil, 409)
	if !strings.Contains(err["error"].(string), "wait for the source task") {
		t.Fatal(err)
	}
	again := request("POST", "/tasks/"+id+"/follow-ups", body, 200)
	if again["id"] != nextID {
		t.Fatal("duplicate")
	}
	request("POST", "/tasks/"+nextID+"/approve", map[string]any{}, 200)
	detail = request("GET", "/tasks/"+nextID, nil, 200)
	if detail["task"].(map[string]any)["state"] != "queued" {
		t.Fatal(detail)
	}
	parent := request("GET", "/tasks/"+id, nil, 200)
	if len(parent["followUps"].([]any)) != 1 {
		t.Fatal(parent)
	}
}
