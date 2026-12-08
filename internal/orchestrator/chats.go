package orchestrator

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jakehulberg/airlock/internal/api"
	"github.com/jakehulberg/airlock/internal/operations"
)

type chatView struct {
	Chat             operations.Chat `json:"chat"`
	Claim            *api.Claim      `json:"claim,omitempty"`
	Messages         []api.Task      `json:"messages"`
	State            string          `json:"state"`
	Message          string          `json:"message,omitempty"`
	CanSend          bool            `json:"canSend"`
	Running          bool            `json:"running"`
	ApprovalRequired bool            `json:"approvalRequired"`
}

func (s *Server) chatRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/chats", func(w http.ResponseWriter, r *http.Request) {
		chats, err := s.Store.Chats(r.Context(), user(r))
		if err != nil {
			s.operationResponse(w, r, nil, err)
			return
		}
		ttl := s.ChatTTL
		if ttl == 0 {
			ttl = min(8*time.Hour, s.Sandboxes.MaxTTL)
		}
		agents, err := s.Store.ChatAgents(r.Context(), user(r))
		if err != nil {
			s.operationResponse(w, r, nil, err)
			return
		}
		s.operationResponse(w, r, map[string]any{"agents": agents, "chats": chats, "defaultTTLMinutes": int(ttl.Minutes()), "maxTTLMinutes": int(s.Sandboxes.MaxTTL.Minutes())}, nil)
	})
	mux.HandleFunc("POST /v1/chats", s.createChat)
	mux.HandleFunc("POST /v1/chats/{id}/prepare", s.prepareChat)
	mux.HandleFunc("GET /v1/chats/{id}", s.getChat)
	mux.HandleFunc("POST /v1/chats/{id}/end", s.endChat)
	mux.HandleFunc("POST /v1/chats/{id}/messages", func(w http.ResponseWriter, r *http.Request) {
		c, err := s.Store.Chat(r.Context(), user(r), r.PathValue("id"))
		if err != nil {
			s.operationResponse(w, r, nil, err)
			return
		}
		var input api.CreateTask
		if !decode(w, r, &input) {
			return
		}
		task, err := s.Tasks.StartApproved(r.Context(), user(r), c.ClaimName, input.Prompt, input.Approved)
		s.respondCode(w, r, http.StatusCreated, task, err)
	})
}
func (s *Server) createChat(w http.ResponseWriter, r *http.Request) {
	var input operations.CreateChat
	if !decode(w, r, &input) {
		return
	}
	ttl := s.ChatTTL
	if ttl == 0 {
		ttl = min(8*time.Hour, s.Sandboxes.MaxTTL)
	}
	if input.TTLMinutes != 0 {
		ttl = time.Duration(input.TTLMinutes) * time.Minute
	}
	if ttl < time.Minute || ttl > s.Sandboxes.MaxTTL {
		s.operationResponse(w, r, nil, operations.ErrInvalid)
		return
	}
	c, err := s.Store.ReserveChat(r.Context(), user(r), input, ttl)
	s.operationResponse(w, r, c, err) // The UI prepares this durable session separately; retrying is safe.
}
func (s *Server) prepareChat(w http.ResponseWriter, r *http.Request) {
	c, err := s.Store.Chat(r.Context(), user(r), r.PathValue("id"))
	if err != nil {
		s.operationResponse(w, r, nil, err)
		return
	}
	if (c.State != "provisioning" && c.State != "open") || !time.Now().Before(c.Expires) {
		s.operationResponse(w, r, nil, operations.ErrConflict)
		return
	}
	claim, err := s.Sandboxes.Get(r.Context(), user(r), c.ClaimName)
	if errors.Is(err, ErrNotFound) && c.State == "provisioning" {
		claim, err = s.Sandboxes.Create(r.Context(), user(r), r.Header.Get(api.HeaderUserName), api.CreateClaim{Name: c.ClaimName, Pool: c.Agent.Pool, ShutdownTime: c.Expires})
		if errors.Is(err, ErrConflict) {
			claim, err = s.Sandboxes.Get(r.Context(), user(r), c.ClaimName)
		}
	}
	if err != nil {
		s.respond(w, r, nil, err)
		return
	}
	if err = s.Store.OpenChat(r.Context(), user(r), c.ID); err != nil {
		// An end request racing provisioning must not leave an untracked environment.
		if current, e := s.Store.Chat(r.Context(), user(r), c.ID); e == nil && (current.State == "ending" || current.State == "ended" || !time.Now().Before(current.Expires)) {
			_ = s.Sandboxes.Delete(r.Context(), user(r), c.ClaimName)
		}
		s.operationResponse(w, r, nil, err)
		return
	}
	s.respond(w, r, claim, nil)
}
func (s *Server) getChat(w http.ResponseWriter, r *http.Request) {
	c, err := s.Store.Chat(r.Context(), user(r), r.PathValue("id"))
	if err != nil {
		s.operationResponse(w, r, nil, err)
		return
	}
	v := chatView{Chat: c, State: c.State, Messages: []api.Task{}, ApprovalRequired: c.Agent.ApprovalRequired || c.SourceContext != nil && c.SourceContext.ApprovalRequired}
	if c.State == "ended" || c.State == "ending" {
		v.Message = "This chat has ended. Its transcript remains available."
	} else if !time.Now().Before(c.Expires) {
		v.State = "expired"
		v.Message = "This session has expired. Start a new chat for a fresh environment."
	} else {
		claim, e := s.Sandboxes.Get(r.Context(), user(r), c.ClaimName)
		if e == nil {
			v.Claim = &claim
			v.CanSend = c.State == "open" && claim.Ready && !claim.Deleting && time.Now().Before(claim.ShutdownTime)
			if !v.CanSend {
				v.Message = "Preparing the chat environment. Messages stay in this session."
			}
		}
		if errors.Is(e, ErrNotFound) {
			if c.State == "provisioning" {
				v.Message = "Your chat is saved. Prepare its environment to start messaging."
			} else {
				v.State = "unavailable"
				v.Message = "This session's environment is no longer available. Its transcript is preserved."
			}
		} else if e != nil {
			s.respond(w, r, nil, e)
			return
		}
	}
	rows, err := s.Store.DB.Query(r.Context(), `SELECT data,active FROM interactive_tasks WHERE owner=$1 AND claim=$2 ORDER BY updated_at DESC LIMIT 200`, user(r), c.ClaimName)
	if err != nil {
		s.operationResponse(w, r, nil, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		var active bool
		var turn api.Task
		if err = rows.Scan(&b, &active); err != nil {
			break
		}
		if err = json.Unmarshal(b, &turn); err != nil {
			break
		}
		v.Messages = append(v.Messages, turn)
		if turn.Status == api.TaskRunning {
			v.Running = true
		}
		if active && turn.Status != api.TaskRunning {
			v.CanSend = false
			v.State = "uncertain"
			v.Message = "The last response has an uncertain outcome. End this chat before starting a fresh session."
		}
	}
	if err == nil {
		err = rows.Err()
	}
	s.operationResponse(w, r, v, err)
}
func (s *Server) endChat(w http.ResponseWriter, r *http.Request) {
	c, err := s.Store.Chat(r.Context(), user(r), r.PathValue("id"))
	if err != nil {
		s.operationResponse(w, r, nil, err)
		return
	}
	if err = s.Store.EndChat(r.Context(), user(r), c.ID, false); err != nil {
		s.operationResponse(w, r, nil, err)
		return
	}
	err = s.Sandboxes.Delete(r.Context(), user(r), c.ClaimName)
	if err != nil && !errors.Is(err, ErrNotFound) {
		s.respond(w, r, nil, err)
		return
	}
	if err = s.Tasks.Forget(user(r), c.ClaimName); err == nil {
		err = s.Store.EndChat(r.Context(), user(r), c.ID, true)
	}
	s.operationResponse(w, r, map[string]bool{"ok": err == nil}, err)
}
