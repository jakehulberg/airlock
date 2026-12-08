package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestChatWebJourney(t *testing.T) {
	t.Setenv("AIRLOCK_VISUAL_TEST", "1")
	server := httptest.NewServer(previewHandler(t))
	defer server.Close()
	client := server.Client()
	read := func(resp *http.Response, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("status %d: %s", resp.StatusCode, b)
		}
		return string(b)
	}
	resp, err := client.Post(server.URL+"/operations/api/agents", "application/json", strings.NewReader(`{"name":"Planning agent","pool":"claude","enabled":true,"instructions":"Review the plan."}`))
	var agent map[string]any
	json.Unmarshal([]byte(read(resp, err)), &agent)
	html := read(client.Get(server.URL + "/chats"))
	key := regexp.MustCompile(`name="key" value="([^"]+)"`).FindStringSubmatch(html)
	if len(key) != 2 {
		t.Fatal("missing idempotency key")
	}
	resp, err = client.PostForm(server.URL+"/chats", url.Values{"title": {"Planning together"}, "agent": {agent["id"].(string)}, "key": {key[1]}, "ttl": {"480"}})
	html = read(resp, err)
	chatURL := resp.Request.URL.String()
	if !strings.Contains(html, "Your session stays open between replies.") {
		t.Fatal(html)
	}
	for _, message := range []string{"Review this plan.", "What should we check next?"} {
		html = read(client.PostForm(chatURL+"/messages", url.Values{"prompt": {message}}))
		if !strings.Contains(html, message) {
			t.Fatal("message missing")
		}
		// Follow completion through the rendered stream endpoint before posting the next message.
		streams := regexp.MustCompile(`data-stream="([^"]+)"`).FindAllStringSubmatch(html, -1)
		for _, stream := range streams {
			read(client.Get(server.URL + stream[1]))
		}
	}
	html = read(client.Get(chatURL))
	if !strings.Contains(html, "Review this plan.") || !strings.Contains(html, "What should we check next?") || !strings.Contains(html, `id="reply"`) {
		t.Fatal("conversation did not persist")
	}
	html = read(client.PostForm(chatURL+"/end", url.Values{}))
	if !strings.Contains(html, "This chat has ended.") || strings.Contains(html, `id="reply"`) || !strings.Contains(html, "What should we check next?") {
		t.Fatal("ended conversation lost history or allows reply")
	}
}
