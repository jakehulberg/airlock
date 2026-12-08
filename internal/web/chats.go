package web

import (
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jakehulberg/airlock/internal/api"
	"github.com/jakehulberg/airlock/internal/operations"
)

type chatView struct {
	Chat                               operations.Chat
	Claim                              *api.Claim
	Messages                           []api.Task
	State, Message                     string
	CanSend, Running, ApprovalRequired bool
}
type sessionLength struct {
	Minutes int
	Label   string
}
type chatsPage struct {
	Lengths                          []sessionLength
	Chats                            []operations.Chat
	Agents                           []operations.Agent
	DefaultTTLMinutes, MaxTTLMinutes int
	SelectedAgent, RequestKey        string
	Source                           *operations.SourceContext
}

func (s *Server) chats(w http.ResponseWriter, r *http.Request) {
	var data chatsPage
	if err := s.Orchestrator.do(r.Context(), userFrom(r.Context()), "GET", "/v1/chats", nil, &data); err != nil {
		s.fail(w, r, err)
		return
	}
	for _, minutes := range []int{60, 240, 480, data.DefaultTTLMinutes, data.MaxTTLMinutes} {
		if minutes < 1 || minutes > data.MaxTTLMinutes {
			continue
		}
		found := false
		for _, length := range data.Lengths {
			if length.Minutes == minutes {
				found = true
			}
		}
		if !found {
			data.Lengths = append(data.Lengths, sessionLength{minutes, humanDuration(time.Duration(minutes) * time.Minute)})
		}
	}
	slices.SortFunc(data.Lengths, func(a, b sessionLength) int { return a.Minutes - b.Minutes })
	data.SelectedAgent = r.URL.Query().Get("agent")
	data.RequestKey = operations.ID()
	if source := r.URL.Query().Get("source"); source != "" {
		if err := s.Orchestrator.do(r.Context(), userFrom(r.Context()), "GET", "/v1/operations/tasks/"+esc(source)+"/follow-up-context", nil, &data.Source); err != nil {
			s.fail(w, r, err)
			return
		}
		data.SelectedAgent = data.Source.AgentID
	}
	s.render(w, r, 200, "chats", "Chats", data)
}
func (s *Server) createChat(w http.ResponseWriter, r *http.Request) {
	ttl, _ := strconv.Atoi(r.FormValue("ttl"))
	input := operations.CreateChat{Title: r.FormValue("title"), AgentID: r.FormValue("agent"), TTLMinutes: ttl, IdempotencyKey: r.FormValue("key"), SourceTaskID: r.FormValue("source"), ContextHash: r.FormValue("hash")}
	var c operations.Chat
	if err := s.Orchestrator.do(r.Context(), userFrom(r.Context()), "POST", "/v1/chats", input, &c); err != nil {
		s.fail(w, r, err)
		return
	}
	// Provision only in response to this explicit POST. The durable chat remains
	// discoverable and retryable even when Kubernetes cannot prepare it.
	err := s.Orchestrator.do(r.Context(), userFrom(r.Context()), "POST", "/v1/chats/"+esc(c.ID)+"/prepare", nil, nil)
	target := "/chats/" + esc(c.ID)
	if err != nil {
		target += "?prepare=failed"
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}
func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	var data chatView
	if err := s.Orchestrator.do(r.Context(), userFrom(r.Context()), "GET", "/v1/chats/"+esc(r.PathValue("id")), nil, &data); err != nil {
		s.fail(w, r, err)
		return
	}
	slices.Reverse(data.Messages)
	for i := range data.Messages {
		if data.Messages[i].Status == api.TaskRunning {
			data.Messages[i].Output = ""
		}
	}
	if r.URL.Query().Get("prepare") == "failed" {
		data.Message = "The environment could not be prepared. Retry below; your chat is saved."
	}
	s.render(w, r, 200, "conversation", data.Chat.Title, data)
}
func (s *Server) chatAction(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if action != "prepare" && action != "end" && action != "messages" {
		http.NotFound(w, r)
		return
	}
	var body any
	if action == "messages" {
		body = api.CreateTask{Prompt: r.FormValue("prompt"), Approved: r.FormValue("approved") == "true"}
	}
	if err := s.Orchestrator.do(r.Context(), userFrom(r.Context()), "POST", "/v1/chats/"+esc(r.PathValue("id"))+"/"+action, body, nil); err != nil {
		s.fail(w, r, err)
		return
	}
	target := "/chats/" + esc(r.PathValue("id"))
	if action == "messages" {
		target += "#reply"
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}
